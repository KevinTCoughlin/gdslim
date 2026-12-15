package proc

import (
	"errors"
	"os"
)

// Owner identifies a process across pid reuse: its pid, its host, and when
// it started. A file or folder that records its Owner can be told apart
// from one whose process is gone, even when the system has since handed
// the pid to another process.
type Owner struct {
	PID  int    `json:"pid"`
	Host string `json:"host,omitempty"`
	// Start is when the process started, in a form of the system's own
	// (such as the boot and the clock tick on Linux); empty if the system
	// can't say.
	Start string `json:"start,omitempty"`
}

// errNoProcess is startTime's error when no process has the pid.
var errNoProcess = errors.New("no such process")

// Self returns this process's Owner.
func Self() Owner { return OwnerOf(os.Getpid()) }

// OwnerOf returns the Owner of the process pid on this host, such as a
// command this process started. Its Start is empty if the system can't
// say when the process started.
func OwnerOf(pid int) Owner {
	o := Owner{PID: pid}
	o.Host, _ = os.Hostname()
	o.Start, _ = startTime(pid)
	return o
}

// Gone reports whether o's process has exited: no process has its pid, or
// the one that does started at another time, so it got the pid later. It
// is false whenever that can't be told, such as for a process on another
// host, or when the system won't say when a process started: a process
// that may be running is taken to be running.
func (o Owner) Gone() bool {
	if o.PID <= 0 {
		return false
	}
	if host, err := os.Hostname(); err != nil || o.Host != host {
		return false
	}
	start, err := startTime(o.PID)
	if errors.Is(err, errNoProcess) {
		return true
	}
	if err != nil || o.Start == "" {
		return false
	}
	return start != o.Start
}
