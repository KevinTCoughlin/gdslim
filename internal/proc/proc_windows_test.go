package proc

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestTreeKillArgs(t *testing.T) {
	if got := treeKillArgs(1234); !slices.Equal(got, []string{"/T", "/F", "/PID", "1234"}) {
		t.Errorf("treeKillArgs = %q", got)
	}
}

// TestCancelStopsTheTree starts a cmd.exe that starts a child, as SCons
// starts compilers, then stops it: the child may not outlive it.
func TestCancelStopsTheTree(t *testing.T) {
	dir := t.TempDir()
	late := filepath.Join(dir, "late")
	started := filepath.Join(dir, "started")
	// The child would write its file about two seconds from now; the
	// parent waits ten.
	script := `start /b cmd /c "ping -n 3 127.0.0.1 >nul & echo x >"` + late + `"" & echo x >"` + started + `" & ping -n 11 127.0.0.1 >nul`
	ctx, cancel := context.WithCancel(context.Background())
	cmd := Command(ctx, "cmd", "/c", script)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the script never started its child")
		}
	}
	cancel()
	if err := cmd.Wait(); err == nil {
		t.Error("Wait succeeded after cancel")
	}
	time.Sleep(3 * time.Second)
	if _, err := os.Stat(late); err == nil {
		t.Error("a child outlived its stopped parent")
	}
}
