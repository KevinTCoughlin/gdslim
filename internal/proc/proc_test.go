//go:build unix

package proc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestCancelStopsTheGroup starts a shell that starts children, as SCons
// starts compilers, then stops it: no child may outlive it.
func TestCancelStopsTheGroup(t *testing.T) {
	old := Grace
	Grace = 300 * time.Millisecond
	t.Cleanup(func() { Grace = old })
	dir := t.TempDir()
	polite := filepath.Join(dir, "polite")
	stubborn := filepath.Join(dir, "stubborn")
	started := filepath.Join(dir, "started")
	// One child exits on SIGTERM; the other ignores it, so only SIGKILL
	// stops it. Each would write its file a second from now.
	script := `(sleep 1; echo x >"$1") &
(trap '' TERM; sleep 1; echo x >"$2") &
echo x >"$3"
wait`
	ctx, cancel := context.WithCancel(context.Background())
	cmd := Command(ctx, "sh", "-c", script, "sh", polite, stubborn, started)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the script never started its children")
		}
	}
	cancel()
	if err := cmd.Wait(); err == nil {
		t.Error("Wait succeeded after cancel")
	}
	time.Sleep(1500 * time.Millisecond)
	for _, f := range []string{polite, stubborn} {
		if _, err := os.Stat(f); err == nil {
			t.Errorf("a child outlived its stopped parent and wrote %s", filepath.Base(f))
		}
	}
}

func TestCommandRunsNormally(t *testing.T) {
	out, err := Command(context.Background(), "sh", "-c", "echo ok").Output()
	if err != nil || string(out) != "ok\n" {
		t.Errorf("output %q, %v", out, err)
	}
}
