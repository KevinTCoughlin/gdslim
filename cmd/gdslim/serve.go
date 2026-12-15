package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/serve"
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

The server listens on 127.0.0.1 unless -listen names another address. It
has no accounts and runs the projects it is given, and opening a project
in the Godot editor runs its @tool scripts and plugins: listening beyond
loopback lets anyone who reaches it run code on this machine, so it says
so, and naming a folder on the machine is then turned off.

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
	maxFiles := flags.Int("max-files", serve.DefaultLimits.Files, "the most files and folders an archive may hold")
	// gdslim build's toolchain, passed on when set.
	var build []string
	pass := func(name, usage string, into *[]string) {
		flags.Func(name, usage, func(v string) error {
			*into = append(*into, "-"+name, v)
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
	if *workers < 1 || *maxUpload < 1 || *maxExtract < 1 || *maxFiles < 1 {
		_, _ = fmt.Fprintln(stderr, "gdslim serve: -workers, -max-upload, -max-extract and -max-files must be at least 1")
		return 2
	}
	for i := 0; i+1 < len(build); i += 2 {
		if build[i] == "-cache" {
			verify = append(verify, build[i], build[i+1])
		}
	}
	listenSet := false
	flags.Visit(func(f *flag.Flag) { listenSet = listenSet || f.Name == "listen" })

	exe, err := os.Executable()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim serve: %v\n", err)
		return 1
	}
	ln, loopback, err := listenFor(*listen, listenSet, stderr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim serve: %v\n", err)
		return 2
	}
	addr := ln.Addr().(*net.TCPAddr)

	m, err := serve.Open(*data, serve.ExecPipeline{Exe: exe, Build: build, Verify: verify})
	if err != nil {
		_ = ln.Close()
		_, _ = fmt.Fprintf(stderr, "gdslim serve: %v\n", err)
		return 1
	}
	s := &serve.Server{
		M: m, MaxUpload: *maxUpload, AllowPaths: loopback,
		Limits: serve.Limits{Files: *maxFiles, Bytes: *maxExtract, File: min(*maxExtract, serve.DefaultLimits.File)},
		Log:    log.New(stderr, "gdslim serve: ", log.LstdFlags),
	}
	if loopback {
		s.Hosts = loopbackHosts(addr.Port)
	}
	// Cancelled first when stopping, so open event streams end and
	// Shutdown need not wait for them.
	base, endRequests := context.WithCancel(context.Background())
	defer endRequests()
	srv := &http.Server{
		Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, ErrorLog: s.Log,
		BaseContext: func(net.Listener) context.Context { return base },
	}
	m.Start(*workers)

	ctx, stop := interruptible(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	url := "http://" + addr.String() + "/"
	if loopback && addr.IP.To4() != nil {
		url = "http://localhost:" + strconv.Itoa(addr.Port) + "/"
	}
	_, _ = fmt.Fprintf(stderr, "gdslim serve: %s, %d worker(s), data in %s\n", url, *workers, *data)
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

// loopbackHosts are the Host headers a loopback server answers: its
// loopback names at its port.
func loopbackHosts(port int) []string {
	p := strconv.Itoa(port)
	return []string{"localhost:" + p, "127.0.0.1:" + p, "[::1]:" + p}
}

// listenFor listens on addr, refusing an address beyond loopback unless
// -listen named it (named), and warning when it does.
func listenFor(addr string, named bool, stderr io.Writer) (net.Listener, bool, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, false, err
	}
	tcp := ln.Addr().(*net.TCPAddr)
	if tcp.IP.IsLoopback() {
		return ln, true, nil
	}
	if !named {
		_ = ln.Close()
		return nil, false, fmt.Errorf("%s is not a loopback address: name it with -listen to serve beyond this machine", tcp)
	}
	_, _ = fmt.Fprintf(stderr, "WARNING: listening on %s, beyond loopback. gdslim serve has no accounts, and every job opens its project in the Godot editor, which runs the project's @tool scripts and plugins: anyone who can reach this address can run code on this machine. Naming a folder on this machine is turned off.\n", tcp)
	return ln, false, nil
}
