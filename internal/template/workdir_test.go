package template

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/proc"
)

// TestMain lets a test run this test binary as a fake build process: with
// GDSLIM_TEST_OWNER set, it records its own proc.Owner there, as a build
// records itself in its work folder, and then waits to be killed.
func TestMain(m *testing.M) {
	if path := os.Getenv("GDSLIM_TEST_OWNER"); path != "" {
		data, _ := json.Marshal(proc.Self())
		if err := os.WriteFile(path, data, 0o644); err != nil {
			os.Exit(1)
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeBuild starts a fake build process and returns it, once it has
// written its owner record to owner.
func fakeBuild(t *testing.T, owner string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "GDSLIM_TEST_OWNER="+owner)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if data, err := os.ReadFile(owner); err == nil && json.Valid(data) {
			return cmd
		}
		if time.Now().After(deadline) {
			t.Fatal("the fake build never recorded itself")
		}
	}
}

// TestBuildRemovesLeftovers: a build removes the work folders of builds
// whose process is gone (killed, so they couldn't remove their own), and
// keeps every one whose build may still be running.
func TestBuildRemovesLeftovers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	tc, _ := fakeToolchain(t)
	cache := t.TempDir()
	templates := filepath.Join(cache, "templates")
	hash := strings.Repeat("ab", 32)
	folder := func(name string) string {
		dir := filepath.Join(templates, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "profile.gdbuild"), []byte(profile), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	own := func(dir string) string { return filepath.Join(dir, OwnerName) }

	// A build that was killed: its process is gone.
	killed := folder(hash + ".tmp-killed")
	k := fakeBuild(t, own(killed))
	if err := k.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = k.Wait()
	// A build still running.
	running := folder(hash + ".tmp-running")
	r := fakeBuild(t, own(running))
	// A build that was killed, whose pid the system has since handed to
	// another process: the record's start time is not that process's.
	reused := folder(hash + ".tmp-reused")
	var o proc.Owner
	data, _ := os.ReadFile(own(running))
	if err := json.Unmarshal(data, &o); err != nil {
		t.Fatal(err)
	}
	o.Start = "an earlier start"
	data, _ = json.Marshal(o)
	must(t, os.WriteFile(own(reused), data, 0o644))
	// This process's own.
	self := folder(hash + ".tmp-self")
	data, _ = json.Marshal(proc.Self())
	must(t, os.WriteFile(own(self), data, 0o644))
	// Another host's: no telling.
	elsewhere := folder(hash + ".tmp-elsewhere")
	must(t, os.WriteFile(own(elsewhere), []byte(`{"pid":1,"host":"elsewhere","start":"x"}`), 0o644))
	// No record: from a gdslim before records, or about to write one.
	young := folder(hash + ".tmp-young")
	garbled := folder(hash + ".tmp-garbled")
	must(t, os.WriteFile(own(garbled), []byte(`{"pid":`), 0o644))
	old := folder(hash + ".tmp-old")
	week := time.Now().Add(-unrecordedAge - time.Hour)
	must(t, os.Chtimes(old, week, week))
	// An entry moved aside to be removed.
	stale := folder(hash + ".stale-x")
	// An entry, and a folder gdslim didn't make.
	entry := folder(hash)
	other := folder("notes.tmp-1")

	var progress bytes.Buffer
	tc.Progress = &progress
	if _, err := Build(context.Background(), tc, cache, []byte(profile), Presets["safe"], Variant{}); err != nil {
		t.Fatalf("%v\n%s", err, tc.Log)
	}
	for dir, keep := range map[string]bool{
		killed: false, reused: false, old: false, stale: false,
		running: true, self: true, elsewhere: true, young: true, garbled: true, entry: true, other: true,
	} {
		if _, err := os.Stat(dir); (err == nil) != keep {
			t.Errorf("%s: kept %v, want %v", filepath.Base(dir), err == nil, keep)
		}
	}
	data, _ = os.ReadFile(own(running))
	if err := json.Unmarshal(data, &o); err != nil || o.PID != r.Process.Pid || o.Gone() {
		t.Errorf("the running build %+v is gone (%v)", o, err)
	}
	for _, want := range []string{
		"removed " + killed + ", the work folder of a build that stopped (pid ",
		"removed " + reused + ", the work folder of a build that stopped (pid ",
		"removed " + old + ", a work folder with no owner record, untouched since " + week.Format(time.DateOnly),
		"removed " + stale + ", moved aside by a stopped build",
	} {
		if !strings.Contains(progress.String(), want) {
			t.Errorf("progress lacks %q:\n%s", want, progress.String())
		}
	}
	// The new entry holds no owner record, and its work folder is gone.
	entries, _ := os.ReadDir(templates)
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join(templates, e.Name(), OwnerName)); err == nil && strings.Count(e.Name(), ".") == 0 {
			t.Errorf("the entry %s holds an owner record", e.Name())
		}
	}
	if len(entries) != 8 { // the seven kept, and the new entry
		t.Errorf("templates holds %d folders, want 8", len(entries))
	}
}

// TestWorkFolderRecordsItsOwner: while scons runs, the work folder names
// this process, with its start time.
func TestWorkFolderRecordsItsOwner(t *testing.T) {
	tc, _ := fakeToolchainWith(t, `#!/bin/sh
[ "$1" = --version ] && exit 0
for a; do case "$a" in build_profile=*) p="${a#build_profile=}" ;; esac; done
cat "$(dirname "$p")/`+OwnerName+`" >"$FAKE_DIR/owner"
mkdir -p bin && echo template >`+Variant{}.BuiltFile()+`
`)
	if _, err := Build(context.Background(), tc, t.TempDir(), []byte(profile), Presets["safe"], Variant{}); err != nil {
		t.Fatalf("%v\n%s", err, tc.Log)
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(tc.GodotSrc), "owner"))
	if err != nil {
		t.Fatalf("scons saw no owner record: %v\n%s", err, tc.Log)
	}
	var o proc.Owner
	if err := json.Unmarshal(data, &o); err != nil || o != proc.Self() {
		t.Errorf("owner %s, want %+v (%v)", data, proc.Self(), err)
	}
}
