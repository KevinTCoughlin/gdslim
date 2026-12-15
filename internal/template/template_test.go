package template

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
)

const profile = `{
	"type": "build_profile",
	"disabled_classes": ["Node3D", "Camera3D"],
	"disabled_build_options": {"disable_3d": true, "module_text_server_adv_enabled": true}
}`

func TestEffectiveProfile(t *testing.T) {
	safe, err := EffectiveProfile([]byte(profile), Presets["safe"])
	if err != nil {
		t.Fatal(err)
	}
	var bp analyze.BuildProfile
	if err := json.Unmarshal(safe, &bp); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(bp.DisabledClasses, []string{"Camera3D", "Node3D"}) ||
		!bp.DisabledBuildOptions["disable_3d"] || !bp.DisabledBuildOptions["module_text_server_adv_enabled"] {
		t.Errorf("safe profile = %+v", bp)
	}

	// The same profile, written differently, encodes the same.
	again, err := EffectiveProfile([]byte(`{"disabled_build_options":{"module_text_server_adv_enabled":true,"disable_3d":true},
		"disabled_classes":["Node3D","Camera3D","Node3D"],"type":"build_profile"}`), Presets["safe"])
	if err != nil || !bytes.Equal(safe, again) {
		t.Errorf("not canonical (err %v):\n%s\n%s", err, safe, again)
	}

	// Smallest overrides the text server, which the profile set.
	small, err := EffectiveProfile([]byte(profile), Presets["smallest"])
	if err != nil {
		t.Fatal(err)
	}
	bp = analyze.BuildProfile{}
	if err := json.Unmarshal(small, &bp); err != nil {
		t.Fatal(err)
	}
	if bp.DisabledBuildOptions["module_text_server_adv_enabled"] || !bp.DisabledBuildOptions["module_text_server_fb_enabled"] ||
		!bp.DisabledBuildOptions["disable_3d"] {
		t.Errorf("smallest options = %v", bp.DisabledBuildOptions)
	}

	for _, bad := range []string{``, `[]`, `{"type":"feature_profile"}`} {
		if _, err := EffectiveProfile([]byte(bad), Presets["safe"]); err == nil {
			t.Errorf("EffectiveProfile(%q) succeeded", bad)
		}
	}
}

func TestKey(t *testing.T) {
	p := []byte(profile)
	base := NewKey("4.8.stable", "6.0.12", p, Flags(Presets["safe"]))
	if base.Hash() != NewKey("4.8.stable", "6.0.12", p, reversed(Flags(Presets["safe"]))).Hash() {
		t.Error("flag order changes the key")
	}
	changed := map[string]Key{
		"godot":      NewKey("4.8.1.stable", "6.0.12", p, Flags(Presets["safe"])),
		"emscripten": NewKey("4.8.stable", "6.0.13", p, Flags(Presets["safe"])),
		"profile":    NewKey("4.8.stable", "6.0.12", append(slices.Clone(p), ' '), Flags(Presets["safe"])),
		"flags":      NewKey("4.8.stable", "6.0.12", p, Flags(Presets["smallest"])[:3]),
	}
	for what, k := range changed {
		if k.Hash() == base.Hash() {
			t.Errorf("changing the %s keeps the key", what)
		}
	}
	if len(base.Hash()) != 64 {
		t.Errorf("hash = %q", base.Hash())
	}
}

func reversed(s []string) []string {
	r := slices.Clone(s)
	slices.Reverse(r)
	return r
}

func TestSConsArgs(t *testing.T) {
	got := SConsArgs(Flags(Presets["safe"]), "/c/profile.gdbuild", 8)
	want := []string{"platform=web", "target=template_release", "threads=no", "production=yes", "lto=full",
		"optimize=size_extra", "build_profile=/c/profile.gdbuild", "-j8"}
	if !slices.Equal(got, want) {
		t.Errorf("SConsArgs = %q, want %q", got, want)
	}
	// Building the arguments leaves the preset alone.
	if len(Presets["safe"].Flags) != 3 {
		t.Errorf("preset flags changed: %q", Presets["safe"].Flags)
	}
}

func TestSourceVersion(t *testing.T) {
	tests := []struct{ in, want string }{
		{"short_name = \"godot\"\nmajor = 4\nminor = 8\npatch = 0\nstatus = \"stable\"\n", "4.8.stable"},
		{"major = 4\nminor = 8\npatch = 1\nstatus = \"rc2\"\nmodule_config = \"\"\n", "4.8.1.rc2"},
		{"major = 4\r\nminor = 9\r\npatch = 0\r\nstatus = \"dev\"\r\n", "4.9.dev"},
	}
	for _, tt := range tests {
		if got, err := SourceVersion([]byte(tt.in)); err != nil || got != tt.want {
			t.Errorf("SourceVersion(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
	if _, err := SourceVersion([]byte("major = 4\nminor = 8\n")); err == nil {
		t.Error("SourceVersion without patch and status succeeded")
	}
}

func TestEmscriptenVersion(t *testing.T) {
	out := "shared:INFO: (Emscripten: Running sanity checks)\n" +
		"emcc (Emscripten gcc/clang-like replacement + linker emulating GNU ld) 6.0.12 (5488e0871d46d19a3209988190fa6a653126256f)\n" +
		"Copyright (C) 2026 the Emscripten authors\n"
	if v, err := EmscriptenVersion([]byte(out)); err != nil || v != "6.0.12" {
		t.Errorf("EmscriptenVersion = %q, %v", v, err)
	}
	if _, err := EmscriptenVersion([]byte("clang version 20\n")); err == nil {
		t.Error("EmscriptenVersion without emcc succeeded")
	}
}

func TestEditorMatches(t *testing.T) {
	tests := []struct {
		editor, source string
		want           bool
	}{
		{"4.8.stable.official.6b1d9928d\n", "4.8.stable", true},
		{"Godot Engine v4.8\n4.8.stable.official.6b1d9928d\n", "4.8.stable", true},
		{"4.8.stable\n", "4.8.stable", true},
		{"4.8.1.stable.official.abc\n", "4.8.stable", false},
		{"4.7.2.stable.fedora.ed1daf0bf\n", "4.8.stable", false},
		{"4.8.stablex\n", "4.8.stable", false},
	}
	for _, tt := range tests {
		if got := EditorMatches(tt.editor, tt.source); got != tt.want {
			t.Errorf("EditorMatches(%q, %q) = %v", tt.editor, tt.source, got)
		}
	}
}

// fakeToolchain is a Godot source tree and an emsdk whose emcc and scons are
// shell scripts: scons records its arguments and writes a template.
func fakeToolchain(t *testing.T) (Toolchain, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	root := t.TempDir()
	src := filepath.Join(root, "godot")
	emsdk := filepath.Join(root, "emsdk")
	bin := filepath.Join(emsdk, "bin")
	args := filepath.Join(root, "scons-args")
	files := map[string]string{
		filepath.Join(src, "version.py"):       "major = 4\nminor = 8\npatch = 0\nstatus = \"stable\"\n",
		filepath.Join(emsdk, "emsdk_env.sh"):   "export PATH=\"" + bin + ":$PATH\"\n",
		filepath.Join(bin, "emcc"):             "#!/bin/sh\necho 'emcc (Emscripten gcc/clang-like replacement + linker emulating GNU ld) 6.0.12 (abc)'\n",
		filepath.Join(bin, "fake-scons"):       "#!/bin/sh\n[ \"$1\" = --version ] && exit 0\necho \"$@\" >>" + args + "\nmkdir -p bin && echo template >" + TemplateFile + "\n",
		filepath.Join(root, "profile.gdbuild"): profile,
	}
	for name, text := range files {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return Toolchain{GodotSrc: src, Emsdk: emsdk, SCons: "fake-scons", Jobs: 3, Log: &bytes.Buffer{}}, args
}

func TestTemplateBuildsOnceThenCaches(t *testing.T) {
	tc, args := fakeToolchain(t)
	cache := t.TempDir()
	ctx := context.Background()

	r, err := Build(ctx, tc, cache, []byte(profile), Presets["safe"])
	if err != nil {
		t.Fatalf("%v\n%s", err, tc.Log)
	}
	if r.Cached || r.Key.Godot != "4.8.stable" || r.Key.Emscripten != "6.0.12" {
		t.Errorf("first build = %+v", r)
	}
	if data, err := os.ReadFile(r.Template); err != nil || string(data) != "template\n" {
		t.Errorf("template = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(cache, "templates", r.Hash, "key.json")); err != nil {
		t.Error(err)
	}
	logged, _ := os.ReadFile(args)
	profilePath := filepath.Join(cache, "templates", r.Hash+".partial", "profile.gdbuild")
	if want := "platform=web target=template_release threads=no production=yes lto=full optimize=size_extra build_profile=" +
		profilePath + " -j3\n"; string(logged) != want {
		t.Errorf("scons ran with\n%s\nwant\n%s", logged, want)
	}

	again, err := Build(ctx, tc, cache, []byte(profile), Presets["safe"])
	if err != nil || !again.Cached || again.Template != r.Template {
		t.Errorf("second call = %+v, %v", again, err)
	}
	if logged, _ := os.ReadFile(args); strings.Count(string(logged), "\n") != 1 {
		t.Errorf("scons ran again: %s", logged)
	}

	// Another preset is another template.
	small, err := Build(ctx, tc, cache, []byte(profile), Presets["smallest"])
	if err != nil || small.Cached || small.Hash == r.Hash {
		t.Errorf("smallest = %+v, %v", small, err)
	}
}

func TestTemplateExplainsMissingTools(t *testing.T) {
	tc, _ := fakeToolchain(t)
	cache := t.TempDir()
	tests := map[string]struct {
		change func(*Toolchain)
		want   string
	}{
		"no source":     {func(tc *Toolchain) { tc.GodotSrc = "" }, "-godot-src"},
		"not a source":  {func(tc *Toolchain) { tc.GodotSrc = t.TempDir() }, "not a Godot source tree"},
		"not an emsdk":  {func(tc *Toolchain) { tc.Emsdk = t.TempDir() }, "not an emsdk folder"},
		"no scons":      {func(tc *Toolchain) { tc.SCons = "gdslim-no-such-scons" }, "install SCons"},
		"scons failing": {func(tc *Toolchain) { tc.SCons = "false" }, "scons failed"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c := tc
			tt.change(&c)
			if name == "scons failing" {
				// false fails --version too; let the check pass.
				c.SCons = filepath.Join(c.Emsdk, "bin", "failing-scons")
				if err := os.WriteFile(c.SCons, []byte("#!/bin/sh\n[ \"$1\" = --version ] && exit 0\nexit 2\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			_, err := Build(context.Background(), c, cache, []byte(profile), Presets["safe"])
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

func FuzzSourceVersion(f *testing.F) {
	f.Add([]byte("short_name = \"godot\"\nname = \"Godot Engine\"\nmajor = 4\nminor = 8\npatch = 0\nstatus = \"stable\"\n"))
	f.Add([]byte("major = 4\nminor = 8\npatch = 1\nstatus = \"rc2\"\n"))
	f.Add([]byte("major=4\nminor=8\npatch=0\nstatus=\"stable\"\nstatus=\"dev\"\n"))
	f.Fuzz(func(t *testing.T, versionPy []byte) {
		v, err := SourceVersion(versionPy)
		if err != nil {
			return
		}
		// A version the editor's --version output can be matched against:
		// one line, at least major.minor.status.
		if strings.ContainsAny(v, " \t\r\n\"") || strings.Count(v, ".") < 2 || !EditorMatches(v+".official.abc", v) {
			t.Fatalf("SourceVersion = %q", v)
		}
	})
}

func FuzzEmscriptenVersion(f *testing.F) {
	f.Add([]byte("emcc (Emscripten gcc/clang-like replacement + linker emulating GNU ld) 6.0.12 (abc)\nclang version 22\n"))
	f.Fuzz(func(t *testing.T, out []byte) {
		v, err := EmscriptenVersion(out)
		if err == nil && strings.Count(v, ".") != 2 {
			t.Fatalf("EmscriptenVersion = %q", v)
		}
	})
}
