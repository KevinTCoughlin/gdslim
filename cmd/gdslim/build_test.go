package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
	"github.com/kevintcoughlin/gdslim/internal/export"
	"github.com/kevintcoughlin/gdslim/internal/proc"
	"github.com/kevintcoughlin/gdslim/internal/template"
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
		// SCons names its output after the variant it is asked for.
		"emsdk/bin/scons": `#!/bin/sh
[ "$1" = --version ] && exit 0
t=template_release s=.nothreads
for a; do case "$a" in target=*) t=${a#target=} ;; threads=yes) s= ;; esac; done
mkdir -p bin && echo "slim $t$s" >bin/godot.web.$t.wasm32$s.zip
`,
		"official.zip": "official",
		"godot": `#!/bin/sh
case "$*" in
*--version*) echo ` + editorVersion + ` ;;
*--export-release*|*--export-debug*) for last; do :; done; d=$(dirname "$last")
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
		"-editor", filepath.Join(root, "godot"), "-godot-src", filepath.Join(root, "godot-src"),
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
		"-profile", profile, "-exclude", "tests/*", "-o", out, dir)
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
	// The baseline: the same toolchain and flags, no profile, exported with
	// the official export's files.
	if bt := r.BaselineTemplate; !bt.Key.Baseline() || bt.Hash == r.Template.Hash || bt.Cached ||
		!slices.Equal(bt.Key.Flags, r.Template.Key.Flags) || bt.Key.Emscripten != r.Emscripten ||
		r.Baseline.Dir != filepath.Join(out, "baseline") || r.Baseline.Template != bt.Template {
		t.Errorf("baseline = %+v, template %+v", r.Baseline, bt)
	}
	if total, _ := split(r.Baseline.Sizes); total.Raw == 0 || r.Sizes.Baseline != total {
		t.Errorf("sizes = %+v, baseline total %+v", r.Sizes, total)
	}
	if sum := r.Sizes.Toolchain.plus(r.Sizes.Profile).plus(r.Sizes.Excludes); sum != r.Sizes.Saved {
		t.Errorf("sizes = %+v: the parts add up to %+v", r.Sizes, sum)
	}
	for _, line := range []string{"Official ", "Baseline ", "Slim "} {
		if !strings.Contains(stderr.String(), "\n"+line) {
			t.Errorf("stderr lacks %q:\n%s", line, stderr.String())
		}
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
	if !strings.Contains(string(cfg), `exclude_filter="tests/*"`) || !strings.Contains(string(cfg), r.Template.Template) ||
		!strings.Contains(string(cfg), `name="gdslim baseline"`) || !strings.Contains(string(cfg), r.BaselineTemplate.Template) {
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
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil || !r.Template.Cached || !r.BaselineTemplate.Cached {
		t.Errorf("second build: cached %v, baseline cached %v, %v", r.Template.Cached, r.BaselineTemplate.Cached, err)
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
		{"other platform", []string{"build", "-platform", "ios", dir}, 2, "want web or android"},
		{"android without a preset", []string{"build", "-platform", "android", dir}, 1, "no Android export preset"},
		{"android debug", []string{"build", "-platform", "android", "-debug", dir}, 2, "release engine only"},
		{"android from cache", []string{"build", "-platform", "android", "-from-cache", "x", dir}, 2, "-from-cache is for Web"},
		{"android package", []string{"build", "-platform", "android", "-android-package", "game", dir}, 2, "want an application id"},
		{"web package", []string{"build", "-android-package", "com.example.game", dir}, 2, "-platform android"},
		{"bad preset", []string{"build", "-preset", "tiny", dir}, 2, "want one of safe, smallest"},
		{"not a project", append(append([]string{"build"}, fakeTools(t, "4.8.stable.official")...), "-profile", profile, t.TempDir()), 1, "no project.godot"},
		{"no profile", append(append([]string{"build"}, fakeTools(t, "4.8.stable.official")...), "-profile", "/no/such.gdbuild", dir), 1, "leave out -profile"},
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
	// A build.json from before baselines.
	oldBuild := t.TempDir()
	if err := os.WriteFile(filepath.Join(oldBuild, buildFile), []byte(`{"preset":"safe","official":{"dir":"/o"},"slim":{"dir":"/s"}}`), 0o644); err != nil {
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
		{"no baseline", []string{"verify", oldBuild}, 2, "pass -against official"},
		{"bad against", []string{"verify", "-against", "slim", oldBuild}, 2, "want baseline or official"},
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

// TestBuildAnalyzesTheProject: with no -profile, build analyzes the project
// itself, with the same -exclude, and gets the profile gdslim analyze
// writes, so the template is the one a separate analyze would have built.
func TestBuildAnalyzesTheProject(t *testing.T) {
	dir := writeProject(t, smallProject)
	profile := filepath.Join(t.TempDir(), "p.gdbuild")
	if code := run([]string{"analyze", "-exclude", "tests/*", "-o", profile, dir}, &bytes.Buffer{}, &bytes.Buffer{}); code != 0 {
		t.Fatal("analyze failed")
	}
	tools := fakeTools(t, "4.8.stable.official.6b1d9928d")
	out := filepath.Join(t.TempDir(), "web")
	var stdout, stderr bytes.Buffer
	if code := run(append(append([]string{"build"}, tools...), "-exclude", "tests/*", "-o", out, dir), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var r buildReport
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Profile != filepath.Join(out, profileFile) || r.Analysis != filepath.Join(out, analysisFile) || r.Template.Cached ||
		!r.ExportPreset.Stock || r.ExcludeFilter != "tests/*" {
		t.Errorf("report = %+v", r)
	}
	if !strings.Contains(stderr.String(), "no Web export preset; exporting with gdslim's stock preset") {
		t.Errorf("stderr: %s", stderr.String())
	}
	want, _ := os.ReadFile(profile)
	if got, err := os.ReadFile(r.Profile); err != nil || !bytes.Equal(got, want) {
		t.Errorf("build's profile differs from analyze's:\n%s\nwant\n%s", got, want)
	}
	var a report
	data, _ := os.ReadFile(r.Analysis)
	if err := json.Unmarshal(data, &a); err != nil || a.Profile != r.Profile || slices.Contains(a.UsedClasses, "Camera3D") {
		t.Errorf("analysis %v: %s", err, data)
	}

	// The separate analyze's profile hits the same cache entry.
	stdout.Reset()
	if code := run(append(append([]string{"build"}, tools...), "-profile", profile, "-exclude", "tests/*", "-o", t.TempDir(), dir), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var again buildReport
	if err := json.Unmarshal(stdout.Bytes(), &again); err != nil || !again.Template.Cached || again.Template.Hash != r.Template.Hash || again.Analysis != "" {
		t.Errorf("with -profile: %+v, %v", again.Template, err)
	}
}

// webPresetCfg is a project's own Web preset with options other than the
// defaults, and encryption on.
const webPresetCfg = `[preset.0]

name="itch.io"
platform="Web"
runnable=true
export_filter="all_resources"
include_filter=""
exclude_filter="*.md"
export_path="build/index.html"
encrypt_pck=true

[preset.0.options]

custom_template/release="/somewhere/else.zip"
variant/thread_support=false
vram_texture_compression/for_mobile=true
html/custom_html_shell="res://shell.html"
html/head_include="<meta name=\"x\" content=\"y\">"
html/canvas_resize_policy=0
progressive_web_app/enabled=true
`

func TestBuildWithTheProjectsWebPreset(t *testing.T) {
	files := maps.Clone(smallProject)
	files["export_presets.cfg"] = webPresetCfg
	dir := writeProject(t, files)
	out := filepath.Join(t.TempDir(), "web")
	var stdout, stderr bytes.Buffer
	if code := run(append(append([]string{"build"}, fakeTools(t, "4.8.stable.official")...), "-exclude", "tests/*", "-o", out, dir), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var r buildReport
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	p := r.ExportPreset
	if p.Stock || p.Name != "itch.io" || p.ExcludeFilter != "*.md" || r.ExcludeFilter != "*.md, tests/*" ||
		p.Options["html/canvas_resize_policy"] != "0" || len(p.Notes) != 2 {
		t.Errorf("report = %+v", r)
	}
	if _, ok := p.Options["custom_template/release"]; ok {
		t.Error("the report shows the preset's template, which neither export used")
	}
	if !strings.Contains(stderr.String(), `the project's Web export preset "itch.io"`) {
		t.Errorf("stderr: %s", stderr.String())
	}
	cfg, err := os.ReadFile(filepath.Join(out, "project", "export_presets.cfg"))
	if err != nil {
		t.Fatal(err)
	}
	for name, exclude := range map[string]string{"gdslim official": "*.md", "gdslim slim": "*.md, tests/*"} {
		got, ok, err := export.ProjectWebPreset(cfg, name)
		if !ok || err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for k, v := range map[string]string{
			"html/custom_html_shell": `"res://shell.html"`, "html/head_include": `"<meta name=\"x\" content=\"y\">"`,
			"html/canvas_resize_policy": "0", "progressive_web_app/enabled": "true", "vram_texture_compression/for_mobile": "true",
		} {
			if got.Options[k] != v {
				t.Errorf("%s: %s = %s, want %s", name, k, got.Options[k], v)
			}
		}
		if got.Setting("exclude_filter") != exclude || got.Settings["encrypt_pck"] != "false" {
			t.Errorf("%s: %v", name, got.Settings)
		}
	}
	// The analysis left out what the preset leaves out, too.
	var a report
	data, _ := os.ReadFile(r.Analysis)
	if err := json.Unmarshal(data, &a); err != nil || !strings.Contains(string(data), `"exclude_filter": "*.md, tests/*"`) {
		t.Errorf("analysis %v: %s", err, data)
	}
}

func TestBuildRefusesExtensions(t *testing.T) {
	for option, want := range map[string]string{
		"variant/extensions_support": "dlink",
		"variant/thread_support":     "cannot read", // set to an array below
	} {
		files := maps.Clone(smallProject)
		value := "true"
		if option == "variant/thread_support" {
			value = "[true]"
		}
		files["export_presets.cfg"] = strings.Replace(webPresetCfg, "variant/thread_support=false", option+"="+value, 1)
		dir := writeProject(t, files)
		out := filepath.Join(t.TempDir(), "web")
		var stderr bytes.Buffer
		if code := run(append(append([]string{"build"}, fakeTools(t, "4.8.stable.official")...), "-o", out, dir), &bytes.Buffer{}, &stderr); code != 1 ||
			!strings.Contains(stderr.String(), want) || !strings.Contains(stderr.String(), "-export-preset none") {
			t.Errorf("%s: exit %d: %s", option, code, stderr.String())
		}
		if _, err := os.Stat(out); err == nil {
			t.Errorf("%s: refused, but only after starting the build", option)
		}
		// -export-preset none exports with the stock preset instead.
		stderr.Reset()
		if code := run(append(append([]string{"build"}, fakeTools(t, "4.8.stable.official")...), "-export-preset", "none", "-o", out, dir), &bytes.Buffer{}, &stderr); code != 0 {
			t.Errorf("%s with -export-preset none: %s", option, stderr.String())
		}
	}
}

// TestBuildVariants: the preset's thread support and -debug pick the
// template variant of all three exports: the official template's name,
// the SCons arguments, the preset's template option and the editor's
// export mode, and build.json says which it was.
func TestBuildVariants(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("HOME", data)
	t.Setenv("APPDATA", data)
	installed := filepath.Join(export.TemplatesRoot(), "4.8.stable")
	if err := os.MkdirAll(installed, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"web_nothreads_release.zip", "web_release.zip", "web_nothreads_debug.zip", "web_debug.zip"} {
		if err := os.WriteFile(filepath.Join(installed, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		threads, debug                       bool
		official, scons, mode, option, other string
	}{
		{false, false, "web_nothreads_release.zip", "target=template_release threads=no", "--export-release", "custom_template/release", "custom_template/debug"},
		{true, false, "web_release.zip", "target=template_release threads=yes", "--export-release", "custom_template/release", "custom_template/debug"},
		{false, true, "web_nothreads_debug.zip", "target=template_debug threads=no", "--export-debug", "custom_template/debug", "custom_template/release"},
		{true, true, "web_debug.zip", "target=template_debug threads=yes", "--export-debug", "custom_template/debug", "custom_template/release"},
	} {
		files := maps.Clone(smallProject)
		files["export_presets.cfg"] = strings.Replace(webPresetCfg, "variant/thread_support=false", "variant/thread_support="+strconv.FormatBool(tt.threads), 1)
		dir := writeProject(t, files)
		out := filepath.Join(t.TempDir(), "web")
		args := withoutOfficial(fakeTools(t, "4.8.stable.official"))
		if tt.debug {
			args = append(args, "-debug")
		}
		var stdout, stderr bytes.Buffer
		if code := run(append(append([]string{"build"}, args...), "-o", out, dir), &stdout, &stderr); code != 0 {
			t.Fatalf("%s: exit %d: %s", tt.official, code, stderr.String())
		}
		var r buildReport
		if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		v := template.Variant{Threads: tt.threads, Debug: tt.debug}
		if r.Variant != v || r.Official.Template != filepath.Join(installed, tt.official) ||
			r.Template.Key.Variant != v || r.BaselineTemplate.Key.Variant != v ||
			filepath.Base(r.Template.Template) != tt.official || filepath.Base(r.BaselineTemplate.Template) != tt.official {
			t.Errorf("%s: report variant %+v, official %s, templates %s, %s", tt.official, r.Variant, r.Official.Template, r.Template.Template, r.BaselineTemplate.Template)
		}
		for _, k := range []template.Key{r.Template.Key, r.BaselineTemplate.Key} {
			if !strings.Contains(strings.Join(k.Flags, " "), tt.scons) {
				t.Errorf("%s: flags %v", tt.official, k.Flags)
			}
		}
		cfg, _ := os.ReadFile(filepath.Join(out, "project", "export_presets.cfg"))
		for _, e := range []exportReport{r.Official, r.Baseline, r.Slim} {
			name := "gdslim " + filepath.Base(e.Dir)
			p, ok, err := export.ProjectWebPreset(cfg, name)
			if !ok || err != nil || p.Option(tt.option) != e.Template || p.Option(tt.other) != "" ||
				p.Options["variant/thread_support"] != strconv.FormatBool(tt.threads) {
				t.Errorf("%s: preset %q: %v %v %v", tt.official, name, ok, err, p.Options)
			}
			// The fake editor writes its arguments into what it exports.
			if html, _ := os.ReadFile(filepath.Join(e.Dir, "index.html")); !strings.Contains(string(html), tt.mode+" "+name) {
				t.Errorf("%s: %s exported with %s", tt.official, name, html)
			}
		}
		// A folder of templates: the variant's file in it.
		stdout.Reset()
		stderr.Reset()
		if code := run(append(append([]string{"build"}, args...), "-official-template", installed, "-o", out, dir), &stdout, &stderr); code != 0 {
			t.Errorf("%s with -official-template %s: exit %d: %s", tt.official, installed, code, stderr.String())
		} else if err := json.Unmarshal(stdout.Bytes(), &r); err != nil || r.Official.Template != filepath.Join(installed, tt.official) {
			t.Errorf("%s with -official-template a folder: official %s, %v", tt.official, r.Official.Template, err)
		}
		// Another variant's official template is refused by name.
		wrong := filepath.Join(installed, "web_nothreads_release.zip")
		if tt.official == "web_nothreads_release.zip" {
			wrong = filepath.Join(installed, "web_release.zip")
		}
		stderr.Reset()
		if code := run(append(append([]string{"build"}, args...), "-official-template", wrong, "-o", out, dir), &bytes.Buffer{}, &stderr); code != 1 ||
			!strings.Contains(stderr.String(), "pass "+tt.official) {
			t.Errorf("%s with -official-template %s: exit %d: %s", tt.official, filepath.Base(wrong), code, stderr.String())
		}
	}
}

// A folder of templates without the variant's is refused, naming it.
func TestBuildOfficialFolder(t *testing.T) {
	folder := t.TempDir()
	dir := writeProject(t, smallProject)
	args := append(withoutOfficial(fakeTools(t, "4.8.stable.official")), "-official-template", folder, "-o", filepath.Join(t.TempDir(), "web"), dir)
	var stderr bytes.Buffer
	if code := run(append([]string{"build"}, args...), &bytes.Buffer{}, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), "no web_nothreads_release.zip") {
		t.Errorf("exit %d: %s", code, stderr.String())
	}
}

// withoutOfficial drops -official-template and its value from fakeTools'
// flags, so build looks for the installed one.
func withoutOfficial(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-official-template" {
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out
}

// TestBuildGodotOverride builds a project whose project.godot names an
// older Godot than the editor's: refused with a message that suggests
// -godot, then built with -godot, without a separate analyze, as
// gdslim analyze -godot would have analyzed it.
func TestBuildGodotOverride(t *testing.T) {
	files := maps.Clone(smallProject)
	files["project.godot"] = strings.Replace(files["project.godot"], `"4.8"`, `"4.7"`, 1)
	dir := writeProject(t, files)
	tools := fakeTools(t, "4.8.stable.official.6b1d9928d")

	out := filepath.Join(t.TempDir(), "web")
	var stdout, stderr bytes.Buffer
	if code := run(append(append([]string{"build"}, tools...), "-o", out, dir), &stdout, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), "project.godot names Godot 4.7: pass -godot 4.8 to build it as a 4.8 project") {
		t.Fatalf("without -godot: exit %d: %s", code, stderr.String())
	}

	profile := filepath.Join(t.TempDir(), "p.gdbuild")
	if code := run([]string{"analyze", "-godot", "4.8", "-exclude", "tests/*", "-o", profile, dir}, &bytes.Buffer{}, &bytes.Buffer{}); code != 0 {
		t.Fatal("analyze failed")
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(append(append([]string{"build"}, tools...), "-godot", "4.8", "-exclude", "tests/*", "-o", out, dir), &stdout, &stderr); code != 0 {
		t.Fatalf("with -godot: exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "project.godot names Godot 4.7; building it as a Godot 4.8 project (-godot)") {
		t.Errorf("stderr: %s", stderr.String())
	}
	var r buildReport
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.ProjectGodot != "4.7" || r.GodotOverride != "4.8" || r.Analysis == "" {
		t.Errorf("report = %+v", r)
	}
	saved, err := os.ReadFile(filepath.Join(out, buildFile))
	if err != nil || !strings.Contains(string(saved), `"project_godot": "4.7"`) || !strings.Contains(string(saved), `"godot_override": "4.8"`) {
		t.Errorf("build.json (%v):\n%s", err, saved)
	}
	var a report
	data, _ := os.ReadFile(r.Analysis)
	if err := json.Unmarshal(data, &a); err != nil || a.GodotVersion != "4.8" {
		t.Errorf("analysis %v: %s", err, data)
	}
	want, _ := os.ReadFile(profile)
	if got, err := os.ReadFile(r.Profile); err != nil || !bytes.Equal(got, want) {
		t.Errorf("build's profile differs from analyze -godot 4.8's:\n%s\nwant\n%s", got, want)
	}

	// -godot must match the editor, as the project's version must.
	files["project.godot"] = "config_version=5\n"
	noVersion := writeProject(t, files)
	tests := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"no version, no -godot", append(append([]string{"build"}, tools...), "-o", out, noVersion), 1, "config/features in project.godot; pass -godot"},
		{"no version, -godot", append(append([]string{"build"}, tools...), "-godot", "4.8", "-o", out, noVersion), 0, "names no Godot version; building it as a Godot 4.8"},
		{"no data", append(append([]string{"build"}, tools...), "-godot", "3.6", dir), 2, "-godot 3.6: no data for Godot 3.6 (have 4.8)"},
		{"an editor and -editor", append(append([]string{"build"}, tools...), "-godot", tools[1], dir), 2, "-godot takes the Godot version, such as 4.8; the editor is -editor"},
		// -godot named the editor before: taken as one, with a note.
		{"an editor", append(append([]string{"build"}, tools[2:]...), "-godot", tools[1], "-profile", profile, "-o", out, dir), 0, "pass the editor with -editor (taking " + tools[1] + " as the editor)"},
		{"analyze, an editor", []string{"analyze", "-godot", "godot", dir}, 2, "pass the editor with -editor"},
		{"other editor", append(append([]string{"build"}, fakeTools(t, "4.7.2.stable.fedora")...), "-godot", "4.8", "-profile", profile, "-o", out, dir), 1, "use the same version for both"},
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

// TestBuildRefusesAPresetsFileGodotCannotParse: the editor loads no preset
// from an export_presets.cfg it cannot parse, such as one with a merge
// conflict, so the build is refused before the template is compiled; with
// -export-preset none, the copy exports with gdslim's presets alone.
func TestBuildRefusesAPresetsFileGodotCannotParse(t *testing.T) {
	files := maps.Clone(smallProject)
	files["export_presets.cfg"] = webPresetCfg + "\n<<<<<<< HEAD\nx=1\n=======\nx=2\n>>>>>>> other\n"
	dir := writeProject(t, files)
	out := filepath.Join(t.TempDir(), "web")
	var stderr bytes.Buffer
	if code := run(append(append([]string{"build"}, fakeTools(t, "4.8.stable.official")...), "-o", out, dir), &bytes.Buffer{}, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), "does not parse at line") || !strings.Contains(stderr.String(), "-export-preset none") {
		t.Errorf("exit %d: %s", code, stderr.String())
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("refused, but only after starting the build")
	}
	stderr.Reset()
	if code := run(append(append([]string{"build"}, fakeTools(t, "4.8.stable.official")...), "-export-preset", "none", "-o", out, dir), &bytes.Buffer{}, &stderr); code != 0 {
		t.Fatalf("-export-preset none: exit %d: %s", code, stderr.String())
	}
	cfg, _ := os.ReadFile(filepath.Join(out, "project", "export_presets.cfg"))
	if _, err := analyze.ParseConfig(cfg); err != nil {
		t.Errorf("the copy's presets don't parse: %v\n%s", err, cfg)
	}
	for _, name := range []string{"gdslim official", "gdslim baseline", "gdslim slim"} {
		if _, ok, err := export.ProjectWebPreset(cfg, name); !ok || err != nil {
			t.Errorf("%s: %v, %v", name, ok, err)
		}
	}
}

// TestBuildClearsTheBaselineExport: files an earlier build exported into
// baseline/, such as a service worker the preset no longer asks for, are
// not counted in this build's sizes.
func TestBuildClearsTheBaselineExport(t *testing.T) {
	dir := writeProject(t, smallProject)
	out := filepath.Join(t.TempDir(), "web")
	args := append(append([]string{"build"}, fakeTools(t, "4.8.stable.official")...), "-o", out, dir)
	if code := run(args, &bytes.Buffer{}, &bytes.Buffer{}); code != 0 {
		t.Fatal("first build failed")
	}
	for _, d := range []string{"official", "baseline", "slim"} {
		if err := os.WriteFile(filepath.Join(out, d, "index.service.worker.js"), []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("second build: %s", stderr.String())
	}
	var r buildReport
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]export.Sizes{"official": r.Official.Sizes, "baseline": r.Baseline.Sizes, "slim": r.Slim.Sizes} {
		if len(s.Files) != 3 {
			t.Errorf("%s: %+v", name, s.Files)
		}
	}
}

// TestBuildRefusesAnOutputFolderOverTheProject: build replaces folders in
// its output folder, so an output folder that is the project, or that
// holds it in one of those folders, would remove the project.
func TestBuildRefusesAnOutputFolderOverTheProject(t *testing.T) {
	parent := t.TempDir()
	for _, tc := range []struct{ name, project, out, want string }{
		{"the project itself", "game", "game", "is the project folder"},
		{"a project named project", "project", ".", "which build replaces"},
		{"a project named slim", "slim", ".", "which build replaces"},
		{"a project inside baseline", "baseline/game", ".", "which build replaces"},
	} {
		project := filepath.Join(parent, tc.name, tc.project)
		for name, text := range smallProject {
			p := filepath.Join(project, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		out := filepath.Join(parent, tc.name, tc.out)
		var stderr bytes.Buffer
		if code := run(append(append([]string{"build"}, fakeTools(t, "4.8.stable.official")...), "-o", out, project), &bytes.Buffer{}, &stderr); code != 1 ||
			!strings.Contains(stderr.String(), tc.want) {
			t.Errorf("%s: exit %d: %s", tc.name, code, stderr.String())
		}
		if _, err := os.Stat(filepath.Join(project, "project.godot")); err != nil {
			t.Errorf("%s: the project is gone: %v", tc.name, err)
		}
	}
}

// TestBuildGivesUpOnAToolThatHangs: a tool that never answers --version,
// such as a wrong -editor, fails the build with a clear error, instead of
// holding it until -timeout.
func TestBuildGivesUpOnAToolThatHangs(t *testing.T) {
	defer func(d time.Duration) { proc.ProbeTimeout = d }(proc.ProbeTimeout)
	proc.ProbeTimeout = time.Second
	dir := writeProject(t, smallProject)
	for _, tc := range []struct{ tool, want string }{
		{"godot", "did not answer --version"},
		{"emsdk/bin/emcc", "emcc --version did not finish"},
		{"emsdk/bin/scons", "scons --version did not finish"},
	} {
		tools := fakeTools(t, "4.8.stable.official")
		root := filepath.Dir(tools[1]) // -editor's folder
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(tc.tool)), []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		var stderr bytes.Buffer
		code := run(append(append([]string{"build"}, tools...), "-o", filepath.Join(t.TempDir(), "web"), dir), &bytes.Buffer{}, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("%s: exit %d: %s", tc.tool, code, stderr.String())
		}
		if d := time.Since(start); d > 30*time.Second {
			t.Errorf("%s: took %v", tc.tool, d)
		}
	}
}

// TestBuildCopyLeavesOutUnread: the copy the editor exports holds no
// compiler output of a cargo target folder, build says so, and -copy-all
// copies it.
func TestBuildCopyLeavesOutUnread(t *testing.T) {
	dir := writeProject(t, smallProject)
	for name, text := range map[string]string{
		"target/.rustc_info.json":        "{}",
		"target/debug/deps/libdep.rlib":  "compiler output",
		"target/debug/libgame.so":        "the library",
		"game.gdextension":               "[configuration]\nentry_symbol = \"init\"\n[libraries]\nlinux.debug.x86_64 = \"res://target/debug/libgame.so\"\n",
		"notes/.gdignore":                "",
		"notes/plan.txt":                 "never read",
		"target/debug/build/out/gen.png": "listed",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	profile := filepath.Join(t.TempDir(), "p.gdbuild")
	if err := os.WriteFile(profile, []byte(`{"type":"build_profile"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	tools := fakeTools(t, "4.8.stable.official.6b1d9928d")
	for _, tt := range []struct {
		flags []string
		left  bool
	}{{nil, true}, {[]string{"-copy-all"}, false}} {
		out := filepath.Join(t.TempDir(), "out")
		var stderr bytes.Buffer
		args := append(append(append([]string{"build"}, tools...), tt.flags...), "-profile", profile, "-o", out, dir)
		if code := run(args, &bytes.Buffer{}, &stderr); code != 0 {
			t.Fatalf("%v: exit %d: %s", tt.flags, code, stderr.String())
		}
		for name, always := range map[string]bool{
			"target/debug/deps/libdep.rlib": false, "notes/plan.txt": false,
			"target/debug/libgame.so": true, "notes/.gdignore": true, "target/debug/build/out/gen.png": true,
		} {
			_, err := os.Stat(filepath.Join(out, "project", filepath.FromSlash(name)))
			if want := always || !tt.left; (err == nil) != want {
				t.Errorf("%v: %s in the copy: %v, want %v", tt.flags, name, err == nil, want)
			}
		}
		if said := strings.Contains(stderr.String(), "Copy: left out 2 files"); said != tt.left {
			t.Errorf("%v: stderr %q", tt.flags, stderr.String())
		}
	}
}
