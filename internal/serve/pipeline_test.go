//go:build unix

package serve

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeGdslim is a shell script that answers gdslim build and verify as the
// real one does on standard error. GDSLIM_FAKE says how: "block" leaves a
// child process running and waits; "refuse" makes verify exit 3; "fail"
// makes build exit 1.
const fakeGdslim = `#!/bin/sh
case "$1" in
build)
	echo "Export: with the project's Web export preset \"Web\"" >&2
	echo "Export: importing a copy..." >&2
	echo "Note: something" >&2
	echo "Template: Godot 4.8, Emscripten 6.0.12, preset safe, no threads, release..." >&2
	if [ "$GDSLIM_FAKE" = block ]; then
		sleep 300 &
		echo $! > "$GDSLIM_PIDFILE"
		wait
	fi
	[ "$GDSLIM_FAKE" = fail ] && { echo "gdslim build: scons failed" >&2; exit 1; }
	echo "Baseline: the same toolchain and flags, no profile..." >&2
	echo "Export: /out/official..." >&2
	echo "Export: /out/baseline..." >&2
	echo "{}"
	;;
verify)
	echo "args: $*" >&2
	if [ "$GDSLIM_FAKE" = refuse ]; then echo "Refused" >&2; exit 3; fi
	echo "Accepted" >&2
	;;
esac
`

func fakeExe(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "gdslim")
	if err := os.WriteFile(exe, []byte(fakeGdslim), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

type stageLog struct {
	mu     sync.Mutex
	stages []Stage
}

func (s *stageLog) add(st Stage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stages = append(s.stages, st)
}

func (s *stageLog) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, st := range s.stages {
		out = append(out, string(st))
	}
	return strings.Join(out, " ")
}

func TestExecPipeline(t *testing.T) {
	p := ExecPipeline{Exe: fakeExe(t), Build: []string{"-editor", "/godot"}, Verify: []string{"-chrome", "/chrome"}}
	for _, tc := range []struct {
		fake, stages string
		err          bool
	}{
		{"", "analyze build export verify", false},
		{"refuse", "analyze build export verify", false},
		{"fail", "analyze build", true},
	} {
		t.Run(tc.fake, func(t *testing.T) {
			t.Setenv("GDSLIM_FAKE", tc.fake)
			var log bytes.Buffer
			var st stageLog
			r := RunSpec{Spec: Spec{Preset: "safe", Exclude: "tests/*", Godot: "4.8"}, Project: "/p", Out: "/out", Scenario: "/s.txt"}
			err := p.Run(context.Background(), r, &log, st.add)
			if (err != nil) != tc.err {
				t.Fatalf("err = %v", err)
			}
			if tc.err && err.Error() != "gdslim build: scons failed (exit status 1)" {
				t.Errorf("err = %q, want gdslim's own reason", err)
			}
			if st.String() != tc.stages {
				t.Errorf("stages %q, want %q", st.String(), tc.stages)
			}
			if tc.err {
				return
			}
			for _, want := range []string{
				"$ gdslim build -preset safe -exclude tests/* -godot 4.8 -editor /godot -o /out /p\n",
				"$ gdslim verify -scenario /s.txt -chrome /chrome /out\n",
				"Template: Godot 4.8",
			} {
				if !strings.Contains(log.String(), want) {
					t.Errorf("log lacks %q:\n%s", want, log.String())
				}
			}
			if strings.Contains(log.String(), "{}") {
				t.Error("the build's report on standard output is in the log")
			}
		})
	}
}

// Cancelling a job stops every process it started, not just gdslim.
func TestExecPipelineCancelStopsTree(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "pid")
	t.Setenv("GDSLIM_FAKE", "block")
	t.Setenv("GDSLIM_PIDFILE", pidfile)
	p := ExecPipeline{Exe: fakeExe(t)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var st stageLog
	go func() {
		done <- p.Run(ctx, RunSpec{Spec: Spec{Preset: "safe"}, Project: "/p", Out: "/out"}, &bytes.Buffer{}, st.add)
	}()
	var pid int
	for deadline := time.Now().Add(10 * time.Second); pid == 0; {
		data, _ := os.ReadFile(pidfile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		if time.Now().After(deadline) {
			t.Fatal("the fake build never started its child")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Run didn't return after cancel")
	}
	// The grandchild is gone too (signal 0 checks it exists).
	for deadline := time.Now().Add(10 * time.Second); syscall.Kill(pid, 0) == nil; {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("pid %d, started by the build, outlived the cancel", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st.String() != "analyze build" {
		t.Errorf("stages %q", st.String())
	}
}
