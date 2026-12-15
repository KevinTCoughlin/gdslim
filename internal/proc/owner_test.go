package proc

import (
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

func TestSelfIsNotGone(t *testing.T) {
	o := Self()
	if o.PID != os.Getpid() || o.Host == "" {
		t.Errorf("Self() = %+v", o)
	}
	if runtime.GOOS == "linux" && o.Start == "" {
		t.Error("no start time on Linux")
	}
	if o.Gone() {
		t.Errorf("this process, %+v, is gone", o)
	}
}

// TestGone records a child's Owner while it runs, as a build records its
// own: it is gone once the child exits, and an Owner with the child's pid
// but another start time, as when the system hands the pid out again, is
// gone while the child still runs.
func TestGone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the child is sleep(1)")
	}
	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	self := Self()
	o := Owner{PID: child.Process.Pid, Host: self.Host}
	var err error
	if o.Start, err = startTime(o.PID); err != nil || o.Start == "" {
		t.Fatalf("startTime(child) = %q, %v", o.Start, err)
	}
	if o.Gone() {
		t.Errorf("the running child %+v is gone", o)
	}
	reused := o
	reused.Start = "another start"
	if !reused.Gone() {
		t.Error("a pid handed out again is taken for the process that recorded it")
	}
	// Taken to be running, when there is no telling.
	for _, unknown := range []Owner{
		{PID: o.PID, Host: self.Host},
		{PID: o.PID, Host: "another-host", Start: "another start"},
		{PID: 0, Host: self.Host, Start: o.Start},
	} {
		if unknown.Gone() {
			t.Errorf("%+v is gone", unknown)
		}
	}

	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	// Not yet waited for: a zombie, which has exited, once the signal
	// lands.
	if runtime.GOOS == "linux" {
		deadline := time.Now().Add(5 * time.Second)
		for !o.Gone() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if !o.Gone() {
			t.Error("the killed child, not yet waited for, is not gone")
		}
	}
	_ = child.Wait()
	if !o.Gone() {
		t.Errorf("the exited child %+v is not gone", o)
	}
}
