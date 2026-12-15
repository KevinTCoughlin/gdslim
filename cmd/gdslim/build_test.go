package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeTools writes a Godot source tree, an emsdk whose emcc and scons are
// shell scripts, and a Godot editor script that "exports" by writing files.
// It returns the flags that point gdslim build at them.
func fakeTools(t *testing.T, editorVersion string) []string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "emsdk", "bin")
	files := map[string]string{
		"godot-src/version.py": "major = 4\nminor = 8\npatch = 0\nstatus = \"stable\"\n",
		"emsdk/emsdk_env.sh":   "export PATH=\"" + bin + ":$PATH\"\n",
		"emsdk/bin/emcc":       "#!/bin/sh\necho 'emcc (Emscripten gcc/clang-like replacement + linker emulating GNU ld) 6.0.12 (abc)'\n",
		"emsdk/bin/scons":      "#!/bin/sh\n[ \"$1\" = --version ] && exit 0\nmkdir -p bin && echo slim >bin/godot.web.template_release.wasm32.nothreads.zip\n",
		"official.zip":         "official",
		"godot": `#!/bin/sh
case "$*" in
*--version*) echo ` + editorVersion + ` ;;
*--export-release*) for last; do :; done; d=$(dirname "$last")
	for f in index.html index.wasm index.pck; do echo "$*" >"$d/$f"; done ;;
esac
`,
	}
	for name, text := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return []string{
		"-godot", filepath.Join(root, "godot"), "-godot-src", filepath.Join(root, "godot-src"),
		"-emsdk", filepath.Join(root, "emsdk"), "-scons", "scons",
		"-official-template", filepath.Join(root, "official.zip"), "-cache", filepath.Join(root, "cache"),
	}
}

func TestBuildExportsOfficialAndSlim(t *testing.T) {
	dir := writeProject(t, smallProject)
	profile := filepath.Join(t.TempDir(), "p.gdbuild")
	if code := run([]string{"analyze", "-o", profile, dir}, &bytes.Buffer{}, &bytes.Buffer{}); code != 0 {
		t.Fatal("analyze failed")
	}
	out := filepath.Join(t.TempDir(), "web")
	args := append(fakeTools(t, "4.8.stable.official.6b1d9928d"),
		"-profile", profile, "-exclude-filter", "tests/*", "-o", out, dir)
	var stdout, stderr bytes.Buffer
	if code := run(append([]string{"build"}, args...), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var r buildReport
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
		t.Fatalf("stdout: %v\n%s", err, stdout.String())
	}
	if r.Preset != "safe" || r.Godot != "4.8.stable" || r.Emscripten != "6.0.12" || r.Template.Cached ||
		r.Official.Dir != filepath.Join(out, "official") || r.Slim.Template != r.Template.Template {
		t.Errorf("report = %+v", r)
	}
	if len(r.Slim.Sizes.Files) != 3 || r.Slim.Sizes.Total.Raw == 0 {
		t.Errorf("slim sizes = %+v", r.Slim.Sizes)
	}
	if saved, err := os.ReadFile(filepath.Join(out, buildFile)); err != nil || !json.Valid(saved) {
		t.Errorf("build.json: %v", err)
	}
	// The editor exported each preset from the copy, which has both presets.
	wasm, _ := os.ReadFile(filepath.Join(out, "slim", "index.wasm"))
	if !strings.Contains(string(wasm), "--path "+filepath.Join(out, "project")+" --export-release gdslim slim") {
		t.Errorf("slim export ran as %s", wasm)
	}
	cfg, _ := os.ReadFile(filepath.Join(out, "project", "export_presets.cfg"))
	if !strings.Contains(string(cfg), `exclude_filter="tests/*"`) || !strings.Contains(string(cfg), r.Template.Template) {
		t.Errorf("presets:\n%s", cfg)
	}
	if _, err := os.Stat(filepath.Join(dir, "export_presets.cfg")); err == nil {
		t.Error("the original project was changed")
	}

	// The second build takes the template from the cache.
	stdout.Reset()
	if code := run(append([]string{"build"}, args...), &stdout, &stderr); code != 0 {
		t.Fatalf("second build: exit %d: %s", code, stderr.String())
	}
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil || !r.Template.Cached {
		t.Errorf("second build: cached %v, %v", r.Template.Cached, err)
	}
}

func TestBuildErrors(t *testing.T) {
	dir := writeProject(t, smallProject)
	profile := filepath.Join(t.TempDir(), "p.gdbuild")
	if err := os.WriteFile(profile, []byte(`{"type":"build_profile"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "web")
	tests := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"no project", []string{"build"}, 2, "usage: gdslim build"},
		{"android", []string{"build", "-platform", "android", dir}, 2, "only web"},
		{"bad preset", []string{"build", "-preset", "tiny", dir}, 2, "want one of safe, smallest"},
		{"not a project", append(append([]string{"build"}, fakeTools(t, "4.8.stable.official")...), "-profile", profile, t.TempDir()), 1, "no project.godot"},
		{"no profile", append(append([]string{"build"}, fakeTools(t, "4.8.stable.official")...), "-profile", "/no/such.gdbuild", dir), 1, "gdslim analyze first"},
		{"other editor", append(append([]string{"build"}, fakeTools(t, "4.7.2.stable.fedora")...), "-profile", profile, "-o", out, dir), 1, "use the same version for both"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			if code := run(tt.args, &bytes.Buffer{}, &stderr); code != tt.code || !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("exit %d, want %d; stderr %q, want %q", code, tt.code, stderr.String(), tt.want)
			}
		})
	}
}

func TestVerifyErrors(t *testing.T) {
	scenario := filepath.Join(t.TempDir(), "s.txt")
	if err := os.WriteFile(scenario, []byte("wait 10\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"no folder", []string{"verify"}, 2, "usage: gdslim verify"},
		{"bad size", []string{"verify", "-size", "960", t.TempDir()}, 2, "WIDTHxHEIGHT"},
		{"bad tolerance", []string{"verify", "-tolerance", "300", t.TempDir()}, 2, "0 to 255"},
		{"bad scenario", []string{"verify", "-scenario", scenario, t.TempDir()}, 2, "takes no screenshot"},
		{"no build", []string{"verify", t.TempDir()}, 1, "run gdslim build first"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			if code := run(tt.args, &bytes.Buffer{}, &stderr); code != tt.code || !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("exit %d, want %d; stderr %q, want %q", code, tt.code, stderr.String(), tt.want)
			}
		})
	}
}

// TestBuildIntoTheProject builds with the output folder inside the project,
// as gdslim build . does from the project's folder: the copy the editor
// exports must not hold the output folder, nor copy itself.
func TestBuildIntoTheProject(t *testing.T) {
	dir := writeProject(t, smallProject)
	profile := filepath.Join(t.TempDir(), "p.gdbuild")
	if code := run([]string{"analyze", "-o", profile, dir}, &bytes.Buffer{}, &bytes.Buffer{}); code != 0 {
		t.Fatal("analyze failed")
	}
	out := filepath.Join(dir, "gdslim-web")
	args := append(fakeTools(t, "4.8.stable.official.6b1d9928d"), "-profile", profile, "-o", out, dir)
	for i := range 2 {
		var stderr bytes.Buffer
		if code := run(append([]string{"build"}, args...), &bytes.Buffer{}, &stderr); code != 0 {
			t.Fatalf("build %d: exit %d: %s", i+1, code, stderr.String())
		}
		if _, err := os.Stat(filepath.Join(out, "project", "gdslim-web")); err == nil {
			t.Fatalf("build %d: the project's copy holds the output folder", i+1)
		}
	}
}

// TestBuildFailureDropsOldReport: a build that fails leaves no build.json
// or verify.json from an earlier build, which gdslim verify would judge or
// a script would read as this build's verdict.
func TestBuildFailureDropsOldReport(t *testing.T) {
	dir := writeProject(t, smallProject)
	profile := filepath.Join(t.TempDir(), "p.gdbuild")
	if err := os.WriteFile(profile, []byte(`{"type":"build_profile"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	for _, f := range []string{buildFile, verifyFile} {
		if err := os.WriteFile(filepath.Join(out, f), []byte(`{"verdict":{"accepted":true}}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	args := append(fakeTools(t, "4.8.stable.official"), "-scons", "false", "-profile", profile, "-o", out, dir)
	if code := run(append([]string{"build"}, args...), &bytes.Buffer{}, &bytes.Buffer{}); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	for _, f := range []string{buildFile, verifyFile} {
		if _, err := os.Stat(filepath.Join(out, f)); err == nil {
			t.Errorf("%s from the earlier build is still there", f)
		}
	}
}

// TestVerifyFailureDropsOldVerdict: a verify run that fails leaves no
// verify.json from an earlier run.
func TestVerifyFailureDropsOldVerdict(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, verifyFile), []byte(`{"verdict":{"accepted":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"verify", dir}, &bytes.Buffer{}, &bytes.Buffer{}); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if _, err := os.Stat(filepath.Join(dir, verifyFile)); err == nil {
		t.Error("the earlier verify.json is still there")
	}
}
