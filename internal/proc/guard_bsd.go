//go:build unix && !linux

package proc

import "syscall"

// becomeSubreaper does nothing: only Linux hands orphans to a process
// other than init. The command's process group holds what it started,
// unless a process left the group.
func becomeSubreaper() {}

// killTree stops the guard's process group, which holds the command and
// every process it started that stayed in the group, the guard included.
func killTree() { _ = syscall.Kill(0, syscall.SIGKILL) }

// killDescendants does nothing: without a subreaper, the guard has no
// children but the command. A process the command started and left
// running stays in its process group, which the command's Cancel stops.
func killDescendants() {}
