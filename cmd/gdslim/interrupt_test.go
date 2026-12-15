//go:build unix

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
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
