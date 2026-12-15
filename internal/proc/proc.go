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

// Command is exec.CommandContext, except that the command runs in its own
// process group (on Unix) and, when ctx is done, the whole group is stopped:
// SIGTERM first, then SIGKILL after Grace. exec.CommandContext stops only the
// command itself, so the compilers SCons started would go on writing into
// the source tree.
//
// The group does not see the terminal's Ctrl-C, so the caller's ctx must be
// cancelled on SIGINT (signal.NotifyContext) for Ctrl-C to stop it.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	setGroup(cmd)
	return cmd
}
