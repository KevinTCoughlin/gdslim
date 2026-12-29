package template

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestGitStateUntrackedSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require extra privileges on Windows")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README")
	runGit("commit", "-q", "--no-gpg-sign", "-m", "init")

	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "does-not-exist"), filepath.Join(dir, "broken-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("sub", filepath.Join(dir, "dir-link")); err != nil {
		t.Fatal(err)
	}

	got1, err := gitState(t.Context(), dir)
	if err != nil {
		t.Fatalf("gitState failed with untracked symlinks: %v", err)
	}
	if !strings.Contains(got1, "+") {
		t.Fatalf("gitState = %q, want dirty suffix '+'", got1)
	}

	// Changing a symlink target must change the state hash.
	if err := os.Remove(filepath.Join(dir, "broken-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "other-missing"), filepath.Join(dir, "broken-link")); err != nil {
		t.Fatal(err)
	}
	got2, err := gitState(t.Context(), dir)
	if err != nil {
		t.Fatalf("gitState failed after retargeting symlink: %v", err)
	}
	if got1 == got2 {
		t.Fatalf("gitState did not change after retargeting symlink: %q", got1)
	}
}
