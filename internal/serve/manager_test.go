package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/sandbox"
)

// fakePipeline stands in for gdslim build and verify. Each run logs, goes
// through the stages, and then, by the project's name (the job's Spec.Godot
// field is free in tests, so it says what to do):
//
//	"block": waits until ctx is done (or release is closed)
//	"fail": fails
//	"refuse": writes a refused verify.json
//	"big": writes 2 MiB into the output folder and waits until ctx is done
//	else: writes the reports and a slim export, accepted
type fakePipeline struct {
	mu      sync.Mutex
	order   []string
	started chan string
	release chan struct{}
}

func newFake() *fakePipeline {
	return &fakePipeline{started: make(chan string, 100), release: make(chan struct{})}
}

func (f *fakePipeline) Run(ctx context.Context, r RunSpec, log io.Writer, stage func(Stage)) error {
	f.mu.Lock()
	f.order = append(f.order, r.Spec.Exclude)
	f.mu.Unlock()
	f.started <- r.Spec.Exclude
	_, _ = fmt.Fprintf(log, "Analyzing %s\n", r.Project)
	stage(StageAnalyze)
	if r.Spec.Godot == "big" {
		if err := os.MkdirAll(r.Out, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(r.Out, "big"), make([]byte, 2<<20), 0o644); err != nil {
			return err
		}
		<-ctx.Done()
		return context.Cause(ctx)
	}
	if r.Spec.Godot == "block" {
		select {
		case <-ctx.Done():
			_, _ = fmt.Fprintln(log, "stopped")
			return ctx.Err()
		case <-f.release:
		}
	}
	stage(StageBuild)
	_, _ = fmt.Fprintln(log, "Template: from the cache")
	if r.Spec.Godot == "fail" {
		return errors.New("gdslim build: exit status 1")
	}
	stage(StageExport)
	if err := writeFakeResults(r.Out, r.Spec.Godot != "refuse"); err != nil {
		return err
	}
	stage(StageVerify)
	_, _ = fmt.Fprintln(log, "Accepted")
	return nil
}

func (f *fakePipeline) ran() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.order...)
}

// writeFakeResults writes what gdslim build and verify would into out.
func writeFakeResults(out string, accepted bool) error {
	for _, d := range []string{"slim", "official", "baseline", "verify", "logs", "project"} {
		if err := os.MkdirAll(filepath.Join(out, d), 0o755); err != nil {
			return err
		}
	}
	files := map[string]string{
		"slim/index.html":           "<script>alert(1)</script>",
		"slim/index.wasm":           "\x00asm slim",
		"slim/index.pck":            "pck",
		"verify/official-start.png": "png official",
		"verify/slim-start.png":     "png slim",
		"logs/scons.log":            "scons",
		"project/project.godot":     "secret",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(out, filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
			return err
		}
	}
	sz := func(raw, gz, br int64) map[string]int64 {
		return map[string]int64{"raw": raw, "gzip": gz, "brotli": br}
	}
	build := map[string]any{
		"preset": "safe", "godot": "4.8.stable", "variant": map[string]bool{"threads": false, "debug": false},
		"export_preset": map[string]any{"name": "Web", "stock": false},
		"template":      map[string]any{"cached": true},
		"slim": map[string]any{"dir": filepath.Join(out, "slim"), "sizes": map[string]any{
			"files": []map[string]any{{"file": "index.wasm", "raw": 14446665, "gzip": 4782284, "brotli": 3460453}, {"file": "index.html", "raw": 5441, "gzip": 2184, "brotli": 1665}},
		}},
		"sizes": map[string]any{
			"compressed": "brotli", "official": sz(33866164, 11132036, 8181527), "baseline": sz(29167471, 10501676, 7830824),
			"slim": sz(14789772, 4913701, 3581209), "saved": sz(19076392, 6218335, 4600318), "toolchain": sz(4698693, 630360, 350703),
			"profile": sz(12902443, 4186830, 2869899), "excludes": sz(1475256, 1401145, 1379716),
		},
	}
	verdict := map[string]any{"accepted": accepted}
	if !accepted {
		verdict["reasons"] = []string{"screenshot start: 12 pixels differ"}
	}
	verify := map[string]any{
		"against": "baseline", "preset": "safe", "verdict": verdict,
		"official": map[string]any{"ready_ms": 900}, "slim": map[string]any{"ready_ms": 500},
		"screenshots": []map[string]any{{
			"name": "start", "official": filepath.Join(out, "verify", "official-start.png"), "slim": filepath.Join(out, "verify", "slim-start.png"),
			"pixels": 614400, "differing": 0,
		}},
		"first_frame": map[string]any{
			"mbps": 10, "latency_ms": 40, "encoding": "br", "loads": 3,
			"builds":        []map[string]any{{"name": "official", "ready_ms": 9389, "transferred_bytes": 8172426}, {"name": "slim", "ready_ms": 5641, "transferred_bytes": 3570602}},
			"slim_delta_ms": map[string]int64{"official": -3748},
		},
	}
	for name, v := range map[string]any{"build.json": build, "verify.json": verify} {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(out, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// submit queues a job whose Exclude names it and whose Godot field tells
// the fake pipeline what to do.
func submit(t *testing.T, m *Manager, name, behave string) Job {
	t.Helper()
	j, err := m.Create(Job{Name: name, Spec: Spec{Preset: "safe", Exclude: name, Godot: behave}}, func(dir string) error {
		return os.MkdirAll(filepath.Join(dir, projectDir), 0o755)
	})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// waitState waits for the job to reach state.
func waitState(t *testing.T, m *Manager, id string, state State) Job {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		ch := m.Changed(id)
		j, _ := m.Get(id)
		if j.State == state {
			return j
		}
		select {
		case <-ch:
		case <-deadline:
			t.Fatalf("job %s is %s (%s), want %s", id, j.State, j.Error, state)
		}
	}
}

func open(t *testing.T, dir string, p Pipeline) *Manager {
	t.Helper()
	m, err := Open(dir, p)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestQueueOrder(t *testing.T) {
	f := newFake()
	m := open(t, t.TempDir(), f)
	defer m.Close()
	a := submit(t, m, "a", "block")
	b := submit(t, m, "b", "")
	c := submit(t, m, "c", "")
	m.Start(1)
	if got := <-f.started; got != "a" {
		t.Fatalf("first ran %s", got)
	}
	// One worker: b and c wait while a runs.
	if j, _ := m.Get(b.ID); j.State != Queued {
		t.Errorf("b is %s while a runs, want queued", j.State)
	}
	close(f.release)
	waitState(t, m, c.ID, Done)
	if got := f.ran(); fmt.Sprint(got) != "[a b c]" {
		t.Errorf("ran %v, want [a b c]", got)
	}
	j := waitState(t, m, a.ID, Done)
	if j.Verdict != Accepted || j.Stage != StageVerify || j.Started.IsZero() || j.Finished.IsZero() {
		t.Errorf("a = %+v", j)
	}
	if list := m.List(); len(list) != 3 || list[0].ID != c.ID {
		t.Errorf("List isn't newest first: %v", list)
	}
}

func TestWorkers(t *testing.T) {
	f := newFake()
	m := open(t, t.TempDir(), f)
	defer m.Close()
	submit(t, m, "a", "block")
	submit(t, m, "b", "block")
	m.Start(2)
	// Both start at once with two workers.
	for range 2 {
		select {
		case <-f.started:
		case <-time.After(10 * time.Second):
			t.Fatal("two workers didn't run two jobs at once")
		}
	}
	close(f.release)
}

func TestCancel(t *testing.T) {
	f := newFake()
	m := open(t, t.TempDir(), f)
	defer m.Close()
	running := submit(t, m, "running", "block")
	queued := submit(t, m, "queued", "")
	after := submit(t, m, "after", "")
	m.Start(1)
	<-f.started
	waitState(t, m, running.ID, Running)
	if err := m.Cancel(queued.ID); err != nil {
		t.Fatal(err)
	}
	if j := waitState(t, m, queued.ID, Cancelled); j.Finished.IsZero() {
		t.Error("cancelled job has no finish time")
	}
	if err := m.Cancel(running.ID); err != nil {
		t.Fatal(err)
	}
	j := waitState(t, m, running.ID, Cancelled)
	if j.Error != "" {
		t.Errorf("cancelled job has error %q", j.Error)
	}
	waitState(t, m, after.ID, Done)
	if got := f.ran(); fmt.Sprint(got) != "[running after]" {
		t.Errorf("ran %v; the cancelled queued job must not run", got)
	}
	log, _ := os.ReadFile(filepath.Join(m.JobDir(running.ID), logFile))
	if string(log) == "" {
		t.Error("no log")
	}
	if err := m.Cancel("0000000000000000"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Cancel(unknown) = %v", err)
	}
	// Cancelling a finished job changes nothing.
	if err := m.Cancel(after.ID); err != nil {
		t.Error(err)
	}
	if j, _ := m.Get(after.ID); j.State != Done {
		t.Errorf("cancelled a finished job: %s", j.State)
	}
}

func TestFailureAndRefusal(t *testing.T) {
	m := open(t, t.TempDir(), newFake())
	defer m.Close()
	fail := submit(t, m, "fail", "fail")
	refuse := submit(t, m, "refuse", "refuse")
	m.Start(1)
	if j := waitState(t, m, fail.ID, Failed); j.Error != "gdslim build: exit status 1" || j.Stage != StageBuild || j.Verdict != "" {
		t.Errorf("failed job = %+v", j)
	}
	// A refused preset is a finished job with a verdict, not a failure.
	if j := waitState(t, m, refuse.ID, Done); j.Verdict != Refused {
		t.Errorf("refused job = %+v", j)
	}
}

// A job running when the server dies is interrupted at the next start;
// queued ones run then, in their order.
func TestRestartRecovery(t *testing.T) {
	dir := t.TempDir()
	f1 := newFake()
	m1 := open(t, dir, f1)
	a := submit(t, m1, "a", "block")
	b := submit(t, m1, "b", "")
	c := submit(t, m1, "c", "")
	m1.Start(1)
	<-f1.started
	waitState(t, m1, a.ID, Running)
	// A submission cut short by the crash: a folder without job.json.
	if err := os.Mkdir(m1.JobDir("00000000000000ff"), 0o755); err != nil {
		t.Fatal(err)
	}

	// m1 "crashes": its files stay as they are, and m2 opens them.
	f2 := newFake()
	m2 := open(t, dir, f2)
	j, _ := m2.Get(a.ID)
	if j.State != Interrupted || j.Error == "" || j.Finished.IsZero() {
		t.Errorf("after the restart, the running job is %+v, want interrupted", j)
	}
	if _, err := os.Stat(m2.JobDir("00000000000000ff")); !os.IsNotExist(err) {
		t.Error("a half-made job folder is kept")
	}
	m2.Start(1)
	waitState(t, m2, c.ID, Done)
	waitState(t, m2, b.ID, Done)
	if got := f2.ran(); fmt.Sprint(got) != "[b c]" {
		t.Errorf("after the restart ran %v, want [b c]", got)
	}
	// Ids keep their order after a restart.
	d := submit(t, m2, "d", "")
	if j, _ := m2.Get(d.ID); j.Seq <= c.Seq {
		t.Errorf("new job's seq %d is not after %d", j.Seq, c.Seq)
	}
	m2.Close()
	m1.Close()
}

// Stopping the server stops the running job, marked interrupted, and
// keeps the queued ones for the next start.
func TestCloseInterrupts(t *testing.T) {
	dir := t.TempDir()
	f := newFake()
	m := open(t, dir, f)
	a := submit(t, m, "a", "block")
	b := submit(t, m, "b", "")
	m.Start(1)
	<-f.started
	waitState(t, m, a.ID, Running)
	m.Close()
	m2 := open(t, dir, newFake())
	defer m2.Close()
	if j, _ := m2.Get(a.ID); j.State != Interrupted {
		t.Errorf("a is %s, want interrupted", j.State)
	}
	if j, _ := m2.Get(b.ID); j.State != Queued {
		t.Errorf("b is %s, want queued", j.State)
	}
}

func TestFindKey(t *testing.T) {
	m := open(t, t.TempDir(), newFake())
	defer m.Close()
	j, err := m.Create(Job{Name: "x", Key: "k1", Spec: Spec{Preset: "safe"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := m.FindKey("k1"); !ok || got.ID != j.ID {
		t.Errorf("FindKey(k1) = %v, %v", got.ID, ok)
	}
	if _, ok := m.FindKey(""); ok {
		t.Error("FindKey of no key found a job")
	}
	_ = m.Cancel(j.ID)
	if _, ok := m.FindKey("k1"); ok {
		t.Error("FindKey returned a cancelled job; submitting again should run it again")
	}
}

func TestCreatePrepareFails(t *testing.T) {
	m := open(t, t.TempDir(), newFake())
	defer m.Close()
	var dir string
	_, err := m.Create(Job{Name: "x"}, func(d string) error { dir = d; return errors.New("bad archive") })
	if err == nil {
		t.Fatal("Create succeeded")
	}
	if _, serr := os.Stat(dir); !os.IsNotExist(serr) {
		t.Error("the job folder is left")
	}
	if len(m.List()) != 0 {
		t.Error("the job is listed")
	}
}

// A job whose folder grows past the disk limit is stopped, and fails
// saying why; job.json records the sandbox and limits it ran under.
func TestDiskLimit(t *testing.T) {
	dir := t.TempDir()
	m := open(t, dir, newFake())
	m.Isolation = &Isolation{Mode: "none", Limits: sandbox.Limits{Disk: 1 << 20}}
	m.DiskInterval = 20 * time.Millisecond
	m.Start(1)
	defer m.Close()
	big := submit(t, m, "big", "big")
	j := waitState(t, m, big.ID, Failed)
	if !strings.Contains(j.Error, "disk limit, 1M (-job-disk)") {
		t.Errorf("error = %q, want the disk limit", j.Error)
	}
	small := submit(t, m, "small", "")
	waitState(t, m, small.ID, Done)
	data, err := os.ReadFile(filepath.Join(m.JobDir(small.ID), jobFile))
	if err != nil {
		t.Fatal(err)
	}
	var saved Job
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Sandbox == nil || saved.Sandbox.Mode != "none" || saved.Sandbox.Disk != 1<<20 {
		t.Errorf("job.json sandbox = %+v", saved.Sandbox)
	}
	if !strings.Contains(string(data), `"disk_bytes": 1048576`) {
		t.Errorf("job.json:\n%s", data)
	}
}

func TestDiskUsageCountsFilesAndBlocks(t *testing.T) {
	dir := t.TempDir()
	for i := range 10 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "data"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	// A link is not followed.
	if err := os.Symlink("/", filepath.Join(dir, "root")); err != nil {
		t.Fatal(err)
	}
	got, err := diskUsage(dir)
	if err != nil {
		t.Fatal(err)
	}
	if min := int64(12*4096 + 1<<20 - 4096); got < min || got > 4<<20 {
		t.Errorf("diskUsage = %d, want about %d", got, min)
	}
}
