package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/serve"
)

func TestListenFor(t *testing.T) {
	var stderr bytes.Buffer
	ln, loopback, err := listenFor("127.0.0.1:0", listenOptions{}, &stderr)
	if err != nil || !loopback {
		t.Fatalf("loopback: %v, %v", loopback, err)
	}
	_ = ln.Close()
	if stderr.Len() != 0 {
		t.Errorf("warned on loopback: %s", stderr.String())
	}

	// Beyond loopback: refused unless -listen named it, and then warned.
	if ln, _, err := listenFor("0.0.0.0:0", listenOptions{}, &stderr); err == nil {
		_ = ln.Close()
		t.Error("listened beyond loopback without -listen")
	} else if !strings.Contains(err.Error(), "not a loopback address") {
		t.Errorf("err = %v", err)
	}
	ln, loopback, err = listenFor("0.0.0.0:0", listenOptions{named: true}, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	if loopback || !strings.Contains(stderr.String(), "WARNING: listening on") || !strings.Contains(stderr.String(), "run code on this machine") {
		t.Errorf("loopback %v, stderr %q", loopback, stderr.String())
	}
}

// Where the per-job limits can't be enforced, the server stays on
// loopback unless -unsafe-no-limits says otherwise, and then says so loudly.
func TestListenForRefusesUnlimitedBeyondLoopback(t *testing.T) {
	why := "there is no systemd user manager to start a scope"
	var stderr bytes.Buffer
	ln, loopback, err := listenFor("127.0.0.1:0", listenOptions{unenforced: why}, &stderr)
	if err != nil || !loopback {
		t.Fatalf("loopback without limits: %v, %v", loopback, err)
	}
	_ = ln.Close()
	if stderr.Len() != 0 {
		t.Errorf("warned on loopback: %s", stderr.String())
	}

	if ln, _, err := listenFor("0.0.0.0:0", listenOptions{named: true, isolated: true, unenforced: why}, &stderr); err == nil {
		_ = ln.Close()
		t.Fatal("listened beyond loopback without enforced limits")
	} else if !strings.Contains(err.Error(), "-unsafe-no-limits") || !strings.Contains(err.Error(), why) {
		t.Errorf("err = %v", err)
	}

	ln, _, err = listenFor("0.0.0.0:0", listenOptions{named: true, isolated: true, unenforced: why, unsafeNoLimits: true}, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	if !strings.Contains(stderr.String(), "WARNING: -unsafe-no-limits") || !strings.Contains(stderr.String(), "NO per-job memory, CPU or task limits") {
		t.Errorf("stderr %q", stderr.String())
	}
}

// The whole command: with no systemd-run on PATH, -listen beyond loopback
// is refused before anything listens.
func TestServeRefusesUnlimitedBeyondLoopback(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var stdout, stderr bytes.Buffer
	exit := make(chan int, 1)
	data := t.TempDir()
	go func() {
		exit <- run([]string{"serve", "-sandbox", "none", "-listen", "0.0.0.0:0", "-data", data}, &stdout, &stderr)
	}()
	select {
	case code := <-exit:
		if code != 2 || !strings.Contains(stderr.String(), "-unsafe-no-limits") {
			t.Errorf("exit %d, stderr %s", code, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve started beyond loopback with no limits")
	}
}

func TestServeUsage(t *testing.T) {
	for _, args := range [][]string{
		{"extra"}, {"-workers", "0"}, {"-max-upload", "0"},
		{"-max-queued", "0"}, {"-max-uploads", "0"}, {"-template-builds", "-1"},
		{"-upload-min-rate", "0"}, {"-upload-min-rate", "fast"}, {"-upload-timeout", "0s"},
		{"-host", "evil example"}, {"-host", "a/b"}, {"-host", "*"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(append([]string{"serve"}, args...), &stdout, &stderr); code != 2 {
			t.Errorf("serve %v: exit %d, want 2 (%s)", args, code, stderr.String())
		}
	}
	if got := serve.LoopbackHosts(8370); strings.Join(got, " ") != "localhost:8370 127.0.0.1:8370 [::1]:8370" {
		t.Errorf("LoopbackHosts = %v", got)
	}
}

// Limits that look set but aren't: a CPU count that is not a number, and
// sizes whose sum overflows, are refused before anything listens.
func TestServeRefusesBadLimits(t *testing.T) {
	// A file where the data folder would be: were a case accepted, serve
	// would stop there, before serving.
	data := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(data, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-job-cpus", "NaN"}, {"-job-cpus", "+Inf"},
		{"-max-extract", "9223372036854775807"},
		{"-max-upload", "9223372036854775807", "-max-extract", "1"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(append([]string{"serve", "-sandbox", "none", "-listen", "127.0.0.1:0", "-data", filepath.Join(data, "serve")}, args...), &stdout, &stderr)
		if code != 2 {
			t.Errorf("serve %v: exit %d, want 2 (%s)", args, code, stderr.String())
		}
	}
}
