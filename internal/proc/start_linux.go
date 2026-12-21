package proc

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

// startTime returns when the process pid started: the boot's id and the
// clock tick since boot, from /proc. A zombie, which has exited but not
// been waited for, counts as gone.
func startTime(pid int) (string, error) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if errors.Is(err, fs.ErrNotExist) {
		return "", errNoProcess
	}
	if err != nil {
		return "", err
	}
	// The command name, in parentheses, may hold spaces and parentheses.
	_, after, ok := bytes.CutLast(stat, []byte{')'})
	if !ok {
		return "", fmt.Errorf("/proc/%d/stat: no command name", pid)
	}
	// After the name: state (field 3) ... starttime (field 22).
	fields := strings.Fields(string(after))
	if len(fields) < 20 {
		return "", fmt.Errorf("/proc/%d/stat: %d fields", pid, len(fields)+2)
	}
	if state := fields[0]; state == "Z" || state == "X" {
		return "", errNoProcess
	}
	if _, err := strconv.ParseUint(fields[19], 10, 64); err != nil {
		return "", fmt.Errorf("/proc/%d/stat: start time %q", pid, fields[19])
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(boot)) + "/" + fields[19], nil
}
