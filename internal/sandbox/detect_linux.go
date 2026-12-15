//go:build linux

package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Detect returns the runner for -sandbox mode on this machine, and notes
// for the person running the server: what isn't enforced, and why.
//
// bwrap is used when mode allows it and it works here: a sandbox needs
// unprivileged user namespaces, which some systems turn off. Limits are
// enforced when the user's systemd manager can start a scope and has the
// memory, cpu and pids controllers delegated to it.
func Detect(ctx context.Context, mode string) (Runner, []string, error) {
	var r Runner
	var notes []string
	switch mode {
	case Auto, Bwrap:
		bwrap, err := exec.LookPath("bwrap")
		if err == nil {
			err = probeBwrap(ctx, bwrap)
		}
		switch {
		case err == nil:
			r.Bwrap = bwrap
			help, _ := exec.CommandContext(ctx, bwrap, "--help").CombinedOutput()
			r.BwrapSize = bytes.Contains(help, []byte("--size"))
		case mode == Bwrap:
			return Runner{}, nil, fmt.Errorf("-sandbox bwrap: %w", err)
		default:
			notes = append(notes, fmt.Sprintf("WARNING: jobs run without a sandbox (%v): a project's @tool scripts and export plugins can reach the network and every file this user can. Install bubblewrap (bwrap) to isolate them.", err))
		}
	case None:
	default:
		return Runner{}, nil, fmt.Errorf("-sandbox %q: want one of %s", mode, strings.Join(Modes, ", "))
	}
	run, err := exec.LookPath("systemd-run")
	var ctl string
	if err == nil {
		ctl, err = exec.LookPath("systemctl")
	}
	if err == nil {
		err = probeScope(ctx, run)
	}
	if err != nil {
		notes = append(notes, fmt.Sprintf("Note: per-job memory, CPU and task limits are not enforced (%v); the disk limit is.", err))
		return r, notes, nil
	}
	r.SystemdRun, r.Systemctl = run, ctl
	if r.Missing = missingControllers(ctx, ctl); len(r.Missing) > 0 {
		notes = append(notes, fmt.Sprintf("Note: the user's systemd manager has no %s controller, so the limits it sets are not enforced.", strings.Join(r.Missing, ", ")))
	}
	return r, notes, nil
}

// probeBwrap runs a command in a sandbox as jobs get one, to find out
// whether this system lets bwrap make one.
func probeBwrap(ctx context.Context, bwrap string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	args := append(BwrapArgs(Box{Env: []string{"PATH=/usr/bin:/bin"}}, false), "true")
	out, err := exec.CommandContext(ctx, bwrap, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("bwrap can't make a sandbox here (%v: %s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// probeScope starts a scope in the user's systemd manager.
func probeScope(ctx context.Context, run string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	args := append(ScopeArgs(UnitName("probe"), Limits{Tasks: 16}), "true")
	out, err := exec.CommandContext(ctx, run, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemd-run --user --scope failed (%v: %s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// missingControllers returns the cgroup controllers a scope's limits need
// that the user's manager doesn't have.
func missingControllers(ctx context.Context, ctl string) []string {
	out, err := exec.CommandContext(ctx, ctl, "--user", "show", "--property=ControlGroup", "--value").Output()
	if err != nil {
		return nil
	}
	have, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", strings.TrimSpace(string(out)), "cgroup.controllers"))
	if err != nil {
		return nil
	}
	var missing []string
	for _, c := range []string{"memory", "cpu", "pids"} {
		if !slices.Contains(strings.Fields(string(have)), c) {
			missing = append(missing, c)
		}
	}
	return missing
}

// Watch follows the scope unit while its command runs. The returned func,
// called once the command has exited, returns what the scope saw, and
// clears the scope from the manager if it failed.
func (r Runner) Watch(unit string) func() Usage {
	if !r.Limited() {
		return func() Usage { return Usage{} }
	}
	var (
		mu   sync.Mutex
		u    Usage
		cg   string
		done = make(chan struct{})
		quit = make(chan struct{})
	)
	read := func() {
		if cg == "" {
			out, err := exec.Command(r.Systemctl, "--user", "show", "--property=ControlGroup", "--value", unit).Output()
			if err != nil || strings.TrimSpace(string(out)) == "" {
				return
			}
			cg = filepath.Join("/sys/fs/cgroup", strings.TrimSpace(string(out)))
		}
		events := func(file, key string) int64 {
			data, err := os.ReadFile(filepath.Join(cg, file))
			if err != nil {
				return 0
			}
			for line := range strings.Lines(string(data)) {
				if k, v, ok := strings.Cut(strings.TrimSpace(line), " "); ok && k == key {
					n, _ := strconv.ParseInt(v, 10, 64)
					return n
				}
			}
			return 0
		}
		mu.Lock()
		defer mu.Unlock()
		u.OOM = u.OOM || events("memory.events", "oom_kill") > 0
		u.TasksMax = u.TasksMax || events("pids.events", "max") > 0
		if data, err := os.ReadFile(filepath.Join(cg, "memory.peak")); err == nil {
			if n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil {
				u.MemoryPeak = max(u.MemoryPeak, n)
			}
		}
	}
	go func() {
		defer close(done)
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			read()
			select {
			case <-quit:
				return
			case <-t.C:
			}
		}
	}()
	return func() Usage {
		close(quit)
		<-done
		read()
		// The scope records why it stopped: oom-kill when the kernel
		// killed for memory. Once stopped, it may take a moment to settle.
		for range 20 {
			out, err := exec.Command(r.Systemctl, "--user", "show", "--property=Result,ActiveState", unit).Output()
			if err != nil {
				break
			}
			props := map[string]string{}
			for line := range strings.Lines(string(out)) {
				if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
					props[k] = v
				}
			}
			if props["Result"] == "oom-kill" {
				u.OOM = true
			}
			if s := props["ActiveState"]; s != "deactivating" && s != "active" {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		_ = exec.Command(r.Systemctl, "--user", "reset-failed", unit).Run()
		return u
	}
}
