package proc

import (
	"os/exec"
	"strconv"
)

// setGroup makes stopping the command stop the whole process tree it
// started: Windows has no process groups to signal, and exec's Kill
// (TerminateProcess) stops only the command itself, so the compilers SCons
// started would go on. taskkill /T walks the tree from the command's pid
// while the command still runs, which it does when ctx ends mid-build.
func setGroup(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if err := exec.Command("taskkill", treeKillArgs(cmd.Process.Pid)...).Run(); err != nil {
			// No taskkill, or the command has already exited: stop what
			// can still be stopped.
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = Grace
}

// treeKillArgs are taskkill's arguments to force-stop pid and every
// process it started.
func treeKillArgs(pid int) []string {
	return []string{"/T", "/F", "/PID", strconv.Itoa(pid)}
}
