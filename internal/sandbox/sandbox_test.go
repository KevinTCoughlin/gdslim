package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestScopeArgs(t *testing.T) {
	got := ScopeArgs("gdslim-x.scope", Limits{Memory: 8 << 30, CPUs: 2.5, Tasks: 512, Disk: 1 << 30})
	want := []string{
		"--user", "--scope", "--quiet", "--unit=gdslim-x.scope", "--property=OOMPolicy=stop",
		"--property=MemoryMax=8589934592", "--property=MemorySwapMax=0",
		"--property=CPUQuota=250%", "--property=TasksMax=512", "--",
	}
	if !slices.Equal(got, want) {
		t.Errorf("ScopeArgs =\n%q\nwant\n%q", got, want)
	}
	// No limit, no property; the disk is not the scope's.
	got = ScopeArgs("u.scope", Limits{Disk: 1 << 30})
	if want := []string{"--user", "--scope", "--quiet", "--unit=u.scope", "--property=OOMPolicy=stop", "--"}; !slices.Equal(got, want) {
		t.Errorf("ScopeArgs with no limits = %q", got)
	}
}

func TestBwrapArgs(t *testing.T) {
	b := Box{
		Home: "/home/u",
		Env:  []string{"PATH=/usr/bin", "HOME=/home/u", "BAD", "=x"},
		Mounts: []Mount{
			{Path: "/data/jobs/1/out", Write: true},
			{Path: "/data/jobs/1/project"},
			{Path: "/cache/templates", Try: true},
			{Path: "/cache"},
			{Path: "/data/jobs/1/out"}, // again, read-only: the writable one wins
			{Path: ""},
		},
		TmpSize: 1 << 20,
	}
	args := strings.Join(BwrapArgs(b, true), " ")
	for _, want := range []string{
		"--unshare-user --unshare-ipc --unshare-net --unshare-uts --unshare-cgroup-try --unshare-pid",
		"--die-with-parent --new-session --clearenv --setenv PATH /usr/bin --setenv HOME /home/u --ro-bind-try /usr /usr",
		"--proc /proc --dev /dev --size 1048576 --tmpfs /tmp --size 1048576 --tmpfs /home/u",
		// A folder before what is in it, each once.
		"--ro-bind /cache /cache --ro-bind-try /cache/templates /cache/templates --bind /data/jobs/1/out /data/jobs/1/out --ro-bind /data/jobs/1/project /data/jobs/1/project",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("bwrap args lack %q:\n%s", want, args)
		}
	}
	if strings.Contains(args, "BAD") || strings.Contains(args, "--share-net") || strings.Count(args, "/data/jobs/1/out") != 2 {
		t.Errorf("bwrap args: %s", args)
	}
	// A merged /usr's links stay links.
	if target, err := os.Readlink("/bin"); err == nil && !strings.Contains(args, "--symlink "+target+" /bin") {
		t.Errorf("/bin links to %s, but bwrap args: %s", target, args)
	}

	// Template builds keep the host's pids; an old bwrap gets no --size.
	args = strings.Join(BwrapArgs(Box{SharePID: true, TmpSize: 1 << 20}, false), " ")
	if strings.Contains(args, "--unshare-pid") || strings.Contains(args, "--size") || !strings.Contains(args, "--unshare-net") {
		t.Errorf("shared pid bwrap args: %s", args)
	}
}

func TestCommand(t *testing.T) {
	argv := []string{"/gdslim", "build", "x"}
	l := Limits{Memory: 1 << 30, Tasks: 64}
	b := Box{Home: "/h"}
	for _, c := range []struct {
		name  string
		r     Runner
		lim   Limits
		first []string
	}{
		{"as it is", Runner{}, l, []string{"/gdslim"}},
		{"scope", Runner{SystemdRun: "/systemd-run"}, l, []string{"/systemd-run", "--user"}},
		{"scope without limits", Runner{SystemdRun: "/systemd-run"}, Limits{Disk: 1}, []string{"/gdslim"}},
		{"bwrap", Runner{Bwrap: "/bwrap"}, l, []string{"/bwrap", "--unshare-user"}},
		{"both", Runner{Bwrap: "/bwrap", SystemdRun: "/systemd-run"}, l, []string{"/systemd-run", "--user"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := c.r.Command("u.scope", c.lim, b, argv)
			if !slices.Equal(got[:len(c.first)], c.first) || !slices.Equal(got[len(got)-3:], argv) {
				t.Errorf("Command = %q", got)
			}
			if c.r.Bwrap != "" && c.r.SystemdRun != "" && slices.Index(got, "/bwrap") != slices.Index(got, "--")+1 {
				t.Errorf("bwrap does not run inside the scope: %q", got)
			}
		})
	}
}

func TestToolMounts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links and #! scripts")
	}
	root := t.TempDir()
	home := filepath.Join(root, "home")
	write := func(p, text string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	link := func(target, p string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// A package manager's prefix: bin/tool links into its own cellar.
	brew := filepath.Join(root, "brew")
	write(filepath.Join(brew, "Cellar/tool/1/bin/tool"), "\x7fELF")
	tool := link("../Cellar/tool/1/bin/tool", filepath.Join(brew, "bin/tool"))
	// A virtualenv script whose interpreter links to a Python elsewhere.
	python := write(filepath.Join(home, ".local/share/py/cpython-3/bin/python3"), "\x7fELF")
	venv := filepath.Join(home, ".cache/tools/venv")
	link(python, filepath.Join(venv, "bin/python"))
	scons := write(filepath.Join(venv, "bin/scons"), "#!"+filepath.Join(venv, "bin/python")+"\nimport scons\n")
	// A program in ~/.local/bin: ~/.local holds more than programs.
	local := write(filepath.Join(home, ".local/bin/brotli"), "\x7fELF")
	// A program next to the jobs: only itself.
	data := filepath.Join(root, "cache/serve")
	exe := write(filepath.Join(root, "cache/bin/gdslim"), "\x7fELF")

	paths := func(ms []Mount) []string {
		var out []string
		for _, m := range ms {
			if m.Write || !m.Try {
				t.Errorf("mount %+v: want read-only, tried", m)
			}
			out = append(out, m.Path)
		}
		return out
	}
	for _, c := range []struct {
		name, path string
		want       []string
	}{
		{"prefix", tool, []string{brew, filepath.Join(brew, "Cellar/tool/1")}},
		{"script", scons, []string{venv, filepath.Join(home, ".local/share/py/cpython-3")}},
		{"home's own folder", local, []string{local}},
		{"holds the jobs", exe, []string{exe}},
		{"system", "/usr/bin/env", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := paths(ToolMounts(c.path, home, data)); !slices.Equal(got, c.want) {
				t.Errorf("ToolMounts(%s) = %q, want %q", c.path, got, c.want)
			}
		})
	}
}

func TestParseBytes(t *testing.T) {
	for in, want := range map[string]int64{"0": 0, "1234": 1234, "8G": 8 << 30, "512m": 512 << 20, "1T": 1 << 40, "64K": 64 << 10} {
		if got, err := ParseBytes(in); err != nil || got != want {
			t.Errorf("ParseBytes(%q) = %d, %v; want %d", in, got, err, want)
		}
		if got, _ := ParseBytes(FormatBytes(want)); got != want {
			t.Errorf("FormatBytes(%d) = %q does not read back", want, FormatBytes(want))
		}
	}
	for _, in := range []string{"", "G", "-1G", "1.5G", "8GB", "99999999999T"} {
		if _, err := ParseBytes(in); err == nil {
			t.Errorf("ParseBytes(%q) succeeded", in)
		}
	}
	if FormatBytes(1536) != "1536" || FormatBytes(8<<30) != "8G" {
		t.Errorf("FormatBytes: %s %s", FormatBytes(1536), FormatBytes(8<<30))
	}
}

func TestDescribe(t *testing.T) {
	l := Limits{Memory: 8 << 30, CPUs: 4, Tasks: 4096, Disk: 16 << 30}
	got := Runner{Bwrap: "/bwrap", SystemdRun: "/sr"}.Describe(l)
	if want := "bwrap (no network, private /tmp and home, writes only to the job's output); limits: memory 8G, 4 CPUs, 4096 tasks, disk 16G"; got != want {
		t.Errorf("Describe = %q, want %q", got, want)
	}
	if got := (Runner{}).Describe(l); got != "no sandbox; limits: disk 16G" {
		t.Errorf("Describe with nothing = %q", got)
	}
}

func TestRunnerEnforced(t *testing.T) {
	for _, c := range []struct {
		r    Runner
		want string
	}{
		{Runner{}, "no systemd user manager"},
		{Runner{Bwrap: "bwrap"}, "no systemd user manager"},
		{Runner{SystemdRun: "systemd-run", Missing: []string{"memory", "pids"}}, "no memory, pids controller"},
		{Runner{SystemdRun: "systemd-run"}, ""},
	} {
		why := c.r.Unenforced()
		if c.r.Enforced() != (c.want == "") || (c.want == "") != (why == "") || !strings.Contains(why, c.want) {
			t.Errorf("%+v: Enforced %v, Unenforced %q; want %q", c.r, c.r.Enforced(), why, c.want)
		}
	}
}

// Every size the flags take is in range, and FormatBytes writes it as
// ParseBytes reads it.
func FuzzParseBytes(f *testing.F) {
	for _, s := range []string{"8G", "16g", "0", "64M", "4611686018427387904", "4194304T", "-1", " 1K ", "1KK", "+5"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		n, err := ParseBytes(s)
		if err != nil {
			return
		}
		if n < 0 || n > 1<<62 {
			t.Fatalf("ParseBytes(%q) = %d, out of range", s, n)
		}
		if back, err := ParseBytes(FormatBytes(n)); err != nil || back != n {
			t.Fatalf("ParseBytes(FormatBytes(%d)) = %d, %v", n, back, err)
		}
	})
}
