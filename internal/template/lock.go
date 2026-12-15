package template

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LockName is the file in a Godot source tree that a template build holds
// locked for as long as SCons runs there. SCons writes its objects,
// generated headers and output into the tree, so two builds at once would
// mix their files. It is in bin/, beside the output, which Godot's
// .gitignore leaves out.
const LockName = "bin/.gdslim.lock"

// lockPoll is how often a waiting build tries the lock again.
var lockPoll = 500 * time.Millisecond

// lockTree locks the source tree src for this process, waiting (and saying
// so on progress) while another build holds it, until ctx is done. The lock
// is released by unlock, or by the system when the process exits.
func lockTree(ctx context.Context, src string, progress io.Writer, note string) (unlock func(), err error) {
	path := filepath.Join(src, filepath.FromSlash(LockName))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("locking the source tree: %w", err)
	}
	waiting := false
	var f *os.File
	for tries := 0; ; tries++ {
		if f, err = tryLock(path); err != nil {
			return nil, fmt.Errorf("locking the source tree: %w", err)
		}
		if f != nil {
			break
		}
		// Say so after the first wait, when the holder has written who it is.
		if tries == 1 {
			waiting = true
			_, _ = fmt.Fprintf(progress, "Template: waiting for another build in %s to finish%s...\n", src, holder(path))
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("gave up waiting for another build in %s to finish%s; the lock is released when that build exits: %w",
				src, holder(path), ctx.Err())
		case <-time.After(lockPoll):
		}
	}
	if waiting {
		_, _ = fmt.Fprintf(progress, "Template: %s is free\n", src)
	}
	// Who holds the lock, for the message a waiting build prints. The lock
	// itself is the system's, not this text.
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt(fmt.Appendf(nil, "pid %d since %s, %s\n", os.Getpid(), time.Now().Format(time.RFC3339), note), 0)
	}
	return func() { _ = f.Close() }, nil
}

// holder describes who holds the lock at path, as it wrote, or "".
func holder(path string) string {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return ""
	}
	return " (" + strings.TrimSpace(string(data)) + ")"
}
