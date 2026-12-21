//go:build unix

package proc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// treeScript is a command that starts children, as SCons starts compilers,
// each of which would write a file into $1 two seconds from now: one in
// the background, one that ignores SIGTERM and, where setsid(1) is (Linux),
// one in a session of its own, out of the command's process group. It
// writes their pids to $1/pids, then "started", then waits.
const treeScript = `cd "$1"
(sleep 2; echo late >late) &
echo $! >>pids
(trap '' TERM; sleep 2; echo late >stubborn) &
echo $! >>pids
if command -v setsid >/dev/null; then
	setsid sh -c 'echo $$ >escaped.pid; sleep 2; echo late >escaped' &
	while [ ! -s escaped.pid ]; do sleep 0.01; done
	cat escaped.pid >>pids
fi
echo $$ >>pids
touch started
wait
`

// waitForFile waits for path to exist.
func waitForFile(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", path)
		}
	}
}

// treeOwners returns the Owners of the processes treeScript started.
func treeOwners(t *testing.T, dir string) []Owner {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "pids"))
	if err != nil {
		t.Fatal(err)
	}
	var owners []Owner
	for f := range strings.FieldsSeq(string(data)) {
		pid, err := strconv.Atoi(f)
		if err != nil {
			t.Fatal(err)
		}
		o := OwnerOf(pid)
		if o.Start == "" {
			t.Fatalf("pid %d: no start time", pid)
		}
		owners = append(owners, o)
	}
	want := 3
	if runtime.GOOS == "linux" {
		want = 4 // with the one setsid(1) started
	}
	if len(owners) != want {
		t.Fatalf("pids = %q, want %d", data, want)
	}
	return owners
}

// checkTreeGone checks that every process in owners is gone within a few
// seconds and that none wrote its file.
func checkTreeGone(t *testing.T, dir string, owners []Owner) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for _, o := range owners {
		for !o.Gone() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if !o.Gone() {
			t.Errorf("pid %d outlived its stopped parent", o.PID)
			_ = syscall.Kill(o.PID, syscall.SIGKILL)
		}
	}
	time.Sleep(2500 * time.Millisecond)
	for _, f := range []string{"late", "stubborn", "escaped"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Errorf("a child outlived its stopped parent and wrote %s", f)
		}
	}
}

// TestHelperParent is the parent TestOwnerKilledStopsTheTree kills: it
// starts treeScript with Command and waits.
func TestHelperParent(t *testing.T) {
	dir := os.Getenv("PROC_TEST_PARENT_DIR")
	if dir == "" {
		t.Skip("run by TestOwnerKilledStopsTheTree")
	}
	cmd := Command(context.Background(), "sh", "-c", treeScript, "sh", dir)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

// TestOwnerKilledStopsTheTree kills, with SIGKILL, a process that runs a
// command, so the process gets no chance to stop it: the command and every
// process it started must stop all the same.
func TestOwnerKilledStopsTheTree(t *testing.T) {
	dir := t.TempDir()
	parent := exec.Command(os.Args[0], "-test.run=^TestHelperParent$")
	parent.Env = append(os.Environ(), "PROC_TEST_PARENT_DIR="+dir)
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = parent.Process.Kill(); _ = parent.Wait() })
	waitForFile(t, filepath.Join(dir, "started"))
	owners := treeOwners(t, dir)
	if err := parent.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = parent.Wait()
	checkTreeGone(t, dir, owners)
}

// TestCancelStopsEveryDescendant stops a command whose children include
// one that ignores SIGTERM and, on Linux, one that left its process group:
// none may outlive it.
func TestCancelStopsEveryDescendant(t *testing.T) {
	old := Grace
	Grace = 300 * time.Millisecond
	t.Cleanup(func() { Grace = old })
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := Command(ctx, "sh", "-c", treeScript, "sh", dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, filepath.Join(dir, "started"))
	owners := treeOwners(t, dir)
	cancel()
	if err := cmd.Wait(); err == nil {
		t.Error("Wait succeeded after cancel")
	}
	checkTreeGone(t, dir, owners)
}

// TestFinishedCommandLeavesNothing: on Linux, what a command leaves running
// when it exits is stopped before Wait returns, so a lock held until then
// is held for as long as anything the command started runs.
func TestFinishedCommandLeavesNothing(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("a subreaper is Linux's")
	}
	dir := t.TempDir()
	out, err := Command(context.Background(), "sh", "-c", `(sleep 2; echo late >"$1/late") & echo $!`, "sh", dir).Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("output %q", out)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("the background child %d still runs after Wait: %v", pid, err)
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "late")); err == nil {
		t.Error("the background child wrote its file")
	}
}

func TestExitStatusPassesThrough(t *testing.T) {
	var exit *exec.ExitError
	err := Command(context.Background(), "sh", "-c", "exit 3").Run()
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Errorf("exit 3: %v", err)
	}
	err = Command(context.Background(), "sh", "-c", "kill -TERM $$").Run()
	if !errors.As(err, &exit) {
		t.Fatalf("killed by SIGTERM: %v", err)
	}
	if ws, ok := exit.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
		t.Errorf("killed by SIGTERM: %v", err)
	}
	if err := Command(context.Background(), "no-such-command-gdslim").Run(); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("no such command: %v", err)
	}
}

// TestCommandSeesItsArgumentsAndDirectory checks the guard passes the
// command its arguments, environment, directory and input as given.
func TestCommandSeesItsArgumentsAndDirectory(t *testing.T) {
	dir := t.TempDir()
	cmd := Command(context.Background(), "sh", "-c", `echo "$0|$1|$FOO|$(pwd)|$(cat)"`, "zero", "one two")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "FOO=bar")
	cmd.Stdin = strings.NewReader("input")
	out, err := cmd.Output()
	real, _ := filepath.EvalSymlinks(dir)
	if want := "zero|one two|bar|" + real + "|input\n"; err != nil || string(out) != want {
		t.Errorf("output %q, %v; want %q", out, err, want)
	}
}
