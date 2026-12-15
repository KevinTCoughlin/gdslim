package template

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/proc"
)

// TestBuildWaitsForStraySCons leaves the record of an SCons run whose
// process still runs, as a build killed outright leaves it where nothing
// stops what it started: the next build in the tree waits, names it, and
// refuses at its timeout without running scons; once that process exits,
// a build goes ahead and removes the record.
func TestBuildWaitsForStraySCons(t *testing.T) {
	old := lockPoll
	lockPoll = 50 * time.Millisecond
	t.Cleanup(func() { lockPoll = old })
	tc, args := fakeToolchain(t)
	progress := &bytes.Buffer{}
	tc.Progress = progress
	stray := exec.Command("sleep", "30")
	if err := stray.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stray.Process.Kill(); _ = stray.Wait() })
	record := filepath.Join(tc.GodotSrc, filepath.FromSlash(SConsName))
	if err := os.MkdirAll(filepath.Dir(record), 0o755); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(sconsRecord{SCons: proc.OwnerOf(stray.Process.Pid), Build: proc.Owner{PID: 999999999}, Key: "abc"})
	if err := os.WriteFile(record, data, 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err := Build(ctx, tc, t.TempDir(), []byte(profile), Presets["safe"], Variant{})
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("refusing to build in %s: the SCons run (pid %d) of a stopped build (pid 999999999) may still be writing there", tc.GodotSrc, stray.Process.Pid)) ||
		!strings.Contains(err.Error(), "remove "+record) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
	if want := fmt.Sprintf("Template: waiting for the SCons run (pid %d) that a stopped build (pid 999999999, building template abc) left in %s to finish...", stray.Process.Pid, tc.GodotSrc); !strings.Contains(progress.String(), want) {
		t.Errorf("progress = %q, want it to contain %q", progress, want)
	}
	if n := sconsRuns(t, args); n != 0 {
		t.Errorf("scons ran %d times beside a stray SCons", n)
	}

	// Once it exits, a waiting build goes ahead.
	time.AfterFunc(300*time.Millisecond, func() { _ = stray.Process.Kill() })
	if _, err := Build(context.Background(), tc, t.TempDir(), []byte(profile), Presets["safe"], Variant{}); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("Template: the SCons run (pid %d) has finished", stray.Process.Pid); !strings.Contains(progress.String(), want) {
		t.Errorf("progress = %q, want it to contain %q", progress, want)
	}
	if n := sconsRuns(t, args); n != 1 {
		t.Errorf("scons ran %d times", n)
	}
	if _, err := os.Stat(record); err == nil {
		t.Error("the record is left after the build")
	}
}

// TestBuildRemovesDeadRecords: a record whose process is gone, or that
// names none, doesn't hold a build up.
func TestBuildRemovesDeadRecords(t *testing.T) {
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	dead, _ := json.Marshal(sconsRecord{SCons: proc.Owner{PID: gone.Process.Pid, Host: proc.Self().Host, Start: "long ago"}})
	for name, data := range map[string][]byte{"gone": dead, "garbled": []byte("{")} {
		t.Run(name, func(t *testing.T) {
			tc, args := fakeToolchain(t)
			record := filepath.Join(tc.GodotSrc, filepath.FromSlash(SConsName))
			if err := os.MkdirAll(filepath.Dir(record), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(record, data, 0o644); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := Build(ctx, tc, t.TempDir(), []byte(profile), Presets["safe"], Variant{}); err != nil {
				t.Fatal(err)
			}
			if n := sconsRuns(t, args); n != 1 {
				t.Errorf("scons ran %d times", n)
			}
			if _, err := os.Stat(record); err == nil {
				t.Error("the record is left after the build")
			}
		})
	}
}

// TestSConsRunIsRecorded: while scons runs, the tree names this build and
// a process that is running; afterwards, nothing.
func TestSConsRunIsRecorded(t *testing.T) {
	tc, _ := fakeToolchainWith(t, `#!/bin/sh
[ "$1" = --version ] && exit 0
i=0
while [ ! -s `+SConsName+` ] && [ $i -lt 500 ]; do sleep 0.01; i=$((i+1)); done
cp `+SConsName+` "$FAKE_DIR/seen"
mkdir -p bin && echo template >`+Variant{}.BuiltFile()+`
`)
	if _, err := Build(context.Background(), tc, t.TempDir(), []byte(profile), Presets["safe"], Variant{}); err != nil {
		t.Fatalf("%v\n%s", err, tc.Log)
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(tc.GodotSrc), "seen"))
	if err != nil {
		t.Fatal(err)
	}
	var r sconsRecord
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	if r.Build != proc.Self() || r.SCons.PID <= 0 || r.SCons.PID == os.Getpid() || r.SCons.Start == "" || len(r.Key) != 64 {
		t.Errorf("record = %+v", r)
	}
	if _, err := os.Stat(filepath.Join(tc.GodotSrc, filepath.FromSlash(SConsName))); err == nil {
		t.Error("the record is left after the build")
	}
}
