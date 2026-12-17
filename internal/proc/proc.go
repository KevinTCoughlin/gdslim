// Package proc runs the long external tools gdslim drives (SCons and the
// compilers it starts, the Godot editor) so that stopping one stops every
// process it started.
package proc

import (
	"context"
	"os/exec"
	"time"
)

// Grace is how long a stopped command's processes have to exit after the
// polite signal before they are killed.
var Grace = 10 * time.Second

// ProbeTimeout is how long a tool has to answer a quick question, such as
// --version, before gdslim gives up on it: a wrong or broken tool must not
// hang a build until its overall timeout.
var ProbeTimeout = 2 * time.Minute

// Probe returns a context for a quick question to a tool: ctx, bounded by
// ProbeTimeout. timedOut reports, after the tool has run, whether it was
// stopped for taking too long.
func Probe(ctx context.Context) (probe context.Context, cancel context.CancelFunc, timedOut func() bool) {
	probe, cancel = context.WithTimeout(ctx, ProbeTimeout)
	return probe, cancel, func() bool { return ctx.Err() == nil && probe.Err() != nil }
}

// Command is exec.CommandContext, except that when ctx is done, every
// process the command started is stopped with it. exec.CommandContext stops
// only the command itself, so the compilers SCons started would go on
// writing into the source tree.
//
// On Unix, the command runs in its own process group, and the whole group
// gets SIGTERM, then SIGKILL after Grace. The group does not see the
// terminal's Ctrl-C, so the caller's ctx must be cancelled on SIGINT
// (signal.NotifyContext) for Ctrl-C to stop it.
//
// On Unix, the command also runs under a guard, which stops it and every
// process it started if this process dies first, even by SIGKILL; on
// Linux, it also stops what the command leaves running when it exits. The
// guard is this program, started again: a program that uses Command runs
// as a guard, before main, when given the guard's arguments.
//
// On Windows, the command's process tree is force-stopped with taskkill /T.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	setGroup(cmd)
	return cmd
}
