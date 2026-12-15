package export

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
)

func TestAddPresets(t *testing.T) {
	tests := []struct {
		name    string
		cfg     string
		indices []string
	}{
		{"no presets", "", []string{"preset.0", "preset.1"}},
		{"two presets", "[preset.0]\n\nname=\"Linux\"\n\n[preset.0.options]\n\n[preset.1]\n\nname=\"Android\"\n", []string{"preset.2", "preset.3"}},
		{"a gap", "[preset.0]\nname=\"A\"\n[preset.2]\nname=\"C\"\n", []string{"preset.1", "preset.3"}},
	}
	official := Preset{Name: "gdslim (official)"}
	slim := Preset{Name: `gdslim "slim"`, ExcludeFilter: "tests/*, addons/gut/*", Template: `C:\cache\web_nothreads_release.zip`}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := AddPresets([]byte(tt.cfg), official, slim)
			if !bytes.HasPrefix(out, []byte(tt.cfg)) {
				t.Fatalf("the original presets changed:\n%s", out)
			}
			values := analyze.ConfigValues(out)
			want := map[string]string{
				tt.indices[0] + "/name":                            `"gdslim (official)"`,
				tt.indices[0] + "/platform":                        `"Web"`,
				tt.indices[0] + ".options/custom_template/release": `""`,
				tt.indices[1] + "/name":                            `"gdslim \"slim\""`,
				tt.indices[1] + "/exclude_filter":                  `"tests/*, addons/gut/*"`,
				tt.indices[1] + ".options/custom_template/release": `"C:\\cache\\web_nothreads_release.zip"`,
				tt.indices[1] + ".options/variant/thread_support":  `false`,
			}
			for k, v := range want {
				if values[k] != v {
					t.Errorf("%s = %s, want %s", k, values[k], v)
				}
			}
		})
	}
}

func FuzzAddPresets(f *testing.F) {
	f.Add([]byte("[preset.0]\nname=\"A\"\n[preset.0.options]\n[preset.3]\n"))
	f.Add([]byte("[preset.99999999999999999999]\n"))
	f.Add([]byte(""))
	f.Fuzz(func(t *testing.T, cfg []byte) {
		out := AddPresets(cfg, Preset{Name: "a"}, Preset{Name: "b"})
		if !bytes.HasPrefix(out, cfg) {
			t.Fatal("the original changed")
		}
		// Each new preset takes an index the original did not use.
		added := presetSection.FindAllSubmatch(out[len(cfg):], -1)
		if len(added) != 2 || bytes.Equal(added[0][1], added[1][1]) {
			t.Fatalf("added sections %q", added)
		}
		for _, a := range added {
			if bytes.Contains(cfg, append(append([]byte("\n[preset."), a[1]...), ']')) ||
				bytes.HasPrefix(cfg, append(append([]byte("[preset."), a[1]...), ']')) {
				t.Fatalf("preset.%s was already there", a[1])
			}
		}
	})
}

func TestCopyProjectLeavesOutGit(t *testing.T) {
	src := t.TempDir()
	for name, text := range map[string]string{
		"project.godot":        "config_version=5\n",
		"scenes/main.tscn":     "[gd_scene]\n",
		".git/HEAD":            "ref: refs/heads/main\n",
		"addons/x/.git":        "gitdir: ../../.git/modules/x\n",
		".godot/uid_cache.bin": "uids",
	} {
		p := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(t.TempDir(), "copy")
	if err := CopyProject(src, dst); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"project.godot": true, "scenes/main.tscn": true, ".godot/uid_cache.bin": true,
		"addons/x/.git": true, ".git/HEAD": false,
	} {
		_, err := os.Stat(filepath.Join(dst, filepath.FromSlash(name)))
		if (err == nil) != want {
			t.Errorf("%s copied: %v, want %v", name, err == nil, want)
		}
	}
}

func TestMeasure(t *testing.T) {
	dir := t.TempDir()
	wasm := bytes.Repeat([]byte("wasm"), 1000)
	if err := os.WriteFile(filepath.Join(dir, "index.wasm"), wasm, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	brotli, _ := exec.LookPath("brotli")
	cache := t.TempDir()
	s, err := Measure(context.Background(), dir, brotli, cache)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Files) != 2 || s.Total.Raw != 4013 || s.Files[1].Name != "index.wasm" {
		t.Fatalf("sizes = %+v", s)
	}
	if g := s.Files[1].Gzip; g <= 0 || g >= 4000 {
		t.Errorf("gzip size of repeated text = %d", g)
	}
	if (s.Total.Brotli > 0) != (brotli != "") {
		t.Errorf("brotli %q gave %d", brotli, s.Total.Brotli)
	}
	// The second measurement comes from the cache.
	again, err := Measure(context.Background(), dir, brotli, cache)
	if err != nil || again.Total != s.Total {
		t.Errorf("cached = %+v, %v", again.Total, err)
	}
}

// fakeEditor is a shell script that "exports" by writing the three files,
// unless the preset is named "broken".
func fakeEditor(t *testing.T) Editor {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake editor is a shell script")
	}
	p := filepath.Join(t.TempDir(), "godot")
	script := `#!/bin/sh
case "$*" in
*--version*) echo 4.8.stable.official.6b1d9928d ;;
*--export-release\ broken*) echo "ERROR: no such preset"; exit 1 ;;
*--export-release*) for last; do :; done; d=$(dirname "$last"); for f in index.html index.wasm index.pck; do echo x >"$d/$f"; done ;;
esac
`
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return Editor{Path: p, Log: &bytes.Buffer{}}
}

func TestEditor(t *testing.T) {
	e := fakeEditor(t)
	ctx := context.Background()
	if v, err := e.Version(ctx); err != nil || !strings.HasPrefix(v, "4.8.stable") {
		t.Errorf("Version = %q, %v", v, err)
	}
	if err := e.Import(ctx, t.TempDir()); err != nil {
		t.Error(err)
	}
	out := filepath.Join(t.TempDir(), "web")
	if err := e.Export(ctx, t.TempDir(), "gdslim (slim)", out); err != nil {
		t.Errorf("Export: %v", err)
	}
	err := e.Export(ctx, t.TempDir(), "broken", filepath.Join(t.TempDir(), "web"))
	if err == nil || !strings.Contains(err.Error(), "wrote no index.html") {
		t.Errorf("broken export: %v", err)
	}
	if _, err := (Editor{Path: "gdslim-no-such-godot"}).Version(ctx); err == nil || !strings.Contains(err.Error(), "-godot") {
		t.Errorf("missing editor: %v", err)
	}
}

func TestTemplatesDir(t *testing.T) {
	tests := []struct{ goos, xdg, want string }{
		{"linux", "", "/home/k/.local/share/godot/export_templates"},
		{"linux", "/data", "/data/godot/export_templates"},
		{"darwin", "", "/home/k/Library/Application Support/Godot/export_templates"},
		{"windows", "", "/appdata/Godot/export_templates"},
	}
	for _, tt := range tests {
		if got := filepath.ToSlash(templatesDir(tt.goos, "/home/k", tt.xdg, "/appdata")); got != tt.want {
			t.Errorf("templatesDir(%s, %q) = %s, want %s", tt.goos, tt.xdg, got, tt.want)
		}
	}
	if _, err := OfficialTemplate("0.0.nope", "web_nothreads_release.zip"); err == nil || !strings.Contains(err.Error(), "-official-template") {
		t.Errorf("missing template: %v", err)
	}
}

// TestCopyProjectIntoItself copies a project into an output folder inside
// it, as gdslim build . does with its default -o: the copy must not copy
// itself, nor the output folder.
func TestCopyProjectIntoItself(t *testing.T) {
	src := t.TempDir()
	for _, name := range []string{"project.godot", "main.tscn", "gdslim-web/verify/start.png"} {
		p := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(src, "gdslim-web")
	dst := filepath.Join(out, "project")
	if err := CopyProject(src, dst, out); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"project.godot": true, "main.tscn": true, "gdslim-web": false} {
		if _, err := os.Stat(filepath.Join(dst, name)); (err == nil) != want {
			t.Errorf("%s copied: %v, want %v", name, err == nil, want)
		}
	}
	// Without skip, dst itself is still left out.
	dst2 := filepath.Join(src, "copy2")
	if err := CopyProject(src, dst2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst2, "copy2")); err == nil {
		t.Error("the copy copied itself")
	}
}

// TestCopyProjectSymlinks: a link out of the project still finds its
// target from the copy, and a link into the project stays in the copy.
func TestCopyProjectSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	root := t.TempDir()
	src := filepath.Join(root, "game")
	for name, text := range map[string]string{
		"game/project.godot":         "config_version=5\n",
		"game/assets/icon.svg":       "<svg/>",
		"shared/addons/x/plugin.cfg": "[plugin]\n",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	links := map[string]string{
		"addons":   "../shared/addons",                       // out, relative
		"icon.svg": "assets/icon.svg",                        // in, relative
		"abs.svg":  filepath.Join(src, "assets", "icon.svg"), // in, absolute
	}
	for name, to := range links {
		if err := os.Symlink(to, filepath.Join(src, name)); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(t.TempDir(), "copy")
	if err := CopyProject(src, dst); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "addons", "x", "plugin.cfg")); err != nil || string(data) != "[plugin]\n" {
		t.Errorf("addons in the copy: %q, %v", data, err)
	}
	for _, name := range []string{"icon.svg", "abs.svg"} {
		real, err := filepath.EvalSymlinks(filepath.Join(dst, name))
		want, _ := filepath.EvalSymlinks(filepath.Join(dst, "assets", "icon.svg"))
		if err != nil || real != want {
			t.Errorf("%s in the copy leads to %s (%v), want %s", name, real, err, want)
		}
	}
}
