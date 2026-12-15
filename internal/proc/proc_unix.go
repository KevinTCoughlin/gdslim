//go:build unix

package proc

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

func setGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// The group's id is the leader's pid. Linux and the BSDs hand out
		// pids in sequence, so the late SIGKILL reaches this group or none.
		pgid := cmd.Process.Pid
		err := syscall.Kill(-pgid, syscall.SIGTERM)
		time.AfterFunc(Grace, func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	// If the leader ignores SIGTERM, Wait kills it after Grace; the timer
	// above kills the rest of its group.
	cmd.WaitDelay = Grace
	guard(cmd)
}
