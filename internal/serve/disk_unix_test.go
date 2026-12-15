//go:build unix

package serve

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A job can hide what it writes from the disk limit in a folder the
// server can't read, or below a path longer than PATH_MAX.
func TestDiskLimitSeesHiddenFolders(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	t.Run("unreadable", func(t *testing.T) {
		dir := t.TempDir()
		hidden := filepath.Join(dir, "out", "hidden")
		if err := os.MkdirAll(hidden, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(hidden, "data"), make([]byte, 4<<20), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(hidden, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(hidden, 0o755) })
		expectOver(t, dir, 1<<20)
	})
	t.Run("deep", func(t *testing.T) {
		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		// Each level is opened from the last, as a process that chdirs
		// down would, so no path it uses is longer than PATH_MAX; 25 levels
		// of 200 bytes make one longer than that from the job's folder.
		name := strings.Repeat("d", 200)
		for range 25 {
			if err := root.Mkdir(name, 0o755); err != nil {
				t.Fatal(err)
			}
			next, err := root.OpenRoot(name)
			_ = root.Close()
			if err != nil {
				t.Fatal(err)
			}
			root = next
		}
		if err := root.WriteFile("data", make([]byte, 4<<20), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = root.Close()
		expectOver(t, dir, 1<<20)
	})
}

func expectOver(t *testing.T, dir string, limit int64) {
	t.Helper()
	over := make(chan struct{}, 1)
	stop := watchDisk(context.Background(), dir, limit, 10*time.Millisecond, func(int64, error) { over <- struct{}{} })
	defer stop()
	select {
	case <-over:
	case <-time.After(2 * time.Second):
		t.Errorf("the disk limit (%d bytes) missed what the folder hides (diskUsage = %d)", limit, diskUsageOnly(dir))
	}
}

func diskUsageOnly(dir string) int64 {
	n, _ := diskUsage(dir)
	return n
}
