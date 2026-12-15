package template

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/proc"
)

// SConsName is the file in a Godot source tree that names the SCons a
// build runs there, for as long as it runs. The tree's lock is released
// when the build exits, however it exits, but on some systems what SCons
// started can outlive a build that was killed outright (SIGKILL, a crash).
// The next build in the tree reads this record, and waits while that
// SCons may still be writing into the tree, rather than build on top.
const SConsName = "bin/.gdslim.scons.json"

// sconsRecord is what SConsName holds.
type sconsRecord struct {
	// SCons is the process the build started to run SCons. On Unix it is
	// gdslim's guard, which runs until SCons and every process it started
	// have exited.
	SCons proc.Owner `json:"scons"`
	// Build is the build that started it.
	Build proc.Owner `json:"build"`
	// Key is the hash of the template it builds.
	Key string `json:"key"`
}

// recordSCons records in src that the process pid runs SCons there for the
// build of the template hash. remove removes the record once that process
// has exited.
func recordSCons(src string, pid int, hash string) (remove func(), err error) {
	path := filepath.Join(src, filepath.FromSlash(SConsName))
	data, err := json.Marshal(sconsRecord{SCons: proc.OwnerOf(pid), Build: proc.Self(), Key: hash})
	if err != nil {
		return nil, err
	}
	// Whole or not at all: a record cut short would name no process.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	return func() { _ = os.Remove(path) }, nil
}

// waitForStraySCons waits, holding src's lock, while an SCons that a
// stopped build left running may still write into src. It gives up when
// ctx is done, refusing to build in the tree.
func waitForStraySCons(ctx context.Context, src string, progress io.Writer) error {
	path := filepath.Join(src, filepath.FromSlash(SConsName))
	var waited *sconsRecord
	for {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return fmt.Errorf("reading %s: %w", path, err)
		}
		var r sconsRecord
		if json.Unmarshal(data, &r) != nil || r.SCons.PID <= 0 {
			// Records are renamed into place whole, so not one of ours.
			_, _ = fmt.Fprintf(progress, "Template: removing %s, which names no process\n", path)
			break
		}
		if r.SCons.Gone() {
			break
		}
		if waited == nil {
			waited = &r
			_, _ = fmt.Fprintf(progress, "Template: waiting for the SCons run (pid %d) that a stopped build (pid %d, building template %s) left in %s to finish...\n",
				r.SCons.PID, r.Build.PID, r.Key, src)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("refusing to build in %s: the SCons run (pid %d) of a stopped build (pid %d) may still be writing there. Stop it or let it finish, then build again; if no such process runs, remove %s: %w",
				src, r.SCons.PID, r.Build.PID, path, ctx.Err())
		case <-time.After(lockPoll):
		}
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if waited != nil {
		_, _ = fmt.Fprintf(progress, "Template: the SCons run (pid %d) has finished\n", waited.SCons.PID)
	}
	return nil
}
