package export

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeZip writes an archive with the entries given as name, text pairs;
// entries under lib/ and jni/ are stored, the rest deflated.
func writeZip(t *testing.T, path string, entries ...string) {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for i := 0; i < len(entries); i += 2 {
		method := zip.Deflate
		if strings.HasPrefix(entries[i], "lib/") || strings.HasPrefix(entries[i], "jni/") {
			method = zip.Store
		}
		e, err := w.CreateHeader(&zip.FileHeader{Name: entries[i], Method: method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Write([]byte(entries[i+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readZip(t *testing.T, path string) map[string]string {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	out := map[string]string{}
	for _, f := range r.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(data)
	}
	return out
}

func TestAndroidTemplateReplacesOnlyTheEngine(t *testing.T) {
	dir := t.TempDir()
	official := filepath.Join(dir, "android_release.apk")
	writeZip(t, official,
		"AndroidManifest.xml", "manifest",
		"classes.dex", strings.Repeat("dex", 100),
		"lib/arm64-v8a/libgodot_android.so", "official engine",
		"lib/arm64-v8a/libc++_shared.so", "stl",
		"lib/armeabi-v7a/libgodot_android.so", "official 32",
		"lib/x86_64/libc++_shared.so", "stl x86")
	engine := filepath.Join(dir, "engine.so")
	if err := os.WriteFile(engine, []byte("slim engine"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out.apk")
	if err := AndroidTemplate(official, map[string]string{"arm64-v8a": engine}, "libgodot_android.so", dst); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, dst)
	want := map[string]string{
		"AndroidManifest.xml":               "manifest",
		"classes.dex":                       strings.Repeat("dex", 100),
		"lib/arm64-v8a/libgodot_android.so": "slim engine",
		"lib/arm64-v8a/libc++_shared.so":    "stl",
	}
	if len(got) != len(want) {
		t.Errorf("entries = %v", got)
	}
	for name, text := range want {
		if got[name] != text {
			t.Errorf("%s = %q, want %q", name, got[name], text)
		}
	}
	if readZip(t, official)["lib/arm64-v8a/libgodot_android.so"] != "official engine" {
		t.Error("the official template was changed")
	}

	// Two ABIs: each gets its engine, and every other ABI still goes.
	engine32 := filepath.Join(dir, "engine32.so")
	if err := os.WriteFile(engine32, []byte("slim 32"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AndroidTemplate(official, map[string]string{"arm64-v8a": engine, "armeabi-v7a": engine32}, "libgodot_android.so", dst); err != nil {
		t.Fatal(err)
	}
	got = readZip(t, dst)
	if got["lib/arm64-v8a/libgodot_android.so"] != "slim engine" || got["lib/armeabi-v7a/libgodot_android.so"] != "slim 32" ||
		got["lib/arm64-v8a/libc++_shared.so"] != "stl" || len(got) != 5 {
		t.Errorf("two ABIs: entries = %v", got)
	}

	// A template without the ABI's engine is refused, and leaves no file.
	if err := AndroidTemplate(official, map[string]string{"x86": engine}, "libgodot_android.so", dst+".2"); err == nil || !strings.Contains(err.Error(), "holds no lib/x86/libgodot_android.so") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(dst + ".2"); err == nil {
		t.Error("a refused template was left behind")
	}
}

func TestGradleTemplateInstallAndEngine(t *testing.T) {
	dir := t.TempDir()
	aar := filepath.Join(dir, "lib.aar")
	writeZip(t, aar, "classes.jar", "jar", "jni/arm64-v8a/libgodot_android.so", "official engine", "jni/x86_64/libgodot_android.so", "official x86")
	aarBytes, err := os.ReadFile(aar)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "android_source.zip")
	writeZip(t, source, "gradlew", "#!/bin/sh\n", "build.gradle", "gradle", "libs/", "", GradleEngineAAR, string(aarBytes))
	project := filepath.Join(dir, "project")
	// What an earlier install left is replaced; the project's own files
	// beside it stay.
	for name, text := range map[string]string{"android/build/stale.txt": "old", "android/AndroidManifest.xml": "mine"} {
		p := filepath.Join(project, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := InstallGradleTemplate(source, project, "4.8.stable"); err != nil {
		t.Fatal(err)
	}
	build := filepath.Join(project, "android", "build")
	if _, err := os.Stat(filepath.Join(build, "stale.txt")); err == nil {
		t.Error("the earlier install's file is still there")
	}
	if data, _ := os.ReadFile(filepath.Join(project, "android", "AndroidManifest.xml")); string(data) != "mine" {
		t.Error("the project's own android file was changed")
	}
	if data, _ := os.ReadFile(filepath.Join(project, "android", ".build_version")); string(data) != "4.8.stable\n" {
		t.Errorf(".build_version = %q", data)
	}
	if _, err := os.Stat(filepath.Join(build, ".gdignore")); err != nil {
		t.Error("no .gdignore in the build folder")
	}
	if fi, err := os.Stat(filepath.Join(build, "gradlew")); err != nil || fi.Mode()&0o100 == 0 {
		t.Errorf("gradlew: %v, %v", fi, err)
	}

	engine := filepath.Join(dir, "engine.so")
	if err := os.WriteFile(engine, []byte("slim engine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetGradleEngine(build, map[string]string{"arm64-v8a": engine}, "libgodot_android.so"); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, filepath.Join(build, filepath.FromSlash(GradleEngineAAR)))
	if got["jni/arm64-v8a/libgodot_android.so"] != "slim engine" || got["jni/x86_64/libgodot_android.so"] != "official x86" || got["classes.jar"] != "jar" {
		t.Errorf("AAR = %v", got)
	}

	// An archive entry that leaves the folder is refused.
	evil := filepath.Join(dir, "evil.zip")
	writeZip(t, evil, "../escape.txt", "x")
	if err := InstallGradleTemplate(evil, project, "4.8.stable"); err == nil || !strings.Contains(err.Error(), "leaves the archive's folder") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, "android", "escape.txt")); err == nil {
		t.Error("an entry was written outside the build folder")
	}
}

func TestInspectAPK(t *testing.T) {
	dir := t.TempDir()
	apk := filepath.Join(dir, "game.apk")
	engine := strings.Repeat("engine ", 1000)
	writeZip(t, apk,
		"assets/project.binary", "pck",
		"lib/", "",
		"lib/arm64-v8a/", "",
		"lib/arm64-v8a/nested/", "",
		"lib/arm64-v8a/libgodot_android.so", engine,
		"lib/arm64-v8a/nested/libgodot_android.so", "nested",
		"lib/arm64-v8a/libgame.so", "extension",
		"lib/arm64-v8a/README.txt", "metadata",
		"lib/arm64-v8a/libc++_shared.so", "stl",
		"lib/x86_64/libgodot_android.so", "other")
	info, err := InspectAPK(context.Background(), apk, FormatAPK, "arm64-v8a", "libgodot_android.so", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if info.EngineSize != int64(len(engine)) || info.Engine.Raw != int64(len(engine)) || len(info.EngineSHA256) != 64 ||
		info.Engine.Gzip == 0 || info.Engine.Gzip >= info.Engine.Raw || info.Engine.Name != "lib/arm64-v8a/libgodot_android.so" ||
		!slices.Equal(info.Libraries, []string{"libc++_shared.so", "libgame.so"}) {
		t.Errorf("info = %+v", info)
	}
	if _, err := InspectAPK(context.Background(), apk, FormatAPK, "armeabi-v7a", "libgodot_android.so", "", t.TempDir()); err == nil || !strings.Contains(err.Error(), "no engine for armeabi-v7a") {
		t.Errorf("err = %v", err)
	}
	// A deflated entry, as the prebuilt template holds the engine: its
	// part of the APK, compressed or not, is the bytes it takes there.
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	// A ZIP directory can be marked by mode alone, without a trailing slash.
	directory := &zip.FileHeader{Name: "lib/arm64-v8a/libdir.so"}
	directory.SetMode(os.ModeDir | 0o755)
	if _, err := w.CreateHeader(directory); err != nil {
		t.Fatal(err)
	}
	link := &zip.FileHeader{Name: "lib/arm64-v8a/liblink.so"}
	link.SetMode(os.ModeSymlink | 0o777)
	target, err := w.CreateHeader(link)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := target.Write([]byte("libgodot_android.so")); err != nil {
		t.Fatal(err)
	}
	e, err := w.CreateHeader(&zip.FileHeader{Name: "lib/arm64-v8a/libgodot_android.so", Method: zip.Deflate})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Write([]byte(engine)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(apk, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err = InspectAPK(context.Background(), apk, FormatAPK, "arm64-v8a", "libgodot_android.so", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Libraries) != 0 {
		t.Errorf("unexpected libraries: %v", info.Libraries)
	}
	if info.EngineSize != int64(len(engine)) || info.Engine.Raw >= info.EngineSize || info.Engine.Raw == 0 || info.Engine.Gzip != info.Engine.Raw || info.Engine.Brotli != 0 {
		t.Errorf("deflated: info = %+v", info)
	}

	// An Android App Bundle holds the libraries in its base module, and
	// deflated; an APK's paths are not looked at.
	aab := filepath.Join(dir, "game.aab")
	buf.Reset()
	w = zip.NewWriter(&buf)
	for _, entry := range [][2]string{{"base/lib/arm64-v8a/libgodot_android.so", engine}, {"base/lib/arm64-v8a/libgame.so", "extension"},
		{"base/lib/armeabi-v7a/libgodot_android.so", "engine 32"}, {"lib/arm64-v8a/libgodot_android.so", "not the bundle's"}, {"BundleConfig.pb", "config"}} {
		e, err := w.CreateHeader(&zip.FileHeader{Name: entry[0], Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Write([]byte(entry[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(aab, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err = InspectAPK(context.Background(), aab, FormatAAB, "arm64-v8a", "libgodot_android.so", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if info.EngineSize != int64(len(engine)) || info.Engine.Name != "base/lib/arm64-v8a/libgodot_android.so" || info.Engine.Raw >= info.EngineSize ||
		info.Engine.Gzip != info.Engine.Raw || !slices.Equal(info.Libraries, []string{"libgame.so"}) {
		t.Errorf("AAB: info = %+v", info)
	}
	if info, err = InspectAPK(context.Background(), aab, FormatAAB, "armeabi-v7a", "libgodot_android.so", "", t.TempDir()); err != nil || info.EngineSize != int64(len("engine 32")) {
		t.Errorf("AAB, armeabi-v7a: %+v, %v", info, err)
	}
	if _, err := InspectAPK(context.Background(), aab, FormatAAB, "x86_64", "libgodot_android.so", "", t.TempDir()); err == nil {
		t.Error("an AAB without the ABI passes")
	}
}

const androidPresets = `[preset.0]

name="Web"
platform="Web"
runnable=true

[preset.0.options]

variant/thread_support=false

[preset.1]

name="Android"
platform="Android"
runnable=true
custom_features="shareware"
exclude_filter="design/*"

[preset.1.options]

gradle_build/use_gradle_build=true
gradle_build/export_format=1
architectures/armeabi-v7a=true
architectures/arm64-v8a=true
package/unique_name="com.example.game"

[preset.2]

name="Store"
platform="Android"
runnable=false

[preset.2.options]

gradle_build/use_gradle_build=false
architectures/arm64-v8a=true
package/unique_name="com.example.game.store"
`

func TestAndroidPreset(t *testing.T) {
	p, ok, err := ProjectPreset([]byte(androidPresets), AndroidPlatform, "")
	if err != nil || !ok || p.Name != "Android" || !p.Gradle() {
		t.Fatalf("preset = %+v, %v, %v", p, ok, err)
	}
	store, ok, err := ProjectPreset([]byte(androidPresets), AndroidPlatform, "Store")
	if err != nil || !ok || store.Gradle() {
		t.Fatalf("Store = %+v, %v, %v", store, ok, err)
	}
	if _, _, err := ProjectPreset([]byte(androidPresets), AndroidPlatform, "Web"); err == nil || !strings.Contains(err.Error(), `no Android export preset named "Web" (it has "Android", "Store")`) {
		t.Errorf("err = %v", err)
	}
	// The Web preset is still the Web one.
	if web, ok, _ := ProjectWebPreset([]byte(androidPresets), ""); !ok || web.Name != "Web" {
		t.Errorf("web = %+v", web)
	}

	// What the preset itself exports: two ABIs, as an AAB.
	if abis := p.AndroidABIs(); !slices.Equal(abis, []string{"armeabi-v7a", "arm64-v8a"}) {
		t.Errorf("ABIs = %v", abis)
	}
	if format, err := p.AndroidFormat(); err != nil || format != FormatAAB {
		t.Errorf("format = %q, %v", format, err)
	}
	if format, err := store.AndroidFormat(); err != nil || format != FormatAPK || !slices.Equal(store.AndroidABIs(), []string{"arm64-v8a"}) {
		t.Errorf("Store: format %q, %v, ABIs %v", format, err, store.AndroidABIs())
	}
	aar := p
	aar.Options = map[string]string{"gradle_build/export_format": "2"}
	if _, err := aar.AndroidFormat(); err == nil || !strings.Contains(err.Error(), "AAR") {
		t.Errorf("an AAR preset: %v", err)
	}

	notes := strings.Join(p.AndroidNotes([]string{"arm64-v8a"}, FormatAPK, "com.example.game.gdslim"), "\n")
	for _, want := range []string{"the export is for arm64-v8a, not the preset's architectures (armeabi-v7a, arm64-v8a)", "an APK, not the preset's AAB",
		"com.example.game.gdslim (-android-package), not the preset's com.example.game"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}
	// Exported as the preset says, in whatever order the ABIs come: no note.
	if notes := p.AndroidNotes([]string{"arm64-v8a", "armeabi-v7a"}, FormatAAB, ""); len(notes) != 0 {
		t.Errorf("notes for the preset's own ABIs and format = %v", notes)
	}
	if notes := store.AndroidNotes([]string{"arm64-v8a"}, FormatAPK, ""); len(notes) != 0 {
		t.Errorf("Store notes = %v", notes)
	}
	if notes := strings.Join(store.AndroidNotes([]string{"arm64-v8a", "x86_64"}, FormatAAB, ""), "\n"); !strings.Contains(notes, "an AAB, not the preset's APK") ||
		!strings.Contains(notes, "for arm64-v8a, x86_64, not the preset's architectures (arm64-v8a)") {
		t.Errorf("Store notes = %s", notes)
	}

	// gdslim's preset is the project's, for Android, with the ABIs and the
	// format asked for and the application id; the editor finds it by name.
	bundle := AndroidOptions([]string{"arm64-v8a", "x86_64"}, FormatAAB, "")
	if bundle["gradle_build/export_format"] != "1" || bundle["architectures/x86_64"] != "true" || bundle["architectures/arm64-v8a"] != "true" ||
		bundle["architectures/armeabi-v7a"] != "false" || bundle["architectures/x86"] != "false" || bundle["package/unique_name"] != "" {
		t.Errorf("AAB options = %v", bundle)
	}
	out := AddPresets([]byte(androidPresets), Preset{Name: "gdslim slim", Base: p, Platform: AndroidPlatform,
		ExcludeFilter: "design/*, tests/*", Template: "/t/android_release.apk", Set: AndroidOptions([]string{"arm64-v8a"}, FormatAPK, "com.example.game.gdslim")})
	slim, ok, err := ProjectPreset(out, AndroidPlatform, "gdslim slim")
	if err != nil || !ok {
		t.Fatalf("gdslim slim: %v, %v\n%s", ok, err, out)
	}
	for key, want := range map[string]string{
		"architectures/arm64-v8a":       "true",
		"architectures/armeabi-v7a":     "false",
		"architectures/x86_64":          "false",
		"gradle_build/export_format":    "0",
		"gradle_build/use_gradle_build": "true",
		"package/unique_name":           `"com.example.game.gdslim"`,
		"custom_template/release":       `"/t/android_release.apk"`,
	} {
		if slim.Options[key] != want {
			t.Errorf("%s = %s, want %s", key, slim.Options[key], want)
		}
	}
	if slim.Setting("exclude_filter") != "design/*, tests/*" || slim.Setting("custom_features") != "shareware" || slim.Setting("platform") != "Android" {
		t.Errorf("settings = %v", slim.Settings)
	}
	if again, _, _ := ProjectPreset(out, AndroidPlatform, ""); again.Name != "Android" {
		t.Errorf("the project's preset is now %q", again.Name)
	}
}

// aarWithFolders is an AAR as Gradle's tools write it: with entries for
// its folders, each an empty deflated stream (two bytes), which Go's own
// writer never makes.
const aarWithFolders = "UEsDBBQAAAAIAAAAIQAAAAAAAgAAAAAAAAAEAAAAam5pLwMAUEsDBBQAAAAIAAAAIQAAAAAAAgAAAAAAAAAOAAAAam5pL2FybTY0LXY4YS8DAFBLAwQUAAAACAAAACEAPm/YEBEAAAAPAAAAIQAAAGpuaS9hcm02NC12OGEvbGliZ29kb3RfYW5kcm9pZC5zb8tPS8tMzkzMUUjNS8/MSwUAUEsDBBQAAAAAAAAAIQAS3ex4AwAAAAMAAAALAAAAY2xhc3Nlcy5qYXJqYXJQSwECFAMUAAAACAAAACEAAAAAAAIAAAAAAAAABAAAAAAAAAAAAAAAgAEAAAAAam5pL1BLAQIUAxQAAAAIAAAAIQAAAAAAAgAAAAAAAAAOAAAAAAAAAAAAAACAASQAAABqbmkvYXJtNjQtdjhhL1BLAQIUAxQAAAAIAAAAIQA+b9gQEQAAAA8AAAAhAAAAAAAAAAAAAACAAVIAAABqbmkvYXJtNjQtdjhhL2xpYmdvZG90X2FuZHJvaWQuc29QSwECFAMUAAAAAAAAACEAEt3seAMAAAADAAAACwAAAAAAAAAAAAAAgAGiAAAAY2xhc3Nlcy5qYXJQSwUGAAAAAAQABAD2AAAAzgAAAAAA"

func TestSetGradleEngineKeepsFolderEntries(t *testing.T) {
	data, err := base64.StdEncoding.DecodeString(aarWithFolders)
	if err != nil {
		t.Fatal(err)
	}
	build := t.TempDir()
	aar := filepath.Join(build, filepath.FromSlash(GradleEngineAAR))
	if err := os.MkdirAll(filepath.Dir(aar), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(aar, data, 0o644); err != nil {
		t.Fatal(err)
	}
	engine := filepath.Join(build, "engine.so")
	if err := os.WriteFile(engine, []byte("slim engine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetGradleEngine(build, map[string]string{"arm64-v8a": engine}, "libgodot_android.so"); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, aar)
	if _, ok := got["jni/arm64-v8a/"]; !ok || got["jni/arm64-v8a/libgodot_android.so"] != "slim engine" || got["classes.jar"] != "jar" || len(got) != 4 {
		t.Errorf("AAR = %q", got)
	}
}

type testZipEntry struct {
	name string
	mode fs.FileMode
	body string
}

func writeZipHeaders(t *testing.T, path string, headers []testZipEntry) {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, h := range headers {
		fh := &zip.FileHeader{Name: h.name, Method: zip.Deflate}
		if h.mode != 0 {
			fh.SetMode(h.mode)
		}
		e, err := w.CreateHeader(fh)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Write([]byte(h.body)); err != nil {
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

func TestGradleTemplateValidatesEntriesAndPreservesExistingBuild(t *testing.T) {
	dir := t.TempDir()
	project := filepath.Join(dir, "project")
	keep := filepath.Join(project, "android", "build", "keep.txt")
	if err := os.MkdirAll(filepath.Dir(keep), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		entries []testZipEntry
		wantErr string
	}{
		{"parent-traversal", []testZipEntry{{"../escape.txt", 0, "x"}}, "leaves the archive's folder"},
		{"backslash-traversal", []testZipEntry{{`..\escape.txt`, 0, "x"}}, "leaves the archive's folder"},
		{"symlink", []testZipEntry{{"link", fs.ModeSymlink | 0o777, "/etc/passwd"}}, "symbolic link"},
		{"root-slash-fifo", []testZipEntry{{"./", fs.ModeNamedPipe | 0o644, ""}}, "not a regular file"},
		{"dir-slash-fifo", []testZipEntry{{"pipe/", fs.ModeNamedPipe | 0o644, ""}}, "not a regular file"},
		{"dir-backslash-socket", []testZipEntry{{`sock\`, fs.ModeSocket | 0o755, ""}}, "not a regular file"},
		{"duplicate", []testZipEntry{{"libs/app.txt", 0o644, "one"}, {"libs/app.txt", 0o644, "two"}}, "appears twice"},
		{"case-duplicate", []testZipEntry{{"libs/app.txt", 0o644, "one"}, {"LIBS/app.txt", 0o644, "two"}}, "appears twice"},
		{"file-and-dir", []testZipEntry{{"libs", 0o644, "file"}, {"libs/app.txt", 0o644, "child"}}, "both a file and a folder"},
		{"dir-and-file", []testZipEntry{{"libs/", 0, ""}, {"LIBS", 0o644, "file"}}, "both a file and a folder"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			zipPath := filepath.Join(dir, tc.name+".zip")
			writeZipHeaders(t, zipPath, tc.entries)
			err := InstallGradleTemplate(zipPath, project, "4.8.stable")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
			}
			got, rerr := os.ReadFile(keep)
			if rerr != nil || string(got) != "keep" {
				t.Fatalf("existing build was not preserved: %q, %v", got, rerr)
			}
		})
	}

	// Missing archive must not wipe the existing build either.
	if err := InstallGradleTemplate(filepath.Join(dir, "missing.zip"), project, "4.8.stable"); err == nil {
		t.Fatal("missing archive succeeded")
	}
	if got, err := os.ReadFile(keep); err != nil || string(got) != "keep" {
		t.Fatalf("existing build wiped on missing archive: %q, %v", got, err)
	}

	// Directory entries marked by mode without a trailing slash, trailing
	// backslash, and root "." entries extract as directories.
	good := filepath.Join(dir, "dirs.zip")
	writeZipHeaders(t, good, []testZipEntry{
		{".", fs.ModeDir | 0o755, ""},
		{"libs", fs.ModeDir | 0o755, ""},
		{"libs/app.txt", 0o644, "ok"},
		{`res\`, 0, ""},
		{`res\icon.png`, 0o644, "png"},
		{"gradlew", 0o644, "#!/bin/sh\n"},
	})
	if err := InstallGradleTemplate(good, project, "4.8.stable"); err != nil {
		t.Fatalf("InstallGradleTemplate failed: %v", err)
	}
	for _, rel := range []string{"libs", "res"} {
		fi, err := os.Lstat(filepath.Join(project, "android", "build", rel))
		if err != nil || !fi.IsDir() {
			t.Errorf("%s: fi=%v, err=%v; want dir", rel, fi, err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(project, "android", "build", "libs", "app.txt")); err != nil || string(got) != "ok" {
		t.Errorf("libs/app.txt = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(project, "android", "build", "res", "icon.png")); err != nil || string(got) != "png" {
		t.Errorf("res/icon.png = %q, %v", got, err)
	}
	if fi, err := os.Stat(filepath.Join(project, "android", "build", "gradlew")); err != nil || fi.Mode()&0o100 == 0 {
		t.Errorf("gradlew: %v, %v", fi, err)
	}
}
