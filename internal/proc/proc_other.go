//go:build !unix && !windows

package proc

import "os/exec"

// setGroup leaves the command as exec.CommandContext made it: on other
// systems, stopping it stops only the command itself.
func setGroup(*exec.Cmd) {}
