package template

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
	"github.com/kevintcoughlin/gdslim/internal/proc"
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
	base := NewKey("4.8.stable", "6.0.12", p, Flags(Presets["safe"], Variant{}))
	if base.Hash() != NewKey("4.8.stable", "6.0.12", p, reversed(Flags(Presets["safe"], Variant{}))).Hash() {
		t.Error("flag order changes the key")
	}
	changed := map[string]Key{
		"godot":      NewKey("4.8.1.stable", "6.0.12", p, Flags(Presets["safe"], Variant{})),
		"emscripten": NewKey("4.8.stable", "6.0.13", p, Flags(Presets["safe"], Variant{})),
		"profile":    NewKey("4.8.stable", "6.0.12", append(slices.Clone(p), ' '), Flags(Presets["safe"], Variant{})),
		"flags":      NewKey("4.8.stable", "6.0.12", p, Flags(Presets["smallest"], Variant{})[:3]),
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

func TestBaselineKey(t *testing.T) {
	flags := Flags(Presets["safe"], Variant{})
	baseline := NewKey("4.8.stable", "6.0.12", nil, flags)
	if !baseline.Baseline() || baseline.Profile != "" {
		t.Errorf("baseline key = %+v", baseline)
	}
	// An empty profile is a profile: it is not the baseline.
	empty := NewKey("4.8.stable", "6.0.12", []byte{}, flags)
	if empty.Baseline() || empty.Hash() == baseline.Hash() {
		t.Errorf("empty profile key = %+v, same hash as the baseline's: %v", empty, empty.Hash() == baseline.Hash())
	}
	// Every preset with the same flags shares one baseline.
	if NewKey("4.8.stable", "6.0.12", nil, Flags(Presets["smallest"], Variant{})).Hash() != baseline.Hash() {
		t.Error("safe and smallest have different baselines")
	}
	// A profile's key encodes as it did before baselines, so the cache
	// entries built then stay valid; the baseline's leaves the profile out.
	data, _ := json.Marshal(NewKey("4.8.stable", "6.0.12", []byte("x"), []string{"b", "a"}))
	if want := `{"godot":"4.8.stable","emscripten":"6.0.12","profile_sha256":"2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881","flags":["a","b"]}`; string(data) != want {
		t.Errorf("key encodes as\n%s\nwant\n%s", data, want)
	}
	data, _ = json.Marshal(baseline)
	if strings.Contains(string(data), "profile") {
		t.Errorf("baseline key encodes as %s", data)
	}
}

func reversed(s []string) []string {
	r := slices.Clone(s)
	slices.Reverse(r)
	return r
}

func TestSConsArgs(t *testing.T) {
	got := SConsArgs(Flags(Presets["safe"], Variant{}), "/c/profile.gdbuild", 8)
	want := []string{"platform=web", "target=template_release", "threads=no", "production=yes", "lto=full",
		"optimize=size_extra", "build_profile=/c/profile.gdbuild", "-j8"}
	if !slices.Equal(got, want) {
		t.Errorf("SConsArgs = %q, want %q", got, want)
	}
	// The baseline has no profile.
	got = SConsArgs(Flags(Presets["safe"], Variant{}), "", 8)
	if slices.ContainsFunc(got, func(a string) bool { return strings.HasPrefix(a, "build_profile") }) || got[len(got)-1] != "-j8" {
		t.Errorf("baseline SConsArgs = %q", got)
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

// fakeScons records its arguments in $FAKE_LOG and writes a template,
// named as SCons names the variant its arguments ask for.
const fakeScons = `#!/bin/sh
[ "$1" = --version ] && exit 0
echo "$@" >>"$FAKE_LOG"
t=template_release s=.nothreads
for a; do case "$a" in target=*) t=${a#target=} ;; threads=yes) s= ;; esac; done
mkdir -p bin && echo "template $t$s" >bin/godot.web.$t.wasm32$s.zip
`

// fakeToolchain is a Godot source tree and an emsdk whose emcc and scons are
// shell scripts: scons records its arguments in the returned file and
// writes a template.
func fakeToolchain(t *testing.T) (Toolchain, string) {
	t.Helper()
	return fakeToolchainWith(t, fakeScons)
}

// fakeToolchainWith is fakeToolchain with the given scons script. The
// script finds the log in $FAKE_LOG and a scratch folder in $FAKE_DIR.
func fakeToolchainWith(t *testing.T, scons string) (Toolchain, string) {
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
		filepath.Join(bin, "fake-scons"):       scons,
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
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "FAKE_LOG=" + args, "FAKE_DIR=" + root}
	return Toolchain{GodotSrc: src, Emsdk: emsdk, SCons: "fake-scons", Jobs: 3, Env: env, Log: &bytes.Buffer{}}, args
}

// sconsRuns returns how many times the fake scons built.
func sconsRuns(t *testing.T, args string) int {
	t.Helper()
	logged, err := os.ReadFile(args)
	if errors.Is(err, fs.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(logged), "\n")
}

func TestTemplateBuildsOnceThenCaches(t *testing.T) {
	tc, args := fakeToolchain(t)
	cache := t.TempDir()
	ctx := context.Background()

	r, err := Build(ctx, tc, cache, []byte(profile), Presets["safe"], Variant{})
	if err != nil {
		t.Fatalf("%v\n%s", err, tc.Log)
	}
	if r.Cached || r.Key.Godot != "4.8.stable" || r.Key.Emscripten != "6.0.12" || len(r.SHA256) != 64 {
		t.Errorf("first build = %+v", r)
	}
	if data, err := os.ReadFile(r.Template); err != nil || string(data) != "template template_release.nothreads\n" {
		t.Errorf("template = %q, %v", data, err)
	}
	m, err := ReadEntry(filepath.Join(cache, "templates", r.Hash), r.Key)
	if err != nil || m.SHA256 != r.SHA256 || m.Size != int64(len("template template_release.nothreads\n")) {
		t.Errorf("manifest = %+v, %v", m, err)
	}
	logged, _ := os.ReadFile(args)
	want := regexp.MustCompile("^platform=web target=template_release threads=no production=yes lto=full optimize=size_extra build_profile=" +
		regexp.QuoteMeta(filepath.Join(cache, "templates", r.Hash)) + `\.tmp-\d+/profile\.gdbuild -j3\n$`)
	if !want.Match(logged) {
		t.Errorf("scons ran with\n%s\nwant\n%s", logged, want)
	}
	// Only the entry is left: no work folders.
	if entries, _ := os.ReadDir(filepath.Join(cache, "templates")); len(entries) != 1 {
		t.Errorf("cache holds %d entries", len(entries))
	}

	again, err := Build(ctx, tc, cache, []byte(profile), Presets["safe"], Variant{})
	if err != nil || !again.Cached || again.Template != r.Template || again.SHA256 != r.SHA256 {
		t.Errorf("second call = %+v, %v", again, err)
	}
	if n := sconsRuns(t, args); n != 1 {
		t.Errorf("scons ran %d times", n)
	}

	// Another preset is another template.
	small, err := Build(ctx, tc, cache, []byte(profile), Presets["smallest"], Variant{})
	if err != nil || small.Cached || small.Hash == r.Hash {
		t.Errorf("smallest = %+v, %v", small, err)
	}
}

func TestVariant(t *testing.T) {
	for _, tt := range []struct {
		v                     Variant
		args, built, template string
		name                  string
	}{
		{Variant{}, "platform=web target=template_release threads=no", "bin/godot.web.template_release.wasm32.nothreads.zip", "web_nothreads_release.zip", "no threads, release"},
		{Variant{Threads: true}, "platform=web target=template_release threads=yes", "bin/godot.web.template_release.wasm32.zip", "web_release.zip", "threads, release"},
		{Variant{Debug: true}, "platform=web target=template_debug threads=no", "bin/godot.web.template_debug.wasm32.nothreads.zip", "web_nothreads_debug.zip", "no threads, debug"},
		{Variant{Threads: true, Debug: true}, "platform=web target=template_debug threads=yes", "bin/godot.web.template_debug.wasm32.zip", "web_debug.zip", "threads, debug"},
	} {
		if got := strings.Join(tt.v.SConsArgs(), " "); got != tt.args {
			t.Errorf("%+v: SConsArgs = %s, want %s", tt.v, got, tt.args)
		}
		if tt.v.BuiltFile() != tt.built || tt.v.TemplateName() != tt.template || tt.v.String() != tt.name {
			t.Errorf("%+v: %s, %s, %s", tt.v, tt.v.BuiltFile(), tt.v.TemplateName(), tt.v)
		}
	}
}

// Each variant has its own key, for a profile and for the baseline, and
// the no-threads release template's key encodes as it did before
// variants, so the entries built then stay valid.
func TestVariantKey(t *testing.T) {
	variants := []Variant{{}, {Threads: true}, {Debug: true}, {Threads: true, Debug: true}}
	seen := map[string]Variant{}
	for _, v := range variants {
		for _, p := range [][]byte{[]byte(profile), nil} {
			k := NewKey("4.8.stable", "6.0.12", p, Flags(Presets["safe"], v))
			k.Variant = v
			if other, ok := seen[k.Hash()]; ok {
				t.Errorf("%v and %v share a key", v, other)
			}
			seen[k.Hash()] = v
		}
	}
	k := NewKey("4.8.stable", "6.0.12", []byte("x"), Flags(Presets["safe"], Variant{}))
	data, _ := json.Marshal(k)
	if strings.Contains(string(data), "variant") {
		t.Errorf("the default variant's key encodes as %s", data)
	}
	k.Variant = Variant{Threads: true}
	if data, _ = json.Marshal(k); !strings.Contains(string(data), `"variant":{"threads":true,"debug":false}`) {
		t.Errorf("a threads key encodes as %s", data)
	}
}

// Each variant is built once into an entry of its own, named as Godot's
// export templates name it, and so is each variant's baseline.
func TestVariantsBuildApart(t *testing.T) {
	tc, args := fakeToolchain(t)
	cache := t.TempDir()
	ctx := context.Background()
	variants := []Variant{{}, {Threads: true}, {Debug: true}, {Threads: true, Debug: true}}
	hashes := map[string]bool{}
	for _, v := range variants {
		for _, baseline := range []bool{false, true} {
			var r Result
			var err error
			if baseline {
				r, err = BuildBaseline(ctx, tc, cache, Presets["safe"], v)
			} else {
				r, err = Build(ctx, tc, cache, []byte(profile), Presets["safe"], v)
			}
			if err != nil {
				t.Fatalf("%v: %v\n%s", v, err, tc.Log)
			}
			if r.Cached || hashes[r.Hash] || filepath.Base(r.Template) != v.TemplateName() || r.Key.Variant != v || r.Key.Baseline() != baseline {
				t.Errorf("%v (baseline %v) = %+v", v, baseline, r)
			}
			hashes[r.Hash] = true
			s := ".nothreads"
			if v.Threads {
				s = ""
			}
			if data, err := os.ReadFile(r.Template); err != nil || string(data) != "template "+v.Target()+s+"\n" {
				t.Errorf("%v: template = %q, %v", v, data, err)
			}
			if !slices.Contains(r.Key.Flags, "target="+v.Target()) {
				t.Errorf("%v: flags %v", v, r.Key.Flags)
			}
			// The entry holds for its own key only.
			other := r.Key
			other.Variant = Variant{Threads: !v.Threads, Debug: v.Debug}
			if _, err := ReadEntry(filepath.Join(cache, "templates", r.Hash), other); err == nil {
				t.Errorf("%v: the entry reads as another variant's", v)
			}
		}
	}
	for _, v := range variants {
		r, err := Build(ctx, tc, cache, []byte(profile), Presets["safe"], v)
		if err != nil || !r.Cached {
			t.Errorf("%v again: %+v, %v", v, r, err)
		}
	}
	if n := sconsRuns(t, args); n != 2*len(variants) {
		t.Errorf("scons ran %d times", n)
	}
}

func TestBaselineBuildsWithNoProfileOnceThenCaches(t *testing.T) {
	tc, args := fakeToolchain(t)
	cache := t.TempDir()
	ctx := context.Background()
	slim, err := Build(ctx, tc, cache, []byte(profile), Presets["safe"], Variant{})
	if err != nil {
		t.Fatalf("%v\n%s", err, tc.Log)
	}
	b, err := BuildBaseline(ctx, tc, cache, Presets["safe"], Variant{})
	if err != nil {
		t.Fatalf("%v\n%s", err, tc.Log)
	}
	if b.Cached || !b.Key.Baseline() || b.Hash == slim.Hash || !slices.Equal(b.Key.Flags, slim.Key.Flags) || b.Key.Emscripten != slim.Key.Emscripten {
		t.Errorf("baseline = %+v, slim = %+v", b, slim)
	}
	if _, err := ReadEntry(filepath.Join(cache, "templates", b.Hash), b.Key); err != nil {
		t.Errorf("baseline entry: %v", err)
	}
	logged, _ := os.ReadFile(args)
	lines := strings.Split(strings.TrimSpace(string(logged)), "\n")
	if want := "platform=web target=template_release threads=no production=yes lto=full optimize=size_extra -j3"; len(lines) != 2 || lines[1] != want {
		t.Errorf("scons ran with\n%s\nwant last\n%s", logged, want)
	}
	// smallest has the same flags, so the same baseline: from the cache.
	again, err := BuildBaseline(ctx, tc, cache, Presets["smallest"], Variant{})
	if err != nil || !again.Cached || again.Hash != b.Hash || again.SHA256 != b.SHA256 {
		t.Errorf("smallest's baseline = %+v, %v", again, err)
	}
	if n := sconsRuns(t, args); n != 2 {
		t.Errorf("scons ran %d times", n)
	}
}

// exclusiveScons fails if another scons is running in the same tree, then
// sleeps so builds overlap if nothing stops them, and writes the profile it
// was given as the template, as a real build's output depends on it.
var exclusiveScons = `#!/bin/sh
[ "$1" = --version ] && exit 0
mkdir running || { echo overlap >>"$FAKE_DIR/overlaps"; exit 3; }
echo "$@" >>"$FAKE_LOG"
for a; do case "$a" in build_profile=*) p=${a#build_profile=} ;; esac; done
sleep 0.3
mkdir -p bin && cat "$p" >` + Variant{}.BuiltFile() + `
rmdir running
`

// buildAll runs Build for each preset at once, each with its own log.
func buildAll(t *testing.T, tcs []Toolchain, cache string, presets []Preset) ([]Result, []error) {
	t.Helper()
	results := make([]Result, len(presets))
	errs := make([]error, len(presets))
	var wg sync.WaitGroup
	for i, p := range presets {
		tc := tcs[i%len(tcs)]
		tc.Log, tc.Progress = &bytes.Buffer{}, &bytes.Buffer{}
		wg.Go(func() { results[i], errs[i] = Build(context.Background(), tc, cache, []byte(profile), p, Variant{}) })
	}
	wg.Wait()
	return results, errs
}

func TestConcurrentBuildsOfOneKeyBuildOnce(t *testing.T) {
	tc, args := fakeToolchainWith(t, exclusiveScons)
	cache := t.TempDir()
	safe := Presets["safe"]
	results, errs := buildAll(t, []Toolchain{tc}, cache, []Preset{safe, safe, safe, safe})
	built := 0
	for i, r := range results {
		if errs[i] != nil {
			t.Fatalf("build %d: %v", i, errs[i])
		}
		if !r.Cached {
			built++
		}
		if r.SHA256 != results[0].SHA256 || r.Template != results[0].Template {
			t.Errorf("build %d = %+v, build 0 = %+v", i, r, results[0])
		}
	}
	if n := sconsRuns(t, args); n != 1 || built != 1 {
		t.Errorf("scons ran %d times, %d results built", n, built)
	}
	if _, err := ReadEntry(filepath.Dir(results[0].Template), results[0].Key); err != nil {
		t.Error(err)
	}
	noOverlaps(t, tc)
}

func TestConcurrentBuildsOfOtherKeysTakeTurns(t *testing.T) {
	tc, args := fakeToolchainWith(t, exclusiveScons)
	cache := t.TempDir()
	results, errs := buildAll(t, []Toolchain{tc}, cache, []Preset{Presets["safe"], Presets["smallest"]})
	for i, r := range results {
		if errs[i] != nil {
			t.Fatalf("build %d: %v", i, errs[i])
		}
		// Each cached template is the one built from its own profile.
		want, err := EffectiveProfile([]byte(profile), []Preset{Presets["safe"], Presets["smallest"]}[i])
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(r.Template); !bytes.Equal(got, want) {
			t.Errorf("build %d cached the template of another profile:\n%s\nwant\n%s", i, got, want)
		}
	}
	if results[0].SHA256 == results[1].SHA256 {
		t.Error("both presets have the same template")
	}
	if n := sconsRuns(t, args); n != 2 {
		t.Errorf("scons ran %d times", n)
	}
	noOverlaps(t, tc)
}

func TestConcurrentBuildsInTwoTreesShareOneEntry(t *testing.T) {
	a, _ := fakeToolchainWith(t, exclusiveScons)
	b, _ := fakeToolchainWith(t, exclusiveScons)
	cache := t.TempDir()
	safe := Presets["safe"]
	results, errs := buildAll(t, []Toolchain{a, b}, cache, []Preset{safe, safe})
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("build %d: %v", i, errs[i])
		}
	}
	if results[0].Hash != results[1].Hash {
		t.Fatalf("two clean trees at one version have other keys: %v, %v", results[0].Key, results[1].Key)
	}
	m, err := ReadEntry(filepath.Dir(results[0].Template), results[0].Key)
	if err != nil || results[0].SHA256 != m.SHA256 || results[1].SHA256 != m.SHA256 {
		t.Errorf("results %s, %s; entry %+v, %v", results[0].SHA256, results[1].SHA256, m, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(cache, "templates")); len(entries) != 1 {
		t.Errorf("cache holds %d entries", len(entries))
	}
}

func noOverlaps(t *testing.T, tc Toolchain) {
	t.Helper()
	if data, err := os.ReadFile(filepath.Join(filepath.Dir(tc.GodotSrc), "overlaps")); err == nil {
		t.Errorf("scons ran twice at once in one tree: %s", data)
	}
}

func TestWaitingForTheTreeHonoursTheTimeout(t *testing.T) {
	old := lockPoll
	lockPoll = 50 * time.Millisecond
	t.Cleanup(func() { lockPoll = old })
	tc, args := fakeToolchain(t)
	progress := &bytes.Buffer{}
	tc.Progress = progress
	unlock, err := lockTree(context.Background(), tc.GodotSrc, io.Discard, "a test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err = Build(ctx, tc, t.TempDir(), []byte(profile), Presets["safe"], Variant{})
	if err == nil || !strings.Contains(err.Error(), "gave up waiting for another build") || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
	if want := fmt.Sprintf("waiting for another build in %s to finish (pid %d since ", tc.GodotSrc, os.Getpid()); !strings.Contains(progress.String(), want) ||
		!strings.Contains(progress.String(), "a test)") {
		t.Errorf("progress = %q, want it to contain %q", progress, want)
	}
	if n := sconsRuns(t, args); n != 0 {
		t.Errorf("scons ran %d times while the tree was locked", n)
	}

	// Once the tree is free, a waiting build goes ahead.
	time.AfterFunc(300*time.Millisecond, unlock)
	if _, err := Build(context.Background(), tc, t.TempDir(), []byte(profile), Presets["safe"], Variant{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(progress.String(), "is free") {
		t.Errorf("progress = %q", progress)
	}
}

func TestStoppedBuildStopsItsCompilers(t *testing.T) {
	old := proc.Grace
	proc.Grace = 200 * time.Millisecond
	t.Cleanup(func() { proc.Grace = old })
	// scons starts a "compiler" that would write into the tree after the
	// build is stopped, then waits.
	tc, _ := fakeToolchainWith(t, `#!/bin/sh
[ "$1" = --version ] && exit 0
(sleep 1; echo late >late.o) &
touch started
wait
`)
	cache := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	_, err := Build(ctx, tc, cache, []byte(profile), Presets["safe"], Variant{})
	if err == nil || !strings.Contains(err.Error(), "every compiler it started") || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(tc.GodotSrc, "started")); err != nil {
		t.Fatal("scons never started")
	}
	time.Sleep(1200 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(tc.GodotSrc, "late.o")); err == nil {
		t.Error("a compiler outlived the stopped build and wrote into the source tree")
	}
	// Nothing was cached, no work folder is left, and the tree is free.
	if entries, _ := os.ReadDir(filepath.Join(cache, "templates")); len(entries) != 0 {
		t.Errorf("cache holds %d entries after a stopped build", len(entries))
	}
	tc.SCons = filepath.Join(tc.Emsdk, "bin", "good-scons")
	if err := os.WriteFile(tc.SCons, []byte(fakeScons), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(context.Background(), tc, cache, []byte(profile), Presets["safe"], Variant{}); err != nil {
		t.Errorf("build after the stopped one: %v", err)
	}
}

func TestUnusableEntryIsRebuilt(t *testing.T) {
	tests := map[string]func(t *testing.T, dir string){
		"no manifest": func(t *testing.T, dir string) { must(t, os.Remove(filepath.Join(dir, ManifestName))) },
		"garbled manifest": func(t *testing.T, dir string) {
			must(t, os.WriteFile(filepath.Join(dir, ManifestName), []byte("{\"key\":"), 0o644))
		},
		"manifest for another key": func(t *testing.T, dir string) {
			editManifest(t, dir, func(m *Manifest) { m.Key.Flags = append(m.Key.Flags, "lto=none") })
		},
		"wrong hash in the manifest": func(t *testing.T, dir string) {
			editManifest(t, dir, func(m *Manifest) { m.SHA256 = strings.Repeat("0", 64) })
		},
		"truncated template": func(t *testing.T, dir string) { must(t, os.Truncate(filepath.Join(dir, Variant{}.TemplateName()), 3)) },
		"no template":        func(t *testing.T, dir string) { must(t, os.Remove(filepath.Join(dir, Variant{}.TemplateName()))) },
		"changed template": func(t *testing.T, dir string) {
			must(t, os.WriteFile(filepath.Join(dir, Variant{}.TemplateName()), []byte("tampered\n"), 0o644))
		},
	}
	for name, spoil := range tests {
		t.Run(name, func(t *testing.T) {
			tc, args := fakeToolchain(t)
			progress := &bytes.Buffer{}
			tc.Progress = progress
			cache := t.TempDir()
			first, err := Build(context.Background(), tc, cache, []byte(profile), Presets["safe"], Variant{})
			if err != nil {
				t.Fatal(err)
			}
			spoil(t, filepath.Dir(first.Template))
			if _, err := ReadEntry(filepath.Dir(first.Template), first.Key); err == nil {
				t.Fatal("ReadEntry accepts the spoilt entry")
			}
			again, err := Build(context.Background(), tc, cache, []byte(profile), Presets["safe"], Variant{})
			if err != nil || again.Cached || again.SHA256 != first.SHA256 {
				t.Errorf("after spoiling: %+v, %v", again, err)
			}
			if n := sconsRuns(t, args); n != 2 {
				t.Errorf("scons ran %d times", n)
			}
			if !strings.Contains(progress.String(), "rebuilding the cache entry") {
				t.Errorf("progress = %q", progress)
			}
			if _, err := ReadEntry(filepath.Dir(again.Template), again.Key); err != nil {
				t.Errorf("rebuilt entry: %v", err)
			}
			if entries, _ := os.ReadDir(filepath.Join(cache, "templates")); len(entries) != 1 {
				t.Errorf("cache holds %d entries", len(entries))
			}
		})
	}
}

func editManifest(t *testing.T, dir string, edit func(*Manifest)) {
	t.Helper()
	path := filepath.Join(dir, ManifestName)
	data, err := os.ReadFile(path)
	must(t, err)
	var m Manifest
	must(t, json.Unmarshal(data, &m))
	edit(&m)
	must(t, writeManifest(dir, m))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestKeyCoversTheEnvironmentAndTree(t *testing.T) {
	base, _ := fakeToolchain(t)
	ctx := context.Background()
	hash := func(tc Toolchain) string {
		t.Helper()
		in, err := tc.Inputs(ctx)
		if err != nil {
			t.Fatal(err)
		}
		k := NewKey("4.8.stable", "6.0.12", []byte(profile), Flags(Presets["safe"], Variant{}))
		k.Inputs = in
		return k.Hash()
	}
	withEnv := func(kv ...string) Toolchain {
		tc := base
		tc.Env = append(slices.Clone(base.Env), kv...)
		return tc
	}
	want := hash(base)
	if got := hash(withEnv("UNRELATED=1", "TERM=xterm")); got != want {
		t.Error("an unrelated variable changes the key")
	}
	for _, kv := range []string{"SCONSFLAGS=lto=thin", "EMCC_CFLAGS=-O0", "EM_LLVM_ROOT=/opt/llvm", "BUILD_NAME=mine",
		"GODOT_VERSION_STATUS=rc1", "CPATH=/usr/include"} {
		if hash(withEnv(kv)) == want {
			t.Errorf("%s keeps the key", kv)
		}
	}

	// custom.py, and the option file and module folders SCONSFLAGS names.
	custom := filepath.Join(base.GodotSrc, "custom.py")
	must(t, os.WriteFile(custom, []byte("lto = \"thin\"\n"), 0o644))
	withCustom := hash(base)
	if withCustom == want {
		t.Error("custom.py keeps the key")
	}
	must(t, os.WriteFile(custom, []byte("lto = \"none\"\n"), 0o644))
	if hash(base) == withCustom {
		t.Error("editing custom.py keeps the key")
	}
	must(t, os.Remove(custom))

	opts := filepath.Join(t.TempDir(), "opts")
	must(t, os.WriteFile(opts+".py", []byte("optimize = \"speed\"\n"), 0o644))
	modules := t.TempDir()
	must(t, os.WriteFile(filepath.Join(modules, "SCsub"), []byte("a"), 0o644))
	named := withEnv("SCONSFLAGS=profile=" + opts + " custom_modules=" + modules)
	before := hash(named)
	must(t, os.WriteFile(opts+".py", []byte("optimize = \"size\"\n"), 0o644))
	afterProfile := hash(named)
	must(t, os.WriteFile(filepath.Join(modules, "SCsub"), []byte("b"), 0o644))
	if afterProfile == before || hash(named) == afterProfile {
		t.Error("editing the profile or a custom module that SCONSFLAGS names keeps the key")
	}

	// A git checkout: its commit and local changes, but not gdslim's lock.
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	gitIn := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", base.GodotSrc, "-c", "user.name=t", "-c", "user.email=t@t",
			"-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	must(t, os.WriteFile(filepath.Join(base.GodotSrc, ".gitignore"), []byte("bin/\n/custom.py\n"), 0o644))
	gitIn("init", "-q")
	gitIn("add", ".")
	gitIn("commit", "-q", "-m", "4.8")
	clean := hash(base)
	if clean == want {
		t.Error("the commit is not in the key")
	}
	unlock, err := lockTree(ctx, base.GodotSrc, io.Discard, "a test")
	must(t, err)
	must(t, os.MkdirAll(filepath.Join(base.GodotSrc, "bin"), 0o755))
	must(t, os.WriteFile(filepath.Join(base.GodotSrc, "bin", "old.zip"), []byte("x"), 0o644))
	if hash(base) != clean {
		t.Error("the lock or ignored build output changes the key")
	}
	unlock()
	must(t, os.WriteFile(filepath.Join(base.GodotSrc, "version.py"), []byte("major = 4\nminor = 8\npatch = 0\nstatus = \"stable\"\n# patched\n"), 0o644))
	patched := hash(base)
	must(t, os.WriteFile(filepath.Join(base.GodotSrc, "new.cpp"), []byte("int x;"), 0o644))
	added := hash(base)
	if patched == clean || added == patched {
		t.Error("a local patch or a new source file keeps the key")
	}
}

func TestInputsUntrackedSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require extra privileges on Windows")
	}
	tc, _ := fakeToolchain(t)
	ctx := context.Background()
	gitIn := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", tc.GodotSrc,
			"-c", "user.name=t", "-c", "user.email=t@t",
			"-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	must(t, os.WriteFile(filepath.Join(tc.GodotSrc, "target1.cpp"), []byte("int x;"), 0o644))
	must(t, os.WriteFile(filepath.Join(tc.GodotSrc, "target2.cpp"), []byte("int x;"), 0o644))
	must(t, os.MkdirAll(filepath.Join(tc.GodotSrc, "subdir"), 0o755))
	gitIn("init", "-q")
	gitIn("add", ".")
	gitIn("commit", "-q", "-m", "4.8")

	// Untracked symlink to a regular file: retargeting to another path with
	// identical contents must change the source input hash.
	link := filepath.Join(tc.GodotSrc, "link")
	must(t, os.Symlink("target1.cpp", link))
	in1, err := tc.Inputs(ctx)
	if err != nil {
		t.Fatalf("untracked file symlink: %v", err)
	}
	must(t, os.Remove(link))
	must(t, os.Symlink("target2.cpp", link))
	in2, err := tc.Inputs(ctx)
	if err != nil {
		t.Fatalf("retargeted file symlink: %v", err)
	}
	if in1["source"] == in2["source"] {
		t.Errorf("retargeting untracked symlink kept source hash %s", in1["source"])
	}

	// Untracked broken symlink must not fail Inputs().
	must(t, os.Remove(link))
	must(t, os.Symlink("does-not-exist", link))
	inBroken, err := tc.Inputs(ctx)
	if err != nil {
		t.Fatalf("untracked broken symlink: %v", err)
	}
	if inBroken["source"] == in2["source"] {
		t.Errorf("changing symlink target kept source hash %s", inBroken["source"])
	}

	// Untracked symlink to a directory must not fail Inputs().
	must(t, os.Remove(link))
	must(t, os.Symlink("subdir", link))
	inDir, err := tc.Inputs(ctx)
	if err != nil {
		t.Fatalf("untracked dir symlink: %v", err)
	}
	if inDir["source"] == inBroken["source"] {
		t.Errorf("changing symlink to dir kept source hash %s", inDir["source"])
	}
}

func TestInputsCustomModulesSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require extra privileges on Windows")
	}
	tc, _ := fakeToolchain(t)
	ctx := context.Background()
	modules := t.TempDir()
	must(t, os.WriteFile(filepath.Join(modules, "target1.cpp"), []byte("int x;"), 0o644))
	must(t, os.WriteFile(filepath.Join(modules, "target2.cpp"), []byte("int x;"), 0o644))
	must(t, os.MkdirAll(filepath.Join(modules, "subdir"), 0o755))
	tc.Env = append(tc.Env, "SCONSFLAGS=custom_modules="+modules)
	key := "custom_modules:" + modules

	baseline, err := tc.Inputs(ctx)
	if err != nil {
		t.Fatalf("baseline custom_modules: %v", err)
	}

	link := filepath.Join(modules, "link")
	must(t, os.Symlink("target1.cpp", link))
	in1, err := tc.Inputs(ctx)
	if err != nil {
		t.Fatalf("custom_modules file symlink: %v", err)
	}
	if in1[key] == baseline[key] {
		t.Errorf("adding symlink in custom_modules kept hash %s", in1[key])
	}

	must(t, os.Remove(link))
	must(t, os.Symlink("target2.cpp", link))
	in2, err := tc.Inputs(ctx)
	if err != nil {
		t.Fatalf("retargeted custom_modules symlink: %v", err)
	}
	if in2[key] == in1[key] {
		t.Errorf("retargeting symlink in custom_modules kept hash %s", in2[key])
	}

	must(t, os.Remove(link))
	must(t, os.Symlink("does-not-exist", link))
	inBroken, err := tc.Inputs(ctx)
	if err != nil {
		t.Fatalf("broken custom_modules symlink: %v", err)
	}
	if inBroken[key] == in2[key] {
		t.Errorf("changing symlink to broken target in custom_modules kept hash %s", inBroken[key])
	}

	must(t, os.Remove(link))
	must(t, os.Symlink("subdir", link))
	inDir, err := tc.Inputs(ctx)
	if err != nil {
		t.Fatalf("directory custom_modules symlink: %v", err)
	}
	if inDir[key] == inBroken[key] {
		t.Errorf("changing symlink to dir in custom_modules kept hash %s", inDir[key])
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
			_, err := Build(context.Background(), c, cache, []byte(profile), Presets["safe"], Variant{})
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

func TestLookupFindsWhatBuildStoredWithoutTheToolchain(t *testing.T) {
	tc, args := fakeToolchain(t)
	cache := t.TempDir()
	ctx := context.Background()
	id, err := tc.Identify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if id.Godot != "4.8.stable" || id.Emscripten != "6.0.12" {
		t.Errorf("Identify = %+v", id)
	}
	if _, err := Lookup(cache, id, []byte(profile), Presets["safe"], Variant{}); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Lookup before any build = %v, want fs.ErrNotExist", err)
	}
	built, err := Build(ctx, tc, cache, []byte(profile), Presets["safe"], Variant{})
	if err != nil {
		t.Fatal(err)
	}
	base, err := BuildBaseline(ctx, tc, cache, Presets["safe"], Variant{})
	if err != nil {
		t.Fatal(err)
	}
	// The identity round-trips through JSON, as gdslim template -identify
	// hands it to gdslim build -from-cache.
	data, _ := json.Marshal(id)
	var read Identity
	must(t, json.Unmarshal(data, &read))
	for _, c := range []struct {
		name    string
		profile []byte
		want    Result
	}{{"profile", []byte(profile), built}, {"baseline", nil, base}} {
		got, err := Lookup(cache, read, c.profile, Presets["safe"], Variant{})
		if err != nil || !got.Cached || got.Hash != c.want.Hash || got.Template != c.want.Template || got.SHA256 != c.want.SHA256 {
			t.Errorf("Lookup %s = %+v, %v; want %+v", c.name, got, err, c.want)
		}
	}
	if _, err := Lookup(cache, read, []byte(profile), Presets["smallest"], Variant{}); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Lookup of another preset = %v, want fs.ErrNotExist", err)
	}
	other := read
	other.Inputs = map[string]string{"env:SCONSFLAGS": "dev_build=yes"}
	if _, err := Lookup(cache, other, []byte(profile), Presets["safe"], Variant{}); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Lookup with other inputs = %v, want fs.ErrNotExist", err)
	}
	if n := sconsRuns(t, args); n != 2 {
		t.Errorf("scons ran %d times, want 2 (Lookup never builds)", n)
	}
}

func TestKeyedEnv(t *testing.T) {
	got := KeyedEnv([]string{"PATH=/bin", "SCONSFLAGS=x=1", "EMCC_CFLAGS=-O1", "EM_LLVM_ROOT=/l", "HOME=/h", "CPATH=/i", "GITHUB_TOKEN=secret"})
	want := []string{"SCONSFLAGS=x=1", "EMCC_CFLAGS=-O1", "EM_LLVM_ROOT=/l", "CPATH=/i"}
	if !slices.Equal(got, want) {
		t.Errorf("KeyedEnv = %q, want %q", got, want)
	}
}

// serve checks a job's profile (analyze.CheckProfile) and builds the
// template from what EffectiveProfile makes of it: whatever passes the
// check must mean, to EffectiveProfile, a profile that passes it too, so
// the template never gets a class or option the check didn't see.
func FuzzCheckedProfileStaysChecked(f *testing.F) {
	good, err := analyze.NewBuildProfile([]string{"Node3D"}, map[string]bool{"disable_3d": true}).Marshal()
	if err != nil {
		f.Fatal(err)
	}
	f.Add(good)
	f.Add([]byte(`{"type":"build_profile","disabled_classes":[],"disabled_build_options":{"module_gdscript_enabled":false}}`))
	f.Add([]byte(`{"type":"build_profile","disabled_build_options":{"custom_modules":true},"DISABLED_BUILD_OPTIONS":null}`))
	f.Add([]byte(`{"TYPE":"build_profile","type":"x","Disabled_Classes":["Node3D"]}`))
	f.Add([]byte(`{"type":"build_profile","disabled_build_options":{"disable_3d":true},"disabled_build_options":{"custom_modules":true}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if analyze.CheckProfile("4.8", data) != nil {
			return
		}
		effective, err := EffectiveProfile(data, Preset{})
		if err != nil {
			t.Fatalf("checked, but EffectiveProfile refuses it: %v", err)
		}
		if err := analyze.CheckProfile("4.8", effective); err != nil {
			t.Fatalf("checked, but what the template gets is not: %v\n%s", err, effective)
		}
	})
}

func TestRemoveOutputsMetacharacters(t *testing.T) {
	root := t.TempDir()
	// Square brackets are invalid glob syntax in filepath.Glob.
	bracketBin := filepath.Join(root, "godot[4.8]", "bin")
	if err := os.MkdirAll(bracketBin, 0o755); err != nil {
		t.Fatal(err)
	}
	stem := "godot.web.template_release.wasm32.nothreads"
	built := filepath.Join(bracketBin, stem+".zip")
	for _, name := range []string{stem + ".zip", stem + ".wasm", stem + ".js", "other.wasm"} {
		if err := os.WriteFile(filepath.Join(bracketBin, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := removeOutputs(built, Variant{}); err != nil {
		t.Fatalf("removeOutputs web in %s: %v", bracketBin, err)
	}
	for _, removed := range []string{stem + ".zip", stem + ".wasm", stem + ".js"} {
		if _, err := os.Stat(filepath.Join(bracketBin, removed)); !os.IsNotExist(err) {
			t.Errorf("%s should be removed, stat err = %v", removed, err)
		}
	}
	if _, err := os.Stat(filepath.Join(bracketBin, "other.wasm")); err != nil {
		t.Errorf("other.wasm should remain: %v", err)
	}

	androidLib := filepath.Join(bracketBin, "libgodot_android.so")
	if err := os.WriteFile(androidLib, []byte("so"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := removeOutputs(androidLib, AndroidVariant()); err != nil {
		t.Fatalf("removeOutputs android in %s: %v", bracketBin, err)
	}
	if _, err := os.Stat(androidLib); !os.IsNotExist(err) {
		t.Errorf("libgodot_android.so should be removed, stat err = %v", err)
	}

	// Wildcards in the parent directory must not match sibling directories.
	wildBin := filepath.Join(root, "godot-?", "bin")
	siblingBin := filepath.Join(root, "godot-a", "bin")
	for _, dir := range []string{wildBin, siblingBin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, stem+".zip"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := removeOutputs(filepath.Join(wildBin, stem+".zip"), Variant{}); err != nil {
		t.Fatalf("removeOutputs web in %s: %v", wildBin, err)
	}
	if _, err := os.Stat(filepath.Join(wildBin, stem+".zip")); !os.IsNotExist(err) {
		t.Errorf("target zip should be removed, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(siblingBin, stem+".zip")); err != nil {
		t.Errorf("sibling directory zip must not be removed: %v", err)
	}
}

func TestVersionsHonoursCallerDeadline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake tools are shell scripts")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "godot")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "version.py"), []byte("major = 4\nminor = 8\npatch = 0\nstatus = \"stable\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Run("emcc", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(bin, "emcc"), []byte("#!/bin/sh\nsleep 10\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		tc := Toolchain{GodotSrc: src}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		if _, _, err := tc.Versions(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Versions(emcc) err = %v, want context.DeadlineExceeded", err)
		}
	})
	t.Run("scons", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(bin, "emcc"), []byte("#!/bin/sh\necho 'emcc (Emscripten) 6.0.12 (abc)'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		scons := filepath.Join(bin, "scons")
		if err := os.WriteFile(scons, []byte("#!/bin/sh\nsleep 10\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		tc := Toolchain{GodotSrc: src, SCons: scons}
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		if _, _, err := tc.Versions(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Versions(scons) err = %v, want context.DeadlineExceeded", err)
		}
	})
}
