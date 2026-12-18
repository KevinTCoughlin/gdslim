package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/kevintcoughlin/gdslim/internal/export"
	"github.com/kevintcoughlin/gdslim/internal/template"
)

// fakeAndroidEditorEnv makes this test binary act as a Godot editor that
// exports Android presets (TestMain): its value is the version it prints.
const fakeAndroidEditorEnv = "GDSLIM_TEST_FAKE_ANDROID_EDITOR"

// fakeAndroidEditor does what the editor's Android export does with a
// preset, as far as gdslim depends on it: it takes the engine library from
// the preset's custom template, or with Gradle from the release AAR of the
// project's android/build, and writes an APK with it, the template's other
// libraries, the project's GDExtension library if it has one, and the
// preset's application id and exclude filter. $FAKE_EDITOR_DROP names a
// preset whose APK leaves the GDExtension library out.
func fakeAndroidEditor(args []string) int {
	if slices.Contains(args, "--version") {
		fmt.Println(os.Getenv(fakeAndroidEditorEnv))
		return 0
	}
	var project, preset, out string
	for i, a := range args {
		switch a {
		case "--path":
			project = args[i+1]
		case "--export-release":
			preset, out = args[i+1], args[i+2]
		}
	}
	if preset == "" {
		return 0 // --import
	}
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, "fake editor:", err)
		return 1
	}
	cfg, err := os.ReadFile(filepath.Join(project, "export_presets.cfg"))
	if err != nil {
		return fail(err)
	}
	p, ok, err := export.ProjectPreset(cfg, export.AndroidPlatform, preset)
	if err != nil || !ok {
		return fail(fmt.Errorf("no preset %q: %v", preset, err))
	}
	abis := p.AndroidABIs()
	if len(abis) == 0 {
		return fail(fmt.Errorf("preset %q exports no ABI", preset))
	}
	// As the editor: the file's extension is the format's, and an AAB
	// needs Gradle.
	format, err := p.AndroidFormat()
	if err != nil {
		return fail(err)
	}
	if filepath.Ext(out) != "."+format {
		return fail(fmt.Errorf("invalid filename %s for an %s", out, format))
	}
	if format == export.FormatAAB && !p.Gradle() {
		return fail(errors.New("an AAB needs a Gradle build"))
	}
	root := ""
	if format == export.FormatAAB {
		root = "base/"
	}
	entries := map[string][]byte{
		root + "assets/preset.txt": []byte(p.Option("package/unique_name") + "\n" + p.Setting("exclude_filter") + "\n"),
	}
	if p.Gradle() {
		if v, _ := os.ReadFile(filepath.Join(project, "android", ".build_version")); strings.TrimSpace(string(v)) != "4.8.stable" {
			return fail(fmt.Errorf("the build template's version is %q", v))
		}
		aar, err := zip.OpenReader(filepath.Join(project, "android", "build", filepath.FromSlash(export.GradleEngineAAR)))
		if err != nil {
			return fail(err)
		}
		defer func() { _ = aar.Close() }()
		for _, f := range aar.File {
			// Only the libraries of the ABIs the preset turns on.
			for _, abi := range abis {
				if name, ok := strings.CutPrefix(f.Name, "jni/"+abi+"/"); ok {
					if entries[root+"lib/"+abi+"/"+name], err = readEntry(f); err != nil {
						return fail(err)
					}
				}
			}
		}
	} else {
		tmpl, err := zip.OpenReader(p.Option("custom_template/release"))
		if err != nil {
			return fail(err)
		}
		defer func() { _ = tmpl.Close() }()
		for _, f := range tmpl.File {
			for _, abi := range abis {
				if strings.HasPrefix(f.Name, "lib/"+abi+"/") {
					if entries[f.Name], err = readEntry(f); err != nil {
						return fail(err)
					}
				}
			}
		}
	}
	// The project's extension has a library for arm64 only.
	if lib, err := os.ReadFile(filepath.Join(project, "bin", "libgame.so")); err == nil && os.Getenv("FAKE_EDITOR_DROP") != preset && slices.Contains(abis, "arm64-v8a") {
		entries[root+"lib/arm64-v8a/libgame.so"] = lib
	}
	method := zip.Store
	if format == export.FormatAAB {
		// A bundle deflates everything.
		method = zip.Deflate
		entries["BundleConfig.pb"] = []byte("config")
	}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for name := range entries {
			if !yield(name) {
				return
			}
		}
	}) {
		e, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: method})
		if err != nil {
			return fail(err)
		}
		if _, err := e.Write(entries[name]); err != nil {
			return fail(err)
		}
	}
	if err := w.Close(); err != nil {
		return fail(err)
	}
	if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
		return fail(err)
	}
	// As apksigner does beside a signed APK.
	_ = os.WriteFile(out+".idsig", []byte("sig"), 0o644)
	return 0
}

func readEntry(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	return io.ReadAll(rc)
}

func testZip(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, text := range entries {
		e, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

const officialEngine = "official engine: every class and module, the official flags"

// fakeAndroidTools is fakeTools for Android: a source tree that names an
// NDK, an SDK that has it, a scons that writes the engine library where
// Godot's build does (larger without a profile), the official templates,
// and this test binary as the editor.
func fakeAndroidTools(t *testing.T) []string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	root := t.TempDir()
	files := map[string]string{
		"godot-src/version.py":                          "major = 4\nminor = 8\npatch = 0\nstatus = \"stable\"\n",
		"godot-src/platform/android/detect.py":          "def get_ndk_version():\n    return \"29.0.1\"\n",
		"sdk/ndk/29.0.1/toolchains/llvm/prebuilt/.keep": "",
		"bin/scons": `#!/bin/sh
[ "$1" = --version ] && exit 0
[ -n "$ANDROID_HOME" ] || { echo "no ANDROID_HOME" >&2; exit 1; }
echo "$*" >>"` + filepath.Join(root, "scons-args") + `"
abi=arm64-v8a suffix=
case "$*" in
*arch=arm32*) abi=armeabi-v7a suffix=" for arm32" ;;
*arch=x86_64*) abi=x86_64 suffix=" for x86_64" ;;
*arch=x86_32*) abi=x86 suffix=" for x86_32" ;;
esac
out=platform/android/java/lib/libs/release/$abi
mkdir -p $out
case "$*" in
*build_profile=*) echo "slim engine$suffix" >$out/libgodot_android.so ;;
*) echo "baseline engine: every class and module$suffix" >$out/libgodot_android.so ;;
esac
`,
		"godot": "#!/bin/sh\n" + fakeAndroidEditorEnv + "=4.8.stable.official.6b1d9928d exec '" + os.Args[0] + "' \"$@\"\n",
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
	templates := filepath.Join(root, "templates")
	if err := os.MkdirAll(templates, 0o755); err != nil {
		t.Fatal(err)
	}
	testZip(t, filepath.Join(templates, "android_release.apk"), map[string]string{
		"classes.dex":                         "dex",
		"lib/arm64-v8a/libgodot_android.so":   officialEngine,
		"lib/arm64-v8a/libc++_shared.so":      "stl",
		"lib/armeabi-v7a/libgodot_android.so": "official 32",
	})
	aar := filepath.Join(root, "godot-lib.aar")
	testZip(t, aar, map[string]string{"classes.jar": "jar", "jni/arm64-v8a/libgodot_android.so": officialEngine, "jni/arm64-v8a/libc++_shared.so": "stl",
		"jni/armeabi-v7a/libgodot_android.so": "official 32", "jni/x86_64/libgodot_android.so": "official x86_64"})
	aarBytes, err := os.ReadFile(aar)
	if err != nil {
		t.Fatal(err)
	}
	testZip(t, filepath.Join(templates, "android_source.zip"), map[string]string{"gradlew": "#!/bin/sh\n", export.GradleEngineAAR: string(aarBytes)})
	return []string{
		"-platform", "android", "-editor", filepath.Join(root, "godot"), "-godot-src", filepath.Join(root, "godot-src"),
		"-android-sdk", filepath.Join(root, "sdk"), "-scons", filepath.Join(root, "bin", "scons"),
		"-official-template", templates, "-cache", filepath.Join(root, "cache"),
	}
}

func androidProject(gradle bool) map[string]string {
	files := map[string]string{}
	for name, text := range smallProject {
		files[name] = text
	}
	files["export_presets.cfg"] = fmt.Sprintf(`[preset.0]

name="Android"
platform="Android"
runnable=true
export_filter="all_resources"
exclude_filter="design/*"

[preset.0.options]

gradle_build/use_gradle_build=%v
architectures/armeabi-v7a=true
architectures/arm64-v8a=true
package/unique_name="com.example.game"
`, gradle)
	files["game.gdextension"] = "[libraries]\n\nandroid.release.arm64 = \"res://bin/libgame.so\"\n"
	// The library names a 3D class no scene or script does.
	files["bin/libgame.so"] = "\x00CPUParticles3D\x00set_emitting\x00"
	// What the project's own Gradle install left must not be exported.
	files["android/build/stale.txt"] = "the project's own build template"
	return files
}

func TestBuildAndroid(t *testing.T) {
	for _, gradle := range []bool{false, true} {
		t.Run(fmt.Sprintf("gradle=%v", gradle), func(t *testing.T) {
			dir := writeProject(t, androidProject(gradle))
			out := filepath.Join(t.TempDir(), "android")
			// The preset turns on two ABIs; -android-abi asks for one.
			args := append(fakeAndroidTools(t), "-exclude", "tests/*", "-android-package", "com.example.game.gdslim", "-android-abi", "arm64-v8a", "-o", out, dir)
			var stdout, stderr bytes.Buffer
			if code := run(append([]string{"build"}, args...), &stdout, &stderr); code != 0 {
				t.Fatalf("exit %d: %s", code, stderr.String())
			}
			var r buildReport
			if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
				t.Fatalf("stdout: %v\n%s", err, stdout.String())
			}
			if r.Platform != "android" || r.NDK != "29.0.1" || r.Emscripten != "" || !r.Variant.IsAndroid() || r.Variant.Arch != "arm64-v8a" ||
				r.Template.Key.NDK != "29.0.1" || !r.BaselineTemplate.Key.Baseline() || r.Template.Hash == r.BaselineTemplate.Hash ||
				filepath.Base(r.Template.Template) != "libgodot_android.arm64-v8a.release.so" {
				t.Errorf("report = %+v", r)
			}
			a := r.Android
			if a == nil || a.Gradle != gradle || a.Package != "com.example.game.gdslim" || a.ABI != "arm64-v8a" ||
				!slices.Equal(a.ABIs, []string{"arm64-v8a"}) || a.Format != "apk" || a.File != apkName || len(a.Others) != 0 {
				t.Fatalf("android = %+v", a)
			}
			// Each APK holds its own engine, and every one the extension.
			for name, want := range map[string]string{"official": officialEngine, "baseline": "baseline engine: every class and module\n", "slim": "slim engine\n"} {
				apk, err := zip.OpenReader(filepath.Join(out, name, apkName))
				if err != nil {
					t.Fatal(err)
				}
				got := map[string]string{}
				for _, f := range apk.File {
					data, err := readEntry(f)
					if err != nil {
						t.Fatal(err)
					}
					got[f.Name] = string(data)
				}
				_ = apk.Close()
				if got["lib/arm64-v8a/libgodot_android.so"] != want || got["lib/arm64-v8a/libgame.so"] == "" || got["lib/arm64-v8a/libc++_shared.so"] != "stl" {
					t.Errorf("%s APK = %q", name, got)
				}
				if _, ok := got["lib/armeabi-v7a/libgodot_android.so"]; ok {
					t.Errorf("%s APK holds another ABI's engine", name)
				}
				filter := "design/*"
				if name == "slim" {
					filter = "design/*, tests/*"
				}
				if got["assets/preset.txt"] != "com.example.game.gdslim\n"+filter+"\n" {
					t.Errorf("%s preset = %q", name, got["assets/preset.txt"])
				}
				if _, err := os.Stat(filepath.Join(out, name, apkName+".idsig")); err == nil {
					t.Errorf("%s: the signature file is still beside the APK", name)
				}
			}
			if !slices.Equal(a.Slim.Libraries, []string{"libc++_shared.so", "libgame.so"}) || a.Slim.EngineSize != int64(len("slim engine\n")) {
				t.Errorf("slim APK = %+v", a.Slim)
			}
			// The sizes add up, and the profile's part is the engines'.
			s := r.Sizes
			if s.Saved != s.Toolchain.plus(s.Profile).plus(s.Excludes) || s.Profile.Raw != a.Baseline.Engine.Raw-a.Slim.Engine.Raw || s.Profile.Raw <= 0 ||
				s.Official.Raw != r.Official.Sizes.Total.Raw || len(r.Slim.Sizes.Files) != 1 {
				t.Errorf("sizes = %+v", s)
			}
			// The extension's library was read: its 3D class is kept.
			var analysis analyzeReport
			data, err := os.ReadFile(filepath.Join(out, analysisFile))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &analysis); err != nil {
				t.Fatal(err)
			}
			if len(analysis.Extensions) != 1 || !slices.Contains(analysis.Extensions[0].Classes, "CPUParticles3D") ||
				slices.Contains(analysis.DisabledClasses, "CPUParticles3D") || analysis.BuildOptions["disable_3d"] || analysis.ExportPreset != "Android" {
				t.Errorf("analysis: extensions %+v, disable_3d %v", analysis.Extensions, analysis.BuildOptions["disable_3d"])
			}
			notes := strings.Join(r.ExportPreset.Notes, "\n")
			if !strings.Contains(notes, "the export is for arm64-v8a, not the preset's architectures (armeabi-v7a, arm64-v8a)") || !strings.Contains(notes, "-android-package") {
				t.Errorf("notes = %q", notes)
			}
			if gradle {
				if _, err := os.Stat(filepath.Join(out, "project", "android", "build", "stale.txt")); err == nil {
					t.Error("the project's own build template was exported with")
				}
				if _, err := os.Stat(filepath.Join(dir, "android", "build", "stale.txt")); err != nil {
					t.Error("the original project's build template was changed")
				}
			} else if r.Slim.Template != filepath.Join(out, androidTemplates, "slim", "android_release.apk") {
				t.Errorf("slim template = %s", r.Slim.Template)
			}

			// Again: both engines come from the cache.
			stdout.Reset()
			if code := run(append([]string{"build"}, args...), &stdout, &stderr); code != 0 {
				t.Fatalf("second build: exit %d: %s", code, stderr.String())
			}
			if err := json.Unmarshal(stdout.Bytes(), &r); err != nil || !r.Template.Cached || !r.BaselineTemplate.Cached {
				t.Errorf("second build: cached %v, baseline cached %v, %v", r.Template.Cached, r.BaselineTemplate.Cached, err)
			}
		})
	}
}

// A preset that turns on two ABIs gets the engine of each, built from the
// one profile, in all three exports; and an Android App Bundle when the
// preset or -android-format asks for one.
func TestBuildAndroidABIsAndBundle(t *testing.T) {
	for _, tc := range []struct {
		name   string
		gradle bool
		flags  []string
		format string
		abis   []string
	}{
		{"the preset's two ABIs, APK template", false, nil, "apk", []string{"arm64-v8a", "armeabi-v7a"}},
		{"the preset's two ABIs, Gradle", true, nil, "apk", []string{"arm64-v8a", "armeabi-v7a"}},
		{"a bundle of two ABIs", true, []string{"-android-format", "aab"}, "aab", []string{"arm64-v8a", "armeabi-v7a"}},
		{"a bundle of other ABIs than the preset's", true, []string{"-android-format", "aab", "-android-abi", "x86_64, arm64-v8a"}, "aab", []string{"arm64-v8a", "x86_64"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeProject(t, androidProject(tc.gradle))
			out := filepath.Join(t.TempDir(), "android")
			tools := fakeAndroidTools(t)
			args := append(append(slices.Clone(tools), tc.flags...), "-o", out, dir)
			var stdout, stderr bytes.Buffer
			if code := run(append([]string{"build"}, args...), &stdout, &stderr); code != 0 {
				t.Fatalf("exit %d: %s", code, stderr.String())
			}
			var r buildReport
			if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
				t.Fatalf("stdout: %v\n%s", err, stdout.String())
			}
			a := r.Android
			file := "game." + tc.format
			if a == nil || !slices.Equal(a.ABIs, tc.abis) || a.ABI != tc.abis[0] || a.Format != tc.format || a.File != file || len(a.Others) != 1 || a.Others[0].ABI != tc.abis[1] {
				t.Fatalf("android = %+v", a)
			}
			second := tc.abis[1]
			arch := template.AndroidArch(second)
			o := a.Others[0]
			if r.Variant.Arch != "arm64-v8a" || o.Template.Key.Variant.Arch != second || !o.BaselineTemplate.Key.Baseline() ||
				o.Template.Key.Profile != r.Template.Key.Profile || o.Template.Hash == r.Template.Hash ||
				filepath.Base(o.Template.Template) != "libgodot_android."+second+".release.so" {
				t.Errorf("the second ABI's engines: %+v, %+v", o.Template.Key, o.BaselineTemplate.Key)
			}
			root := ""
			if tc.format == "aab" {
				root = "base/"
			}
			for name, want := range map[string]string{"official": "", "baseline": "baseline engine: every class and module", "slim": "slim engine"} {
				z, err := zip.OpenReader(filepath.Join(out, name, file))
				if err != nil {
					t.Fatal(err)
				}
				got := map[string]string{}
				for _, f := range z.File {
					data, err := readEntry(f)
					if err != nil {
						t.Fatal(err)
					}
					got[f.Name] = string(data)
				}
				_ = z.Close()
				first, other := want+"\n", want+" for "+arch+"\n"
				if want == "" {
					first, other = officialEngine, map[string]string{"armeabi-v7a": "official 32", "x86_64": "official x86_64"}[second]
				}
				if got[root+"lib/arm64-v8a/libgodot_android.so"] != first || got[root+"lib/"+second+"/libgodot_android.so"] != other || got[root+"lib/arm64-v8a/libgame.so"] == "" {
					t.Errorf("%s %s = %q", name, file, got)
				}
			}
			// The profile's part of the saving is both ABIs' engines.
			profile := a.Baseline.Engine.Raw - a.Slim.Engine.Raw + o.Baseline.Engine.Raw - o.Slim.Engine.Raw
			if s := r.Sizes; s.Profile.Raw != profile || o.Baseline.Engine.Raw <= o.Slim.Engine.Raw || s.Saved != s.Toolchain.plus(s.Profile).plus(s.Excludes) {
				t.Errorf("sizes = %+v, want a profile part of %d", s, profile)
			}
			if !slices.Equal(o.Slim.Libraries, o.Official.Libraries) || !slices.Contains(a.Slim.Libraries, "libgame.so") || slices.Contains(o.Slim.Libraries, "libgame.so") {
				t.Errorf("libraries: %v, %v", a.Slim.Libraries, o.Slim.Libraries)
			}
			notes := strings.Join(r.ExportPreset.Notes, "\n")
			if strings.Contains(notes, "not the preset's architectures") != (len(tc.flags) == 4) || strings.Contains(notes, "an AAB, not the preset's APK") != (tc.format == "aab") {
				t.Errorf("notes = %q", notes)
			}
			if strings.Contains(stderr.String(), "a phone downloads less") != (tc.format == "aab") {
				t.Errorf("stderr: %s", stderr.String())
			}
			// Each ABI was built by its SCons name, and logged apart.
			sconsArgs, err := os.ReadFile(filepath.Join(filepath.Dir(tools[slices.Index(tools, "-scons")+1]), "..", "scons-args"))
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(sconsArgs), "arch="+arch+" "); n != 2 || strings.Count(string(sconsArgs), "arch=arm64 ") != 2 {
				t.Errorf("scons ran %d times for %s:\n%s", n, arch, sconsArgs)
			}
			if _, err := os.Stat(filepath.Join(out, "logs", "scons-"+second+".log")); err != nil {
				t.Error(err)
			}
			// The analysis read the extension for both ABIs; it has a
			// library for arm64 only.
			var analysis analyzeReport
			data, err := os.ReadFile(filepath.Join(out, analysisFile))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &analysis); err != nil {
				t.Fatal(err)
			}
			if len(analysis.Extensions) != 1 || !slices.Equal(analysis.Extensions[0].Libraries, []string{"bin/libgame.so"}) {
				t.Errorf("extensions = %+v", analysis.Extensions)
			}
		})
	}
}

func TestBuildAndroidRefuses(t *testing.T) {
	t.Run("a bundle without Gradle", func(t *testing.T) {
		var stderr bytes.Buffer
		args := append(fakeAndroidTools(t), "-android-format", "aab", "-o", filepath.Join(t.TempDir(), "o"), writeProject(t, androidProject(false)))
		if code := run(append([]string{"build"}, args...), &bytes.Buffer{}, &stderr); code != 1 || !strings.Contains(stderr.String(), "needs a preset that exports with Gradle") {
			t.Errorf("exit %d: %s", code, stderr.String())
		}
	})
	t.Run("an ABI Godot does not build", func(t *testing.T) {
		var stderr bytes.Buffer
		args := append(fakeAndroidTools(t), "-android-abi", "arm64-v8a,mips", "-o", filepath.Join(t.TempDir(), "o"), writeProject(t, androidProject(false)))
		if code := run(append([]string{"build"}, args...), &bytes.Buffer{}, &stderr); code != 1 || !strings.Contains(stderr.String(), `-android-abi "mips": want one or more of arm64-v8a, armeabi-v7a, x86_64, x86`) {
			t.Errorf("exit %d: %s", code, stderr.String())
		}
	})
	t.Run("flags", func(t *testing.T) {
		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"build", "-platform", "android", "-android-format", "zip", "x"}, `-android-format "zip": want apk or aab`},
			{[]string{"build", "-android-abi", "arm64-v8a", "x"}, "are for -platform android"},
			{[]string{"build", "-android-format", "aab", "x"}, "are for -platform android"},
			{[]string{"analyze", "-android-abi", "arm64-v8a", "x"}, "-android-abi is for -platform android"},
		} {
			var stderr bytes.Buffer
			if code := run(tc.args, &bytes.Buffer{}, &stderr); code != 2 || !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("%v: exit %d: %s", tc.args, code, stderr.String())
			}
		}
	})
	t.Run("an extension library not built", func(t *testing.T) {
		files := androidProject(false)
		delete(files, "bin/libgame.so")
		var stderr bytes.Buffer
		args := append(fakeAndroidTools(t), "-o", filepath.Join(t.TempDir(), "o"), writeProject(t, files))
		if code := run(append([]string{"build"}, args...), &bytes.Buffer{}, &stderr); code != 1 || !strings.Contains(stderr.String(), "build the extension for the target first") {
			t.Errorf("exit %d: %s", code, stderr.String())
		}
	})
	t.Run("an APK without the extension's library", func(t *testing.T) {
		t.Setenv("FAKE_EDITOR_DROP", "gdslim slim")
		var stderr bytes.Buffer
		out := filepath.Join(t.TempDir(), "o")
		args := append(fakeAndroidTools(t), "-o", out, writeProject(t, androidProject(false)))
		if code := run(append([]string{"build"}, args...), &bytes.Buffer{}, &stderr); code != 1 || !strings.Contains(stderr.String(), "the slim APK's native libraries for arm64-v8a are [libc++_shared.so], but the official APK's are [libc++_shared.so libgame.so]") {
			t.Errorf("exit %d: %s", code, stderr.String())
		}
		if _, err := os.Stat(filepath.Join(out, buildFile)); err == nil {
			t.Error("a refused build wrote build.json")
		}
	})
	t.Run("no NDK", func(t *testing.T) {
		args := fakeAndroidTools(t)
		sdk := args[slices.Index(args, "-android-sdk")+1]
		if err := os.RemoveAll(filepath.Join(sdk, "ndk")); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		args = append(args, "-o", filepath.Join(t.TempDir(), "o"), writeProject(t, androidProject(false)))
		if code := run(append([]string{"build"}, args...), &bytes.Buffer{}, &stderr); code != 1 || !strings.Contains(stderr.String(), `sdkmanager "ndk;29.0.1"`) {
			t.Errorf("exit %d: %s", code, stderr.String())
		}
	})
	t.Run("a Web toolchain asked for an Android engine", func(t *testing.T) {
		if _, err := template.BuildBaseline(t.Context(), template.Toolchain{}, t.TempDir(), template.Presets["safe"], template.AndroidVariant()); err == nil ||
			!strings.Contains(err.Error(), "the toolchain builds for web") {
			t.Errorf("err = %v", err)
		}
	})
}

// TestAnalyzeAndroidModules: for Android the profile also decides the
// modules only Android templates build (camera, raycast); for Web it never
// names them.
func TestAnalyzeAndroidModules(t *testing.T) {
	options := func(t *testing.T, files map[string]string, platform string) map[string]bool {
		t.Helper()
		profile := filepath.Join(t.TempDir(), "p.gdbuild")
		var stderr bytes.Buffer
		if code := run([]string{"analyze", "-editor", "", "-exclude", "tests/*", "-platform", platform, "-o", profile, writeProject(t, files)}, &bytes.Buffer{}, &stderr); code != 0 {
			t.Fatalf("exit %d: %s", code, stderr.String())
		}
		data, err := os.ReadFile(profile)
		if err != nil {
			t.Fatal(err)
		}
		var p struct {
			Options map[string]bool `json:"disabled_build_options"`
		}
		if err := json.Unmarshal(data, &p); err != nil {
			t.Fatal(err)
		}
		return p.Options
	}
	has := func(o map[string]bool, id string) bool { _, ok := o[id]; return ok }
	threeD := androidProject(false) // its library names a 3D class
	twoD := androidProject(false)
	twoD["bin/libgame.so"] = "\x00Node2D\x00set_position\x00"
	camera := androidProject(false)
	camera["bin/libgame.so"] = "\x00CameraServer\x00feeds\x00"
	for _, tt := range []struct {
		name            string
		files           map[string]string
		platform        string
		camera, raycast bool // turned off?
	}{
		{"android, 2D", twoD, "android", true, true},
		{"android, 3D", threeD, "android", true, false},
		{"android, 2D, the library names CameraServer", camera, "android", false, true},
		{"web, 2D", smallProject, "web", false, false},
	} {
		o := options(t, tt.files, tt.platform)
		if has(o, "module_camera_enabled") != tt.camera || has(o, "module_raycast_enabled") != tt.raycast {
			t.Errorf("%s: camera off %v, raycast off %v; want %v, %v", tt.name,
				has(o, "module_camera_enabled"), has(o, "module_raycast_enabled"), tt.camera, tt.raycast)
		}
		if tt.raycast && !o["disable_3d"] {
			t.Errorf("%s: raycast off without disable_3d", tt.name)
		}
	}
}
