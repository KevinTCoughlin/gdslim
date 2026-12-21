package proc

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// prSetChildSubreaper is PR_SET_CHILD_SUBREAPER, which package syscall
// does not name.
const prSetChildSubreaper = 36

// becomeSubreaper makes the guard the parent of every process its command
// leaves behind: an orphaned descendant goes to the guard, not to init. So
// killDescendants finds them all, even those that left the command's
// process group or session.
func becomeSubreaper() {
	_, _, _ = syscall.RawSyscall(syscall.SYS_PRCTL, prSetChildSubreaper, 1, 0)
}

// killTree stops everything the command started, once the guard's parent
// is gone.
func killTree() { killDescendants() }

// killDescendants kills every descendant of the guard and waits for each.
// Each process killed hands its children to the guard, as subreaper, so
// the loop ends only when no process the command started is left.
func killDescendants() {
	self := os.Getpid()
	for {
		for _, pid := range descendants(self) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if !reap() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// descendants returns the pids of the processes below pid, from /proc.
func descendants(pid int) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	children := map[int][]int{}
	for _, e := range entries {
		p, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if pp, ok := parentOf(p); ok {
			children[pp] = append(children[pp], p)
		}
	}
	var out []int
	queue := []int{pid}
	for len(queue) > 0 {
		next := children[queue[0]]
		queue = append(queue[1:], next...)
		out = append(out, next...)
	}
	return out
}

// parentOf returns the parent pid of pid, from /proc/<pid>/stat.
func parentOf(pid int) (int, bool) {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, false
	}
	_, after, ok := bytes.CutLast(stat, []byte{')'})
	if !ok {
		return 0, false
	}
	// After the name: state (field 3), ppid (field 4).
	fields := strings.Fields(string(after))
	if len(fields) < 2 {
		return 0, false
	}
	pp, err := strconv.Atoi(fields[1])
	return pp, err == nil
}

// reap waits for every child that has exited, and reports whether any
// child is left.
func reap() bool {
	for {
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
		switch {
		case errors.Is(err, syscall.EINTR):
			continue
		case err != nil: // ECHILD: none left
			return false
		case pid <= 0: // some left, none exited yet
			return true
		}
	}
}
