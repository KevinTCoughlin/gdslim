//go:build unix

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestMain lets a test run this test binary as gdslim itself.
func TestMain(m *testing.M) {
	if os.Getenv("GDSLIM_TEST_RUN_MAIN") == "1" {
		main()
	}
	os.Exit(m.Run())
}

// TestCtrlCStopsTheCompilers interrupts gdslim build while scons runs, as
// Ctrl-C does: the terminal signals gdslim, not scons's process group, so
// gdslim must stop the group, compilers included.
func TestCtrlCStopsTheCompilers(t *testing.T) {
	dir := writeProject(t, smallProject)
	profile := filepath.Join(t.TempDir(), "p.gdbuild")
	if err := os.WriteFile(profile, []byte(`{"type":"build_profile"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	flags := fakeTools(t, "4.8.stable.official.6b1d9928d")
	src := flags[3]
	scons := filepath.Join(filepath.Dir(src), "emsdk", "bin", "scons")
	// A "compiler" that would write into the source tree a second later.
	if err := os.WriteFile(scons, []byte(`#!/bin/sh
[ "$1" = --version ] && exit 0
(sleep 1; echo late >late.o) &
touch started
wait
`), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], append(append([]string{"build"}, flags...), "-profile", profile, "-o", filepath.Join(t.TempDir(), "web"), dir)...)
	cmd.Env = append(os.Environ(), "GDSLIM_TEST_RUN_MAIN=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(src, "started")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatalf("scons never started: %s", stderr.String())
		}
	}
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Error("gdslim build succeeded after Ctrl-C")
	}
	if !strings.Contains(stderr.String(), "every compiler it started") {
		t.Errorf("stderr = %s", stderr.String())
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(src, "late.o")); err == nil {
		t.Error("a compiler outlived the interrupted build and wrote into the source tree")
	}
}

// TestKilledBuildsWorkFolderIsRemoved kills gdslim build with SIGKILL while
// scons runs, so it can't remove its work folder from the template cache:
// the next build removes it.
func TestKilledBuildsWorkFolderIsRemoved(t *testing.T) {
	dir := writeProject(t, smallProject)
	profile := filepath.Join(t.TempDir(), "p.gdbuild")
	if err := os.WriteFile(profile, []byte(`{"type":"build_profile"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	flags := fakeTools(t, "4.8.stable.official.6b1d9928d")
	src := flags[3]
	cache := flags[len(flags)-1]
	scons := filepath.Join(filepath.Dir(src), "emsdk", "bin", "scons")
	good, err := os.ReadFile(scons)
	if err != nil {
		t.Fatal(err)
	}
	// scons leads its own process group: it records its pid, and waits.
	if err := os.WriteFile(scons, []byte(`#!/bin/sh
[ "$1" = --version ] && exit 0
echo $$ >started
sleep 30
`), 0o755); err != nil {
		t.Fatal(err)
	}
	args := append(append([]string{"build"}, flags...), "-profile", profile, "-o", filepath.Join(t.TempDir(), "web"), dir)
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "GDSLIM_TEST_RUN_MAIN=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var pgid int
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if data, err := os.ReadFile(filepath.Join(src, "started")); err == nil && strings.HasSuffix(string(data), "\n") {
			pgid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatal("scons never started")
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	// gdslim had no chance to stop scons; the test does.
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
	work, _ := filepath.Glob(filepath.Join(cache, "templates", "*.tmp-*"))
	if len(work) != 1 {
		t.Fatalf("the killed build left %d work folders, want 1", len(work))
	}
	if _, err := os.Stat(filepath.Join(work[0], "owner.json")); err != nil {
		t.Fatalf("the work folder has no owner record: %v", err)
	}

	if err := os.WriteFile(scons, good, 0o755); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(args, &bytes.Buffer{}, &stderr); code != 0 {
		t.Fatalf("the next build: exit %d: %s", code, stderr.String())
	}
	want := fmt.Sprintf("Template: removed %s, the work folder of a build that stopped (pid %d is gone)", work[0], cmd.Process.Pid)
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr lacks %q:\n%s", want, stderr.String())
	}
	if left, _ := filepath.Glob(filepath.Join(cache, "templates", "*.tmp-*")); len(left) != 0 {
		t.Errorf("work folders left: %v", left)
	}
}
