package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/export"
	"github.com/kevintcoughlin/gdslim/internal/sandbox"
	"github.com/kevintcoughlin/gdslim/internal/serve"
	gdtemplate "github.com/kevintcoughlin/gdslim/internal/template"
	"github.com/kevintcoughlin/gdslim/internal/verify"
)

const serveUsage = `usage: gdslim serve [flags]

Serves a web interface that runs gdslim on Godot projects as jobs: upload a
project as a zip archive (or, on loopback, name its folder), pick a preset,
and the job runs gdslim build and gdslim verify on it, as the CLI would,
streaming the log and the stage to the page. Its results page shows the
size table (official, baseline and slim, and what the saving comes from),
verify's verdict with the screenshots and first-frame times, and links to
download the slim export.

Jobs run on -workers workers, one by default: a template build links with
up to about 5 GB of memory. Jobs and their results are kept under -data
and survive a restart; a job that was running when the server stopped is
marked interrupted. Cancelling a job stops every process it started.

Opening a project in the Godot editor runs its @tool scripts and plugins,
and exporting it runs its export plugins, so on Linux each stage of a job
runs in a sandbox of its own (-sandbox, bubblewrap): no network (only its
own loopback, where verify serves the exports to Chrome), its own /tmp and
an empty home folder, the editor, Chrome and the caches read-only, and
only the job's output folder writable. The sandboxed build takes templates
from the cache only; a template the cache lacks is built outside the
sandbox, with no network either, from the build profile the job wrote once
it has been checked, so a job can't put anything in the cache. Without
bwrap, jobs run as they are, with a warning.

Each stage also runs in a systemd scope of its own that limits its memory
(-job-memory, with no swap), CPU (-job-cpus) and tasks (-job-tasks); a
stage stopped at its memory limit fails the job and says so. -job-disk
caps the job's folder: the server measures it as the job runs and stops
a job that grows past it. job.json records the sandbox and the limits.
The memory, CPU and task limits need systemd (Linux); on macOS and Windows
jobs run as they are, and only -job-disk applies.

The server listens on 127.0.0.1 unless -listen names another address. It
has no accounts and runs the projects it is given: listening beyond
loopback lets anyone who reaches it run code in its sandboxes, or, with
no sandbox, on this machine, so it says so, and naming a folder on the
machine is then turned off. Beyond loopback it also refuses to start
where the memory, CPU and task limits can't be enforced (no systemd user
manager, or one without the memory, cpu and pids controllers), unless
-unsafe-no-limits says to.

A loopback server answers only its loopback names as the Host header;
beyond loopback, only the names -host gives and IP literals of its
address, so a web page whose name is rebound to the server's address
(DNS rebinding) is refused. Slow clients are cut off: an upload must keep
up -upload-min-rate after its first 30 seconds and end within
-upload-timeout, and at most -max-uploads are taken at once. At most
-max-queued jobs wait in the queue, and the server builds at most
-template-builds new templates an hour for jobs.

The toolchain flags are gdslim build's (and their environment variables
too), passed to every job's build; -chrome is gdslim verify's.

Flags:
`

func runServe(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprint(stderr, serveUsage)
		flags.PrintDefaults()
	}
	listen := flags.String("listen", "127.0.0.1:8370", "the address to listen on; beyond loopback only when named here")
	data := flags.String("data", filepath.Join(defaultCache(), "serve"), "where jobs, their projects and their results are kept")
	workers := flags.Int("workers", 1, "jobs run at once (a template build peaks at about 5 GB)")
	maxUpload := flags.Int64("max-upload", 512<<20, "the largest project archive accepted, in bytes")
	maxExtract := flags.Int64("max-extract", serve.DefaultLimits.Bytes, "the most bytes an archive may extract to")
	maxFiles := flags.Int("max-files", serve.DefaultLimits.Files, "the most files and folders an archive may hold. Reading an archive's\ndirectory takes up to about 2.2 KB of memory for each one allowed, for\neach of -max-uploads at once")
	mode := flags.String("sandbox", sandbox.Auto, "where each stage of a job runs: bwrap (a sandbox with no network; Linux),\nnone, or auto (bwrap if it works here, else none with a warning)")
	jobMemory := flags.String("job-memory", "8G", "the most memory each stage of a job may use, with no swap (K, M, G, T)")
	jobCPUs := flags.Float64("job-cpus", float64(runtime.NumCPU()), "how many CPUs' time each stage of a job may take")
	jobTasks := flags.Int("job-tasks", 4096, "the most processes and threads each stage of a job may run at once")
	jobDisk := flags.String("job-disk", "16G", "the most a job's folder may hold: its upload, project and results (K, M, G, T)")
	var hosts []string
	flags.Func("host", "a host name (or name:port) the server answers as, beyond loopback; repeat for more.\nIP literals of the listen address are always answered", func(v string) error {
		h, err := serve.ParseHost(v)
		if err == nil {
			hosts = append(hosts, h)
		}
		return err
	})
	unsafeNoLimits := flags.Bool("unsafe-no-limits", false, "listen beyond loopback even where the per-job memory, CPU and task limits\ncan't be enforced, so any project can exhaust this machine")
	maxQueued := flags.Int("max-queued", 50, "the most jobs that may wait in the queue; another is refused with 503")
	maxUploads := flags.Int("max-uploads", serve.DefaultMaxUploads, "the most uploads taken at once; another is refused with 503")
	uploadRate := flags.String("upload-min-rate", "32K", "the slowest an upload may arrive, in bytes a second after its first 30 s (K, M)")
	uploadTimeout := flags.Duration("upload-timeout", serve.DefaultTimeouts.Upload, "the most time an upload may take")
	templateBuilds := flags.Int("template-builds", 4, "the most distinct templates built for jobs an hour, each about 5 GB of memory\nand many minutes outside the job's sandbox; 0 builds none. Applies beyond\nloopback, and on loopback only when named")
	// gdslim build's toolchain, passed on when set.
	var build []string
	set := map[string]string{}
	pass := func(name, usage string, into *[]string) {
		flags.Func(name, usage, func(v string) error {
			*into = append(*into, "-"+name, v)
			set[name] = v
			return nil
		})
	}
	pass("editor", "gdslim build's -editor (env GODOT)", &build)
	pass("godot-src", "gdslim build's -godot-src (env GODOT_SRC)", &build)
	pass("emsdk", "gdslim build's -emsdk (env EMSDK)", &build)
	pass("scons", "gdslim build's -scons (env SCONS)", &build)
	pass("j", "gdslim build's -j", &build)
	pass("timeout", "gdslim build's -timeout, per job", &build)
	pass("cache", "gdslim build's and verify's -cache (env GDSLIM_CACHE)", &build)
	pass("official-template", "gdslim build's -official-template: a folder of Godot's export templates\n(default: those installed for the editor's version)", &build)
	var verify []string
	pass("chrome", "gdslim verify's -chrome (env CHROME)", &verify)
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return 2
	}
	if *workers < 1 || *maxUpload < 1 || *maxExtract < 1 || *maxFiles < 1 || *maxQueued < 1 || *maxUploads < 1 {
		_, _ = fmt.Fprintln(stderr, "gdslim serve: -workers, -max-upload, -max-extract, -max-files, -max-queued and -max-uploads must be at least 1")
		return 2
	}
	if *templateBuilds < 0 || *uploadTimeout <= 0 {
		_, _ = fmt.Fprintln(stderr, "gdslim serve: -template-builds must be at least 0, and -upload-timeout more than 0")
		return 2
	}
	minRate, err := sandbox.ParseBytes(*uploadRate)
	if err != nil || minRate < 1 {
		_, _ = fmt.Fprintf(stderr, "gdslim serve: -upload-min-rate %q: want a number of bytes a second, such as 32K\n", *uploadRate)
		return 2
	}
	for i := 0; i+1 < len(build); i += 2 {
		if build[i] == "-cache" {
			verify = append(verify, build[i], build[i+1])
		}
	}
	named := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { named[f.Name] = true })
	var limits sandbox.Limits
	if limits.Memory, err = sandbox.ParseBytes(*jobMemory); err == nil {
		limits.Disk, err = sandbox.ParseBytes(*jobDisk)
	}
	limits.CPUs, limits.Tasks = *jobCPUs, *jobTasks
	// !(> 0), not <= 0: NaN is neither, and would set no CPU limit.
	if err == nil && (limits.Memory < 64<<20 || !(limits.CPUs > 0) || math.IsInf(limits.CPUs, 0) || limits.Tasks < 16) {
		err = errors.New("-job-memory must be at least 64M, -job-cpus more than 0 and -job-tasks at least 16")
	}
	// Subtracted, not added: the two flags' sum could overflow. -job-disk
	// is at most 1<<62, so this also bounds -max-upload well below where
	// the upload's limit, with its form fields, would.
	if err == nil && limits.Disk-*maxExtract <= *maxUpload {
		err = fmt.Errorf("-job-disk (%s) must be more than -max-extract and -max-upload together, or no upload could run", sandbox.FormatBytes(limits.Disk))
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim serve: %v\n", err)
		return 2
	}

	exe, err := os.Executable()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim serve: %v\n", err)
		return 1
	}
	runner, notes, err := sandbox.Detect(context.Background(), *mode)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim serve: %v\n", err)
		return 2
	}
	if !runner.Limited() {
		if named["job-memory"] || named["job-cpus"] || named["job-tasks"] {
			_, _ = fmt.Fprintf(stderr, "gdslim serve: -job-memory, -job-cpus and -job-tasks need a systemd user manager (Linux), which this system doesn't offer\n")
			return 2
		}
		limits.Memory, limits.CPUs, limits.Tasks = 0, 0, 0
	}
	for _, n := range notes {
		_, _ = fmt.Fprintln(stderr, n)
	}
	p := serve.ExecPipeline{Exe: exe, Build: build, Verify: verify, Runner: runner, Limits: limits}
	if runner.Isolated() {
		if err := isolate(&p, set, *data); err != nil {
			_, _ = fmt.Fprintf(stderr, "gdslim serve: %v\n", err)
			return 1
		}
	}
	ln, loopback, err := listenFor(*listen, listenOptions{
		named: named["listen"], isolated: runner.Isolated(),
		unenforced: runner.Unenforced(), unsafeNoLimits: *unsafeNoLimits,
	}, stderr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim serve: %v\n", err)
		return 2
	}
	addr := ln.Addr().(*net.TCPAddr)
	if loopback && len(hosts) > 0 {
		_, _ = fmt.Fprintln(stderr, "gdslim serve: -host applies beyond loopback only; a loopback server answers its loopback names")
	}
	budget := "no cap on template builds for jobs on loopback (-template-builds)"
	if !loopback || named["template-builds"] {
		p.Templates = &serve.TemplateBudget{Max: *templateBuilds}
		budget = fmt.Sprintf("at most %d new templates built for jobs an hour (-template-builds)", *templateBuilds)
		if !runner.Isolated() {
			budget += ", for sandboxed jobs only: without a sandbox a job's build makes what it needs"
		}
	}

	m, err := serve.Open(*data, p)
	if err != nil {
		_ = ln.Close()
		_, _ = fmt.Fprintf(stderr, "gdslim serve: %v\n", err)
		return 1
	}
	m.Isolation = &serve.Isolation{Mode: runner.Mode(), Enforced: runner.Enforced(), Limits: limits}
	m.MaxQueued = *maxQueued
	timeouts := serve.DefaultTimeouts
	timeouts.Upload, timeouts.UploadMinRate = *uploadTimeout, minRate
	s := &serve.Server{
		M: m, MaxUpload: *maxUpload, AllowPaths: loopback, MaxUploads: *maxUploads, Timeouts: timeouts,
		Limits: serve.Limits{Files: *maxFiles, Bytes: *maxExtract, File: min(*maxExtract, serve.DefaultLimits.File)},
		Log:    log.New(stderr, "gdslim serve: ", log.LstdFlags),
	}
	hostLine := s.AllowHosts(addr, hosts)
	// Cancelled first when stopping, so open event streams end and
	// Shutdown need not wait for them.
	base, endRequests := context.WithCancel(context.Background())
	defer endRequests()
	srv := s.HTTPServer()
	srv.BaseContext = func(net.Listener) context.Context { return base }
	m.Start(*workers)

	ctx, stop := interruptible(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	url := "http://" + addr.String() + "/"
	if loopback && addr.IP.To4() != nil {
		url = "http://localhost:" + strconv.Itoa(addr.Port) + "/"
	}
	_, _ = fmt.Fprintf(stderr, "gdslim serve: %s, %d worker(s), data in %s\ngdslim serve: jobs run in %s\n", url, *workers, *data, runner.Describe(limits))
	_, _ = fmt.Fprintf(stderr, "gdslim serve: %s\ngdslim serve: at most %d jobs queued, %d uploads at once; %s\n", hostLine, *maxQueued, *maxUploads, budget)
	select {
	case err = <-done:
	case <-ctx.Done():
		_, _ = fmt.Fprintln(stderr, "gdslim serve: stopping; running jobs are stopped and marked interrupted")
		endRequests()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = srv.Shutdown(shut)
		cancel()
	}
	m.Close()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		_, _ = fmt.Fprintf(stderr, "gdslim serve: %v\n", err)
		return 1
	}
	return 0
}

// listenOptions say how listenFor may listen beyond loopback.
type listenOptions struct {
	// named: -listen named the address.
	named bool
	// isolated: jobs run in a sandbox.
	isolated bool
	// unenforced says why the per-job memory, CPU and task limits don't
	// hold; "" if they do.
	unenforced string
	// unsafeNoLimits: -unsafe-no-limits.
	unsafeNoLimits bool
}

// listenFor listens on addr, refusing an address beyond loopback unless
// -listen named it, and, where the per-job limits can't be enforced,
// unless -unsafe-no-limits says to; and warning when it does: that anyone
// who reaches it runs code in a sandbox, if jobs are isolated, else on
// this machine.
func listenFor(addr string, o listenOptions, stderr io.Writer) (net.Listener, bool, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, false, err
	}
	tcp := ln.Addr().(*net.TCPAddr)
	if tcp.IP.IsLoopback() {
		return ln, true, nil
	}
	if !o.named {
		_ = ln.Close()
		return nil, false, fmt.Errorf("%s is not a loopback address: name it with -listen to serve beyond this machine", tcp)
	}
	if o.unenforced != "" {
		if !o.unsafeNoLimits {
			_ = ln.Close()
			return nil, false, fmt.Errorf("refusing to listen on %s, beyond loopback: the per-job memory, CPU and task limits can't be enforced here (%s), so any project could take all of this machine's memory, CPUs and processes. Run it on loopback, set up a systemd user manager with those controllers, or name -unsafe-no-limits to listen anyway", tcp, o.unenforced)
		}
		_, _ = fmt.Fprintf(stderr, "WARNING: -unsafe-no-limits: listening on %s, beyond loopback, with NO per-job memory, CPU or task limits (%s). Any project anyone sends can take all of this machine's memory, CPUs and processes.\n", tcp, o.unenforced)
	}
	if o.isolated {
		_, _ = fmt.Fprintf(stderr, "WARNING: listening on %s, beyond loopback. gdslim serve has no accounts, and every job opens its project in the Godot editor, which runs the project's @tool scripts and plugins: anyone who can reach this address can run code in a job's sandbox, with no network, under the job limits. Naming a folder on this machine is turned off.\n", tcp)
	} else {
		_, _ = fmt.Fprintf(stderr, "WARNING: listening on %s, beyond loopback, with no sandbox. gdslim serve has no accounts, and every job opens its project in the Godot editor, which runs the project's @tool scripts and plugins: anyone who can reach this address can run code on this machine, with the network and every file this user can reach. Naming a folder on this machine is turned off.\n", tcp)
	}
	return ln, false, nil
}

// isolate sets p up to run each job's stages in a sandbox: what they see,
// and the flags that point gdslim at it all. In a sandbox the environment
// is not passed on, so every tool is named by a flag. set holds the flags
// serve was given by name; data is where jobs are kept, which no sandbox
// sees but its own job's folders.
func isolate(p *serve.ExecPipeline, set map[string]string, data string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	value := func(flagName, env, def string) string {
		return cmp.Or(set[flagName], os.Getenv(env), def)
	}
	tool := func(what, name string) (string, error) {
		path, err := exec.LookPath(name)
		if err != nil {
			return "", fmt.Errorf("%s %s: %w", what, name, err)
		}
		return filepath.Abs(path)
	}
	cache, err := filepath.Abs(value("cache", "GDSLIM_CACHE", defaultCache()))
	if err != nil {
		return err
	}
	data, err = filepath.Abs(data)
	if err != nil {
		return err
	}
	deny := []string{data, cache}
	mounts := func(paths ...string) []sandbox.Mount {
		var out []sandbox.Mount
		for _, p := range paths {
			if p != "" {
				out = append(out, sandbox.ToolMounts(p, home, deny...)...)
			}
		}
		return out
	}
	// PATH: the folders the tools were found in, then the system's.
	path := func(tools ...string) string {
		var dirs []string
		for _, t := range tools {
			if d := filepath.Dir(t); t != "" && !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
			}
		}
		return strings.Join(append(dirs, "/usr/local/bin", "/usr/bin", "/bin"), ":")
	}
	env := func(pathVar string, extra ...string) []string {
		e := []string{"PATH=" + pathVar, "HOME=" + home, "TMPDIR=/tmp", "LANG=" + cmp.Or(os.Getenv("LANG"), "C.UTF-8")}
		if x := os.Getenv("XDG_DATA_HOME"); x != "" {
			e = append(e, "XDG_DATA_HOME="+x)
		}
		return append(e, extra...)
	}

	// The job's stages: the editor, Chrome and brotli, the official
	// templates, and the caches read-only.
	editor, err := tool("the editor", value("editor", "GODOT", "godot"))
	if err != nil {
		return err
	}
	chrome := value("chrome", "CHROME", "")
	if chrome == "" {
		if chrome, err = verify.FindChrome(); err != nil {
			return err
		}
	}
	if chrome, err = tool("Chrome", chrome); err != nil {
		return err
	}
	brotli, _ := exec.LookPath("brotli")
	official := set["official-template"]
	if official == "" {
		official = export.TemplatesRoot()
	} else if official, err = filepath.Abs(official); err != nil {
		return err
	}
	jobMounts := append(mounts(p.Exe, editor, chrome, brotli),
		sandbox.Mount{Path: official, Try: true},
		sandbox.Mount{Path: filepath.Join(cache, "templates"), Try: true},
		sandbox.Mount{Path: filepath.Join(cache, "sizes"), Try: true},
		sandbox.Mount{Path: filepath.Join(cache, "served"), Try: true},
	)
	p.Job = sandbox.Box{Mounts: jobMounts, Home: home, Env: env(path(brotli)), TmpSize: p.Limits.Disk}
	p.Build = []string{"-editor", editor, "-cache", cache}
	if set["official-template"] != "" {
		p.Build = append(p.Build, "-official-template", official)
	}
	if t := set["timeout"]; t != "" {
		p.Build = append(p.Build, "-timeout", t)
	}
	p.Verify = []string{"-chrome", chrome, "-cache", cache}

	// Template builds: the source tree, emsdk and the template cache
	// writable; SCons, git and bash read-only; the environment that keys
	// the cache passed on, so they build what the CLI would.
	src := value("godot-src", "GODOT_SRC", "")
	if src != "" {
		if src, err = filepath.Abs(src); err != nil {
			return err
		}
	}
	emsdk := value("emsdk", "EMSDK", "")
	if emsdk != "" {
		if emsdk, err = filepath.Abs(emsdk); err != nil {
			return err
		}
	}
	scons, err := tool("SCons", value("scons", "SCONS", "scons"))
	if err != nil {
		return err
	}
	git, _ := exec.LookPath("git")
	bash, _ := exec.LookPath("bash")
	templates := filepath.Join(cache, "templates")
	if err := os.MkdirAll(templates, 0o755); err != nil {
		return err
	}
	tcMounts := append(mounts(p.Exe, scons, git, bash),
		sandbox.Mount{Path: templates, Write: true},
		sandbox.Mount{Path: src, Write: true, Try: true},
		sandbox.Mount{Path: emsdk, Write: true, Try: true},
	)
	p.Toolchain = sandbox.Box{Mounts: tcMounts, Home: home, SharePID: true,
		Env: env(path(git, bash), gdtemplate.KeyedEnv(os.Environ())...)}
	p.Template = []string{"-scons", scons, "-cache", cache}
	if src != "" {
		p.Template = append(p.Template, "-godot-src", src)
	}
	if emsdk != "" {
		p.Template = append(p.Template, "-emsdk", emsdk)
	}
	for _, f := range []string{"j", "timeout"} {
		if v := set[f]; v != "" {
			p.Template = append(p.Template, "-"+f, v)
		}
	}
	return nil
}
