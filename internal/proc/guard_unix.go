//go:build unix

package proc

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"
)

// guardArg, as the first argument of this program, makes it run as a
// guard: the parent of the command named by the arguments after it.
const guardArg = "-gdslim-proc-guard"

// A guard runs before main, in whatever program imports this package: the
// program starts itself again to be one.
func init() {
	if len(os.Args) > 3 && os.Args[1] == guardArg {
		// syscall.Exit, not os.Exit: the guard has nothing to flush, and
		// in a program built with -race, os.Exit waits a second for
		// reports, which every command would wait too.
		syscall.Exit(runGuard(os.Args[2], os.Args[3:]))
	}
}

// guard makes cmd run under a guard: this program, started again as the
// command's parent. The guard stops the command and every process it
// started when this process dies, even by SIGKILL, when nothing in this
// process can run to stop them. Process groups alone don't do that: the
// group outlives its starter, and the compilers SCons started go on
// writing into the source tree after the build that locked the tree is
// gone, so the next build would build on top of them.
//
// The guard holds the read end of a pipe whose only write end is this
// process's. The system closes it when this process exits, however it
// exits, and the guard's read returns.
//
// cmd is left as it is if the guard can't be set up: it then runs as
// before, stopped with its process group only while this process runs.
func guard(cmd *exec.Cmd) {
	if cmd.Err != nil || cmd.Path == "" {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	r, w, err := os.Pipe()
	if err != nil {
		return
	}
	cmd.Args = append([]string{self, guardArg, cmd.Path}, cmd.Args...)
	cmd.Path = self
	// The guard's fd 3. os.Pipe opens both ends close-on-exec, so no other
	// process this one starts holds w, and only this one keeps the pipe
	// open.
	cmd.ExtraFiles = []*os.File{r}
	// w must stay open as long as cmd may run: closing it, as the garbage
	// collector would once nothing refers to it, tells the guard this
	// process is gone. cmd refers to it through Cancel; a cmd that is
	// started and then dropped without Wait is stopped when collected.
	cancel := cmd.Cancel
	cmd.Cancel = func() error {
		runtime.KeepAlive(w)
		return cancel()
	}
}

// runGuard runs the command path with argv and returns the status to exit
// with: the command's, once it and everything it started have exited. It
// stops them all if its parent dies first.
func runGuard(path string, argv []string) int {
	// fd 3 is the read end of the parent's pipe: EOF there means the
	// parent is gone. The command must not hold it.
	syscall.CloseOnExec(3)
	parent := os.NewFile(3, "parent")
	becomeSubreaper()
	// The command's process group gets SIGTERM, Ctrl-C and hangups too;
	// the guard stays until the command and what it started are gone, so
	// its parent's Wait returns only then. Caught, not ignored: ignoring
	// would pass to the command through exec.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)

	cmd := &exec.Cmd{Path: path, Args: argv, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	if err := cmd.Start(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "gdslim: %v\n", err)
		return 127
	}
	orphaned := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, parent)
		close(orphaned)
	}()
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	select {
	case <-exited:
		// What the command left running, it doesn't wait for: stop it.
		killDescendants()
		return exitStatus(cmd.ProcessState)
	case <-orphaned:
		killTree()
		return 1
	}
}

// exitStatus exits as the command did: with its code, or, if a signal
// stopped it, by that signal.
func exitStatus(ps *os.ProcessState) int {
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		sig := ws.Signal()
		signal.Reset(sig)
		_ = syscall.Kill(os.Getpid(), sig)
		time.Sleep(100 * time.Millisecond) // for the signal to land
		return 128 + int(sig)
	}
	return ps.ExitCode()
}
