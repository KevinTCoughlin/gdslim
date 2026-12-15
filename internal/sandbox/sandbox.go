// Package sandbox runs the commands of gdslim serve's jobs apart from the
// machine. On Linux, a command runs in a bubblewrap (bwrap) sandbox: new
// user, process, network, IPC and UTS namespaces, so no network but its own
// loopback; an empty root with the system folders read-only; its own /tmp
// and an empty home folder; and only the folders it is given, read-only
// unless it may write them. It runs under a systemd scope of its own that
// limits its memory, CPU and processes. Elsewhere, commands run as they
// are.
//
// Building the command lines is portable; only Detect and Watch look at
// the system.
package sandbox

import (
	"cmp"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// The modes gdslim serve's -sandbox takes.
const (
	// Auto uses bwrap when it is installed and works, and runs commands
	// as they are otherwise, with a warning.
	Auto = "auto"
	// Bwrap requires bwrap.
	Bwrap = "bwrap"
	// None runs commands as they are.
	None = "none"
)

// Modes are -sandbox's values.
var Modes = []string{Auto, Bwrap, None}

// Limits bound one sandboxed command. A zero field is no limit.
type Limits struct {
	// Memory is the most bytes of memory, with no swap (MemoryMax=,
	// MemorySwapMax=0). The kernel stops the command when it needs more.
	Memory int64 `json:"memory_bytes,omitempty"`
	// CPUs is how many CPUs' worth of time it may take (CPUQuota=).
	CPUs float64 `json:"cpus,omitempty"`
	// Tasks is the most processes and threads at once (TasksMax=).
	Tasks int `json:"tasks,omitempty"`
	// Disk is the most a job's folder may hold. gdslim serve enforces it
	// itself, not the scope: see Usage.
	Disk int64 `json:"disk_bytes,omitempty"`
}

// scoped reports whether l has a limit a systemd scope enforces.
func (l Limits) scoped() bool { return l.Memory > 0 || l.CPUs > 0 || l.Tasks > 0 }

// Mount shows a host path in the sandbox, at the same path.
type Mount struct {
	Path string
	// Write lets the sandbox change it; else it is read-only.
	Write bool
	// Try skips the path if it doesn't exist, rather than failing.
	Try bool
}

// Box is what one sandboxed command sees of the machine.
type Box struct {
	// Mounts are the host paths it sees, besides the system folders.
	Mounts []Mount
	// Home is the home folder: an empty folder of the sandbox's own. The
	// host's home is not there, only what Mounts show of it.
	Home string
	// Env is the whole environment: nothing else passes in.
	Env []string
	// SharePID keeps the host's process ids, so pids the command records
	// mean the same outside: template builds record their SCons in the
	// source tree for the next build to check.
	SharePID bool
	// TmpSize is the most /tmp and the home folder may hold, if bwrap can
	// say (--size); 0 for the system's default. Their pages count as the
	// sandbox's memory, so Limits.Memory bounds them too.
	TmpSize int64
}

// Runner runs commands in sandboxes.
type Runner struct {
	// Bwrap is the bwrap program; empty runs commands as they are.
	Bwrap string
	// BwrapSize is whether this bwrap takes --size for a tmpfs.
	BwrapSize bool
	// SystemdRun is the systemd-run program; empty enforces no limits.
	SystemdRun string
	// Systemctl is the systemctl program, to read how a scope ended.
	Systemctl string
	// Missing are the cgroup controllers a scope's limits need that the
	// user's systemd manager lacks: memory, cpu or pids. Their limits are
	// set but not enforced.
	Missing []string
}

// Isolated reports whether commands run in a bwrap sandbox.
func (r Runner) Isolated() bool { return r.Bwrap != "" }

// Limited reports whether commands run under a systemd scope's limits.
func (r Runner) Limited() bool { return r.SystemdRun != "" }

// Enforced reports whether those limits hold: commands run in a scope, and
// the user's manager has every controller they need.
func (r Runner) Enforced() bool { return r.Limited() && len(r.Missing) == 0 }

// Unenforced says why the memory, CPU and task limits don't hold, or ""
// if they do.
func (r Runner) Unenforced() string {
	switch {
	case !r.Limited():
		return "there is no systemd user manager to start a scope"
	case len(r.Missing) > 0:
		return "the user's systemd manager has no " + strings.Join(r.Missing, ", ") + " controller"
	}
	return ""
}

// Mode is the sandbox commands run in: "bwrap" or "none".
func (r Runner) Mode() string {
	if r.Isolated() {
		return Bwrap
	}
	return None
}

// Command returns the command line that runs argv in box b under limits l,
// in a systemd scope named unit (which must end in ".scope"). Without bwrap
// it runs argv as it is, and without systemd-run, or with no limits, not
// in a scope. b.Env is then the environment to run it with (nil: this
// process's), as the caller sets it.
func (r Runner) Command(unit string, l Limits, b Box, argv []string) []string {
	var out []string
	if r.Limited() && l.scoped() {
		out = append(out, r.SystemdRun)
		out = append(out, ScopeArgs(unit, l)...)
	}
	if r.Isolated() {
		out = append(out, r.Bwrap)
		out = append(out, BwrapArgs(b, r.BwrapSize)...)
	}
	return append(out, argv...)
}

// ScopeArgs are systemd-run's arguments, before the command, that run it in
// a scope named unit with limits l. The scope stops everything in it when
// the kernel kills one of its processes for memory (OOMPolicy=stop), and
// its Result is then "oom-kill".
func ScopeArgs(unit string, l Limits) []string {
	args := []string{"--user", "--scope", "--quiet", "--unit=" + unit, "--property=OOMPolicy=stop"}
	if l.Memory > 0 {
		args = append(args, "--property=MemoryMax="+strconv.FormatInt(l.Memory, 10), "--property=MemorySwapMax=0")
	}
	if l.CPUs > 0 {
		args = append(args, "--property=CPUQuota="+strconv.FormatFloat(l.CPUs*100, 'f', -1, 64)+"%")
	}
	if l.Tasks > 0 {
		args = append(args, "--property=TasksMax="+strconv.Itoa(l.Tasks))
	}
	return append(args, "--")
}

// systemDirs are the host's folders every sandbox sees read-only: programs,
// libraries and configuration, no one's files. A merged /usr's /bin and
// /lib are links into /usr, and stay links.
var systemDirs = []string{"/usr", "/etc", "/opt", "/bin", "/sbin", "/lib", "/lib32", "/lib64"}

// BwrapArgs are bwrap's arguments, before the command, for box b. size is
// whether bwrap takes --size.
func BwrapArgs(b Box, size bool) []string {
	args := []string{
		// A new user, IPC, network, UTS and cgroup namespace, and a new
		// process namespace unless the host's pids must hold.
		"--unshare-user", "--unshare-ipc", "--unshare-net", "--unshare-uts", "--unshare-cgroup-try",
	}
	if !b.SharePID {
		args = append(args, "--unshare-pid")
	}
	args = append(args,
		// Everything in it ends with bwrap, and a command can't push input
		// into the server's terminal (TIOCSTI).
		"--die-with-parent", "--new-session",
		"--clearenv",
	)
	for _, kv := range b.Env {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || name == "" {
			continue
		}
		args = append(args, "--setenv", name, value)
	}
	for _, d := range systemDirs {
		if target, err := os.Readlink(d); err == nil {
			args = append(args, "--symlink", target, d)
			continue
		}
		args = append(args, "--ro-bind-try", d, d)
	}
	args = append(args, "--proc", "/proc", "--dev", "/dev")
	tmpfs := func(p string) {
		if size && b.TmpSize > 0 {
			args = append(args, "--size", strconv.FormatInt(b.TmpSize, 10))
		}
		args = append(args, "--tmpfs", p)
	}
	tmpfs("/tmp")
	if b.Home != "" && b.Home != "/tmp" {
		tmpfs(b.Home)
	}
	for _, m := range sortMounts(b.Mounts) {
		op := "--ro-bind"
		if m.Write {
			op = "--bind"
		}
		if m.Try {
			op += "-try"
		}
		args = append(args, op, m.Path, m.Path)
	}
	return args
}

// sortMounts returns the mounts with duplicates merged (one that may
// write wins), a folder before what is inside it, so an inner mount is
// not hidden by its folder's.
func sortMounts(ms []Mount) []Mount {
	byPath := map[string]Mount{}
	for _, m := range ms {
		if m.Path == "" {
			continue
		}
		m.Path = filepath.Clean(m.Path)
		if have, ok := byPath[m.Path]; ok {
			m.Write = m.Write || have.Write
			m.Try = m.Try && have.Try
		}
		byPath[m.Path] = m
	}
	out := make([]Mount, 0, len(byPath))
	for _, m := range byPath {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b Mount) int {
		return cmp.Or(cmp.Compare(depth(a.Path), depth(b.Path)), cmp.Compare(a.Path, b.Path))
	})
	return out
}

func depth(p string) int { return strings.Count(filepath.ToSlash(p), "/") }

// ToolMounts returns what a sandbox needs to see to run the program at
// path: the program and each link on the way to it, and for a program in
// a prefix's bin folder (such as /home/linuxbrew/.linuxbrew/bin), that
// whole prefix, where its libraries are. A script's interpreter (#!) is
// followed too. Programs in the system folders need nothing.
//
// A prefix that is the home folder, one of its own folders (such as
// ~/.local), or holds any of deny (such as the jobs' folder) is never
// shown whole: only the program itself.
func ToolMounts(path, home string, deny ...string) []Mount {
	var out []Mount
	seen := map[string]bool{}
	var visit func(p string, depth int)
	visit = func(p string, depth int) {
		if depth > 8 || p == "" || seen[p] {
			return
		}
		seen[p] = true
		if !filepath.IsAbs(p) || inSystem(p) {
			return
		}
		if m := (Mount{Path: prefixOf(p, home, deny), Try: true}); !slices.Contains(out, m) {
			out = append(out, m)
		}
		if target, err := os.Readlink(p); err == nil {
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(p), target)
			}
			visit(filepath.Clean(target), depth+1)
			return
		}
		if interp := interpreter(p); interp != "" {
			visit(interp, depth+1)
		}
	}
	visit(filepath.Clean(path), 0)
	return out
}

// inSystem reports whether p is in a folder every sandbox sees.
func inSystem(p string) bool {
	for _, d := range systemDirs {
		if within(p, d) {
			return true
		}
	}
	return false
}

// within reports whether p is dir or inside it.
func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// prefixOf returns what to show for the program p: its prefix if p is in
// the prefix's bin folder and the prefix may be shown, else p.
func prefixOf(p, home string, deny []string) string {
	dir := filepath.Dir(p)
	if filepath.Base(dir) != "bin" {
		return p
	}
	prefix := filepath.Dir(dir)
	if prefix == "/" || depth(prefix) < 2 {
		return p
	}
	if home != "" && (within(home, prefix) || filepath.Dir(prefix) == filepath.Clean(home)) {
		return p
	}
	for _, d := range deny {
		if d != "" && within(d, prefix) {
			return p
		}
	}
	return prefix
}

// interpreter returns the program a script's #! line names, or "".
func interpreter(p string) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	var buf [256]byte
	n, _ := f.Read(buf[:])
	line, _, _ := strings.Cut(string(buf[:n]), "\n")
	rest, ok := strings.CutPrefix(line, "#!")
	if !ok {
		return ""
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// UnitName returns a new scope name for what: gdslim-<what>-<random>.scope.
func UnitName(what string) string {
	return "gdslim-" + what + "-" + strings.ToLower(rand.Text()[:10]) + ".scope"
}

// Usage is what a command's scope saw.
type Usage struct {
	// OOM: the kernel killed a process for memory, and the scope then
	// stopped the rest.
	OOM bool
	// TasksMax: a process could not start one more task.
	TasksMax bool
	// MemoryPeak is the most memory in use at once, in bytes; 0 if
	// unknown.
	MemoryPeak int64
}

// ParseBytes reads a size: a number of bytes, or one with K, M, G or T
// after it (powers of 1024, as systemd reads them), such as 8G.
func ParseBytes(s string) (int64, error) {
	s = strings.TrimSpace(s)
	mult := int64(1)
	if n := len(s); n > 0 {
		switch strings.ToUpper(s[n-1:]) {
		case "K":
			mult = 1 << 10
		case "M":
			mult = 1 << 20
		case "G":
			mult = 1 << 30
		case "T":
			mult = 1 << 40
		}
		if mult > 1 {
			s = s[:n-1]
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v < 0 || v > (1<<62)/mult {
		return 0, fmt.Errorf("%q: want a number of bytes, or one with K, M, G or T, such as 8G", s)
	}
	return v * mult, nil
}

// FormatBytes writes a size as ParseBytes reads it, in the largest unit
// that keeps it whole.
func FormatBytes(n int64) string {
	for _, u := range []struct {
		suffix string
		size   int64
	}{{"T", 1 << 40}, {"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10}} {
		if n >= u.size && n%u.size == 0 {
			return strconv.FormatInt(n/u.size, 10) + u.suffix
		}
	}
	return strconv.FormatInt(n, 10)
}

// Describe says, for a person, how a runner isolates and limits commands.
func (r Runner) Describe(l Limits) string {
	var parts []string
	if r.Isolated() {
		parts = append(parts, "bwrap (no network, private /tmp and home, writes only to the job's output)")
	} else {
		parts = append(parts, "no sandbox")
	}
	var lim []string
	if r.Limited() {
		if l.Memory > 0 {
			lim = append(lim, "memory "+FormatBytes(l.Memory))
		}
		if l.CPUs > 0 {
			lim = append(lim, strconv.FormatFloat(l.CPUs, 'f', -1, 64)+" CPUs")
		}
		if l.Tasks > 0 {
			lim = append(lim, strconv.Itoa(l.Tasks)+" tasks")
		}
	}
	if l.Disk > 0 {
		lim = append(lim, "disk "+FormatBytes(l.Disk))
	}
	if len(lim) > 0 {
		parts = append(parts, "limits: "+strings.Join(lim, ", "))
	}
	return strings.Join(parts, "; ")
}
