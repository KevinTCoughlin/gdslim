package template

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/proc"
)

// OwnerName is the file in a build's work folder that says which process
// builds there. A build stopped by SIGKILL, or by the machine going down,
// can't remove its work folder, so the next build removes it once that
// process is gone.
const OwnerName = "owner.json"

// unrecordedAge is how old a work folder without an owner record must be
// before a build removes it. Such a folder was made by a gdslim from before
// owner records, or by a build that is just about to write its record.
var unrecordedAge = 7 * 24 * time.Hour

// leftover matches the folders a build leaves in the templates folder:
// <hash>.tmp-* work folders, and <hash>.stale-* entries that install moved
// aside to remove.
var leftover = regexp.MustCompile(`^[0-9a-f]{64}\.(tmp|stale)-`)

// newWorkDir makes a work folder for the entry hash in templates and
// records this process as its owner.
func newWorkDir(templates, hash string) (string, error) {
	work, err := os.MkdirTemp(templates, hash+".tmp-")
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(proc.Self())
	if err == nil {
		err = os.WriteFile(filepath.Join(work, OwnerName), append(data, '\n'), 0o644)
	}
	if err != nil {
		_ = os.RemoveAll(work)
		return "", err
	}
	return work, nil
}

// removeLeftovers removes what stopped builds left in templates: work
// folders whose owner is gone (or that have no owner record and are older
// than unrecordedAge), and entries moved aside to remove. A work folder
// whose owner may still be running is kept. What can't be removed is
// reported on progress, and doesn't stop the build.
func removeLeftovers(templates string, progress io.Writer) {
	entries, err := os.ReadDir(templates)
	if err != nil {
		return
	}
	for _, e := range entries {
		m := leftover.FindStringSubmatch(e.Name())
		if m == nil || !e.IsDir() {
			continue
		}
		dir := filepath.Join(templates, e.Name())
		why := "moved aside by a stopped build"
		if m[1] == "tmp" {
			if why = abandoned(dir); why == "" {
				continue
			}
		}
		if err := os.RemoveAll(dir); err != nil {
			_, _ = fmt.Fprintf(progress, "Template: cannot remove %s, %s: %v\n", dir, why, err)
			continue
		}
		_, _ = fmt.Fprintf(progress, "Template: removed %s, %s\n", dir, why)
	}
}

// abandoned says why the work folder dir is left over, or "" if its build
// may still be running.
func abandoned(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, OwnerName))
	var owner proc.Owner
	if err == nil && json.Unmarshal(data, &owner) == nil && owner.PID > 0 {
		if owner.Gone() {
			return fmt.Sprintf("the work folder of a build that stopped (pid %d is gone)", owner.PID)
		}
		return ""
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	// No record, or one that can't be read.
	info, err := os.Stat(dir)
	if err != nil || time.Since(info.ModTime()) < unrecordedAge {
		return ""
	}
	return fmt.Sprintf("a work folder with no owner record, untouched since %s", info.ModTime().Format(time.DateOnly))
}
