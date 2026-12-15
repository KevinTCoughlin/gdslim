//go:build linux

package serve

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/sandbox"
)

// hostileGdslim stands in for gdslim in a sandbox, as a hostile project's
// scripts would act in the editor. $FAKE says what build does:
//
//	"probe": tries the network and writes outside the output folder,
//	         and writes what happened to probe.txt in it;
//	"forkbomb": starts processes until it can't, and fails;
//	"hog": takes memory until it is stopped;
//	"request-ok": asks for both templates until the template build (in the
//	         toolchain's sandbox) has left a mark in $CACHE/templates;
//	"request": asks for a template the cache lacks, with a profile that
//	         sets a SCons option analyze never writes.
//
// template -identify prints a toolchain, and template fails; verify
// succeeds.
const hostileGdslim = `#!/bin/bash
cmd=$1 out=
if [ "$cmd" = template ]; then
	case " $* " in *" -identify "*) echo '{"toolchain": {"godot": "4.8.stable", "emscripten": "6.0.12"}}'; exit 0;; esac
	if [ "$FAKE" = request-ok ]; then
		args="$*"
		while [ $# -gt 0 ]; do
			[ "$1" = -profile ] && profile=$2
			[ "$1" = -log ] && log=$2
			shift
		done
		{ echo "$args"; cat "$profile"; } > "$CACHE/templates/built" && echo "SCons ran" > "$log" && exit 0
		exit 1
	fi
	echo "gdslim template: built nothing" >&2
	exit 1
fi
while [ $# -gt 0 ]; do [ "$1" = -o ] && out=$2; shift; done
case "$FAKE" in
probe)
	{
	if (exec 3<>/dev/tcp/1.1.1.1/443) 2>/dev/null; then echo "net: connected"; else echo "net: refused"; fi
	if (exec 3<>/dev/tcp/127.0.0.1/9) 2>&1 | grep -q "Connection refused"; then echo "loopback: up"; else echo "loopback: down"; fi
	for f in "$JOB/job.json" "$JOB/escaped" "$PROJECT/escaped" "$CACHE/templates/escaped" "$HOME/escaped" "$OUTSIDE/escaped"; do
		if echo pwned > "$f" 2>/dev/null; then echo "wrote $f"; else echo "refused $f"; fi
	done
	echo "pid1: $(cat /proc/1/comm)"
	} > "$out/probe.txt"
	;;
forkbomb)
	bomb() { while :; do sleep 60 & done; }
	bomb 2>/dev/null &
	sleep 3
	ls /proc | grep -c '^[0-9]' > "$out/tasks.txt"
	echo "gdslim build: could not start the editor" >&2
	exit 1
	;;
hog)
	awk 'BEGIN { s = "x"; while (1) s = s s }'
	echo "gdslim build: done" >&2
	;;
request)
	if [ "$cmd" = build ]; then
		printf '{"godot": "4.8.stable", "preset": "safe", "variant": {"threads": false, "debug": false}, "profile": "{\\"type\\": \\"build_profile\\", \\"disabled_classes\\": [], \\"disabled_build_options\\": {\\"custom_modules\\": true}}", "missing": ["template"]}' > "$out/template-request.json"
		exit 4
	fi
	;;
request-ok)
	[ -e "$CACHE/templates/built" ] && exit 0
	printf '{"godot": "4.8.stable", "preset": "safe", "variant": {"threads": false, "debug": false}, "profile": "{\\"type\\": \\"build_profile\\", \\"disabled_classes\\": [\\"Node3D\\"], \\"disabled_build_options\\": {\\"disable_3d\\": true}}", "missing": ["template", "baseline"]}' > "$out/template-request.json"
	exit 4
	;;
esac
exit 0
`

// sandboxedPipeline returns a pipeline that runs a hostile gdslim in bwrap
// sandboxes with limits l, skipping the test if this machine can't.
func sandboxedPipeline(t *testing.T, l sandbox.Limits, needLimits bool, env ...string) (ExecPipeline, string) {
	t.Helper()
	r, _, err := sandbox.Detect(context.Background(), sandbox.Bwrap)
	if err != nil {
		t.Skipf("no bwrap sandbox here: %v", err)
	}
	if needLimits && !r.Limited() {
		t.Skip("no systemd user manager to enforce limits")
	}
	if !needLimits {
		r.SystemdRun = ""
	}
	root := t.TempDir()
	exe := filepath.Join(root, "bin-gdslim")
	if err := os.WriteFile(exe, []byte(hostileGdslim), 0o755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	box := sandbox.Box{
		Home:   home,
		Mounts: []sandbox.Mount{{Path: exe}},
		Env:    append([]string{"PATH=/usr/bin:/bin", "HOME=" + home}, env...),
	}
	toolchain := box
	toolchain.SharePID = true
	toolchain.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home}
	return ExecPipeline{Exe: exe, Runner: r, Limits: l, Job: box, Toolchain: toolchain}, root
}

// runJob runs one path job through a manager with p, and waits for it to
// finish.
func runJob(t *testing.T, p ExecPipeline, data, project string, l sandbox.Limits) Job {
	t.Helper()
	m, err := Open(data, p)
	if err != nil {
		t.Fatal(err)
	}
	m.Isolation = &Isolation{Mode: p.Runner.Mode(), Enforced: p.Runner.Limited(), Limits: l}
	m.Start(1)
	defer m.Close()
	j, err := m.Create(Job{Name: "hostile", Path: project, Spec: Spec{Preset: "safe"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Minute)
	for {
		ch := m.Changed(j.ID)
		got, _ := m.Get(j.ID)
		if got.State.Finished() {
			return got
		}
		select {
		case <-ch:
		case <-deadline:
			t.Fatalf("job still %s", got.State)
		}
	}
}

// A sandboxed stage has no network but loopback, and can write only its
// output folder: not the job's record, the project, the template cache,
// the home folder or anything else on the machine.
func TestSandboxIsolatesAStage(t *testing.T) {
	root0 := t.TempDir()
	outside := filepath.Join(root0, "outside")
	project := filepath.Join(root0, "project")
	cache := filepath.Join(root0, "cache")
	for _, d := range []string{outside, project, filepath.Join(cache, "templates")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p, root := sandboxedPipeline(t, sandbox.Limits{}, false,
		"FAKE=probe", "PROJECT="+project, "CACHE="+cache, "OUTSIDE="+outside)
	p.Job.Mounts = append(p.Job.Mounts, sandbox.Mount{Path: filepath.Join(cache, "templates")})
	data := filepath.Join(root, "data")
	j := runJobWithDir(t, &p, data, project)
	if j.State != Done {
		t.Fatalf("job %s: %s", j.State, j.Error)
	}
	dir := filepath.Join(data, "jobs", j.ID)
	probe, err := os.ReadFile(filepath.Join(dir, outDir, "probe.txt"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("in the sandbox:\n%s", probe)
	for _, want := range []string{"net: refused", "loopback: up", "pid1: bwrap"} {
		if !strings.Contains(string(probe), want) {
			t.Errorf("probe lacks %q:\n%s", want, probe)
		}
	}
	// Whatever the sandbox thought it wrote, nothing outside the output
	// folder changed on the machine.
	for _, f := range []string{filepath.Join(project, "escaped"), filepath.Join(cache, "templates", "escaped"),
		filepath.Join(outside, "escaped"), filepath.Join(p.Job.Home, "escaped"), filepath.Join(dir, "escaped")} {
		if _, err := os.Stat(f); err == nil {
			t.Errorf("the sandbox wrote %s", f)
		}
	}
	for _, f := range []string{"project", "cache/templates"} {
		if !strings.Contains(string(probe), "refused "+filepath.Join(root0, f)+"/escaped") {
			t.Errorf("writing to the read-only %s was not refused:\n%s", f, probe)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(dir, jobFile)); strings.Contains(string(data), "pwned") {
		t.Error("the sandbox rewrote job.json")
	}
}

// runJobWithDir is runJob for a fake that must know its job's folder: it
// sets $JOB in the sandbox's environment once the folder is known.
func runJobWithDir(t *testing.T, p *ExecPipeline, data, project string) Job {
	t.Helper()
	m, err := Open(data, jobEnvPipeline{p: p})
	if err != nil {
		t.Fatal(err)
	}
	m.Start(1)
	defer m.Close()
	j, err := m.Create(Job{Name: "hostile", Path: project, Spec: Spec{Preset: "safe"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Minute)
	for {
		ch := m.Changed(j.ID)
		got, _ := m.Get(j.ID)
		if got.State.Finished() {
			return got
		}
		select {
		case <-ch:
		case <-deadline:
			t.Fatalf("job still %s", got.State)
		}
	}
}

// jobEnvPipeline runs p with JOB set to the job's folder in its sandbox.
type jobEnvPipeline struct{ p *ExecPipeline }

func (w jobEnvPipeline) Run(ctx context.Context, r RunSpec, log io.Writer, stage func(Stage)) error {
	p := *w.p
	p.Job.Env = append(p.Job.Env[:len(p.Job.Env):len(p.Job.Env)], "JOB="+r.Dir)
	return p.Run(ctx, r, log, stage)
}

// A fork bomb in a stage stops at the task limit, and the job fails
// saying so.
func TestSandboxCapsTasks(t *testing.T) {
	l := sandbox.Limits{Tasks: 64}
	p, root := sandboxedPipeline(t, l, true, "FAKE=forkbomb")
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	j := runJob(t, p, filepath.Join(root, "data"), project, l)
	if j.State != Failed || !strings.Contains(j.Error, "could not start the editor") || !strings.Contains(j.Error, "limit of 64 tasks (-job-tasks)") {
		t.Errorf("job %s: %q, want failed at the task limit", j.State, j.Error)
	}
	data, err := os.ReadFile(filepath.Join(root, "data", "jobs", j.ID, outDir, "tasks.txt"))
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || n > 64 {
		t.Errorf("%q processes ran at once, want at most 64", data)
	}
	t.Logf("job: %s; %d processes at most", j.Error, n)
}

// A stage that takes more memory than its limit is stopped, and the job
// fails saying so.
func TestSandboxStopsAMemoryHog(t *testing.T) {
	l := sandbox.Limits{Memory: 128 << 20}
	p, root := sandboxedPipeline(t, l, true, "FAKE=hog")
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	j := runJob(t, p, filepath.Join(root, "data"), project, l)
	if j.State != Failed || !strings.Contains(j.Error, "stopped at the job's memory limit, 128M (-job-memory)") {
		t.Errorf("job %s: %q, want failed at the memory limit", j.State, j.Error)
	}
	if j.Sandbox == nil || j.Sandbox.Memory != 128<<20 || !j.Sandbox.Enforced || j.Sandbox.Mode != "bwrap" {
		t.Errorf("job's sandbox = %+v", j.Sandbox)
	}
	t.Logf("job: %s, after %s", j.Error, time.Since(start).Round(time.Millisecond))
}

// A template request whose profile sets an option analyze never writes is
// refused before anything is built.
func TestSandboxRefusesAForgedProfile(t *testing.T) {
	p, root := sandboxedPipeline(t, sandbox.Limits{}, false, "FAKE=request")
	p.Toolchain.Env = append(p.Toolchain.Env, "FAKE=request")
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	j := runJob(t, p, filepath.Join(root, "data"), project, sandbox.Limits{})
	if j.State != Failed || !strings.Contains(j.Error, `refusing to build a template from the job's profile: build profile: sets "custom_modules"`) {
		t.Errorf("job %s: %q, want the profile refused", j.State, j.Error)
	}
	if _, err := os.Stat(filepath.Join(root, "data", "jobs", j.ID, requestedProfile)); err == nil {
		t.Error("the forged profile was kept to build from")
	}
}

// A template the cache lacks is built outside the job's sandbox, in the
// toolchain's, from the checked profile; then the job's build runs again
// and finds it.
func TestSandboxBuildsAMissingTemplateOutside(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "cache")
	templates := filepath.Join(cache, "templates")
	if err := os.MkdirAll(templates, 0o755); err != nil {
		t.Fatal(err)
	}
	p, root := sandboxedPipeline(t, sandbox.Limits{}, false, "FAKE=request-ok", "CACHE="+cache)
	p.Job.Mounts = append(p.Job.Mounts, sandbox.Mount{Path: templates})
	p.Toolchain.Mounts = append(p.Toolchain.Mounts, sandbox.Mount{Path: templates, Write: true})
	p.Toolchain.Env = append(p.Toolchain.Env, "FAKE=request-ok", "CACHE="+cache)
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	j := runJob(t, p, filepath.Join(root, "data"), project, sandbox.Limits{})
	if j.State != Done {
		t.Fatalf("job %s: %s", j.State, j.Error)
	}
	dir := filepath.Join(root, "data", "jobs", j.ID)
	args, err := os.ReadFile(filepath.Join(templates, "built"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "template -preset safe -log " + filepath.Join(dir, "template-build.log") + " -profile " + filepath.Join(dir, requestedProfile); !strings.HasPrefix(string(args), want) {
		t.Errorf("gdslim template ran with %q, want %q...", args, want)
	}
	// The template build saw the checked profile and wrote its log.
	if !strings.Contains(string(args), "Node3D") {
		t.Errorf("the template build read no profile: %q", args)
	}
	if data, err := os.ReadFile(filepath.Join(dir, templateLog)); err != nil || string(data) != "SCons ran\n" {
		t.Errorf("%s = %q, %v", templateLog, data, err)
	}
	log, _ := os.ReadFile(filepath.Join(dir, logFile))
	for _, want := range []string{"$ gdslim template -identify", "Template: building the template and baseline outside the job's sandbox",
		"-from-cache " + filepath.Join(dir, toolchainFile)} {
		if !strings.Contains(string(log), want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	id, err := os.ReadFile(filepath.Join(dir, toolchainFile))
	if err != nil || !strings.Contains(string(id), `"godot": "4.8.stable"`) || strings.Contains(string(id), "toolchain") {
		t.Errorf("%s = %s, %v; want the identity alone", toolchainFile, id, err)
	}
	if n := strings.Count(string(log), "$ gdslim build"); n != 2 {
		t.Errorf("the build ran %d times, want 2:\n%s", n, log)
	}
}
