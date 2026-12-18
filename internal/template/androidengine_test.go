package template

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestAndroidVariant(t *testing.T) {
	v := AndroidVariant()
	if got := strings.Join(v.SConsArgs(), " "); got != "platform=android arch=arm64 target=template_release swappy=no" {
		t.Errorf("SConsArgs = %s", got)
	}
	if v.BuiltFile() != "platform/android/java/lib/libs/release/arm64-v8a/libgodot_android.so" ||
		v.TemplateName() != "libgodot_android.arm64-v8a.release.so" || v.String() != "Android arm64-v8a, release" {
		t.Errorf("%s, %s, %s", v.BuiltFile(), v.TemplateName(), v)
	}
	if err := v.Check(); err != nil {
		t.Error(err)
	}
	for _, bad := range []Variant{
		{Platform: "ios"}, {Platform: Android}, {Platform: Android, Arch: "mips"}, {Platform: Android, Arch: "arm64"}, {Arch: "arm64-v8a"},
		{Platform: Android, Arch: AndroidABI, Debug: true}, {Platform: Android, Arch: AndroidABI, Threads: true},
	} {
		if bad.Check() == nil {
			t.Errorf("%+v passes Check", bad)
		}
	}
	// Every ABI Godot builds, each by its SCons name, into its own folder
	// and cache file.
	if got := AndroidABIs(); !slices.Equal(got, []string{"arm64-v8a", "armeabi-v7a", "x86_64", "x86"}) {
		t.Errorf("AndroidABIs = %v", got)
	}
	for abi, arch := range map[string]string{"arm64-v8a": "arm64", "armeabi-v7a": "arm32", "x86_64": "x86_64", "x86": "x86_32"} {
		o := AndroidVariantFor(abi)
		if err := o.Check(); err != nil {
			t.Errorf("%s: %v", abi, err)
		}
		if got := strings.Join(o.SConsArgs(), " "); got != "platform=android arch="+arch+" target=template_release swappy=no" {
			t.Errorf("%s: SConsArgs = %s", abi, got)
		}
		if o.BuiltFile() != "platform/android/java/lib/libs/release/"+abi+"/libgodot_android.so" || o.TemplateName() != "libgodot_android."+abi+".release.so" {
			t.Errorf("%s: %s, %s", abi, o.BuiltFile(), o.TemplateName())
		}
		if abi != AndroidABI && NewKey("4.8.stable", "", nil, Flags(Presets["safe"], o)).Hash() == NewKey("4.8.stable", "", nil, Flags(Presets["safe"], v)).Hash() {
			t.Errorf("%s has arm64-v8a's cache key", abi)
		}
	}
	for _, web := range []Variant{{}, {Threads: true}, {Debug: true}} {
		if err := web.Check(); err != nil {
			t.Errorf("%+v: %v", web, err)
		}
	}
	// An Android key is its own, names the NDK, and a Web key encodes as
	// it did before Android.
	flags := Flags(Presets["safe"], v)
	k := NewKey("4.8.stable", "", nil, flags)
	k.NDK, k.Variant = "29.0.1", v
	data, _ := json.Marshal(k)
	if !strings.Contains(string(data), `"ndk":"29.0.1"`) || !strings.Contains(string(data), `"variant":{"platform":"android","arch":"arm64-v8a","threads":false,"debug":false}`) {
		t.Errorf("an Android key encodes as %s", data)
	}
	other := k
	other.NDK = "30.0.0"
	if other.Hash() == k.Hash() {
		t.Error("another NDK keeps the key")
	}
	web := NewKey("4.8.stable", "6.0.12", []byte("x"), Flags(Presets["safe"], Variant{Threads: true}))
	web.Variant = Variant{Threads: true}
	if data, _ = json.Marshal(web); strings.Contains(string(data), "ndk") || strings.Contains(string(data), "platform\"") || strings.Contains(string(data), "arch") {
		t.Errorf("a Web key encodes as %s", data)
	}
}

func TestNDKVersion(t *testing.T) {
	detect := "def get_android_ndk_root(env):\n    return os.path.join(env[\"ANDROID_HOME\"], \"ndk\", get_ndk_version())\n\n\n" +
		"# This is kept in sync with the value in 'platform/android/java/app/config.gradle'.\ndef get_ndk_version():\n    return \"29.0.14206865\"\n\n\ndef get_min_target_api():\n    return 24\n"
	if v, err := NDKVersion([]byte(detect)); err != nil || v != "29.0.14206865" {
		t.Errorf("NDKVersion = %q, %v", v, err)
	}
	for _, bad := range []string{"", "def get_ndk_version():\n    return ndk\n", "get_ndk_version = \"1\""} {
		if v, err := NDKVersion([]byte(bad)); err == nil {
			t.Errorf("NDKVersion(%q) = %q", bad, v)
		}
	}
}

func FuzzNDKVersion(f *testing.F) {
	f.Add([]byte("def get_ndk_version():\n    return \"29.0.14206865\"\n"))
	f.Add([]byte("def get_ndk_version():\n    return \"\"\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		v, err := NDKVersion(data)
		// The version becomes a folder name under the SDK's ndk/.
		if err == nil && !regexp.MustCompile(`^[0-9][0-9.]*$`).MatchString(v) {
			t.Errorf("NDKVersion(%q) = %q", data, v)
		}
	})
}

// fakeAndroidToolchain is fakeToolchain for Android: a source tree that
// names an NDK, an SDK that has it, and a scons that needs ANDROID_HOME and
// writes the engine library where Godot's build moves it.
func fakeAndroidToolchain(t *testing.T) (Toolchain, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	root := t.TempDir()
	src := filepath.Join(root, "godot")
	sdk := filepath.Join(root, "sdk")
	args := filepath.Join(root, "scons-args")
	files := map[string]string{
		filepath.Join(src, "version.py"):                                               "major = 4\nminor = 8\npatch = 0\nstatus = \"stable\"\n",
		filepath.Join(src, "platform", "android", "detect.py"):                         "def get_ndk_version():\n    return \"29.0.1\"\n",
		filepath.Join(sdk, "ndk", "29.0.1", "toolchains", "llvm", "prebuilt", ".keep"): "",
		filepath.Join(root, "fake-scons"): `#!/bin/sh
[ "$1" = --version ] && exit 0
echo "$ANDROID_HOME $*" >>"$FAKE_LOG"
out=platform/android/java/lib/libs/release/arm64-v8a
mkdir -p $out && echo "engine $# args" >$out/libgodot_android.so
`,
	}
	for name, text := range files {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "FAKE_LOG=" + args, "ANDROID_HOME=/elsewhere"}
	return Toolchain{Platform: Android, AndroidSDK: sdk, GodotSrc: src, SCons: filepath.Join(root, "fake-scons"), Jobs: 2, Env: env, Log: &bytes.Buffer{}}, args
}

func TestAndroidEngineBuildsOnceThenCaches(t *testing.T) {
	tc, args := fakeAndroidToolchain(t)
	cache := t.TempDir()
	ctx := context.Background()
	v := AndroidVariant()
	r, err := Build(ctx, tc, cache, []byte(profile), Presets["safe"], v)
	if err != nil {
		t.Fatalf("%v\n%s", err, tc.Log)
	}
	if r.Cached || r.Key.NDK != "29.0.1" || r.Key.Emscripten != "" || filepath.Base(r.Template) != "libgodot_android.arm64-v8a.release.so" {
		t.Errorf("first build = %+v", r)
	}
	if data, err := os.ReadFile(r.Template); err != nil || !strings.HasPrefix(string(data), "engine ") {
		t.Errorf("engine = %q, %v", data, err)
	}
	logged, _ := os.ReadFile(args)
	// SCons gets the SDK asked for, whatever ANDROID_HOME was.
	want := regexp.MustCompile("^" + regexp.QuoteMeta(tc.AndroidSDK) + " platform=android arch=arm64 target=template_release swappy=no production=yes lto=full optimize=size_extra build_profile=" +
		regexp.QuoteMeta(filepath.Join(cache, "templates", r.Hash)) + `\.tmp-\d+/profile\.gdbuild -j2\n$`)
	if !want.Match(logged) {
		t.Errorf("scons ran with\n%s\nwant\n%s", logged, want)
	}
	// Another key links again: it never copies the library the build
	// before it left in the tree.
	base, err := BuildBaseline(ctx, tc, cache, Presets["safe"], v)
	if err != nil || base.Cached || base.Hash == r.Hash || !base.Key.Baseline() {
		t.Errorf("baseline = %+v, %v", base, err)
	}
	again, err := Build(ctx, tc, cache, []byte(profile), Presets["safe"], v)
	if err != nil || !again.Cached || again.SHA256 != r.SHA256 {
		t.Errorf("second call = %+v, %v", again, err)
	}
	if n := sconsRuns(t, args); n != 2 {
		t.Errorf("scons ran %d times", n)
	}
	// Lookup finds it without the toolchain, by its identity.
	id, err := tc.Identify(ctx)
	if err != nil || id.NDK != "29.0.1" || id.Emscripten != "" {
		t.Fatalf("identity = %+v, %v", id, err)
	}
	if found, err := Lookup(cache, id, []byte(profile), Presets["safe"], v); err != nil || found.Hash != r.Hash {
		t.Errorf("Lookup = %+v, %v", found, err)
	}
}

func TestAndroidToolchainExplainsWhatIsMissing(t *testing.T) {
	ctx := context.Background()
	v := AndroidVariant()
	tc, _ := fakeAndroidToolchain(t)
	noSDK := tc
	noSDK.AndroidSDK = ""
	if _, err := BuildBaseline(ctx, noSDK, t.TempDir(), Presets["safe"], v); err == nil || !strings.Contains(err.Error(), "-android-sdk") {
		t.Errorf("no SDK: %v", err)
	}
	noNDK := tc
	noNDK.AndroidSDK = t.TempDir()
	if _, err := BuildBaseline(ctx, noNDK, t.TempDir(), Presets["safe"], v); err == nil || !strings.Contains(err.Error(), `sdkmanager "ndk;29.0.1"`) {
		t.Errorf("no NDK: %v", err)
	}
	if err := os.Remove(filepath.Join(tc.GodotSrc, "platform", "android", "detect.py")); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildBaseline(ctx, tc, t.TempDir(), Presets["safe"], v); err == nil || !strings.Contains(err.Error(), "cannot build for Android") {
		t.Errorf("no detect.py: %v", err)
	}
	// Each toolchain builds its own platform's variants only.
	web, _ := fakeToolchain(t)
	if _, err := BuildBaseline(ctx, web, t.TempDir(), Presets["safe"], v); err == nil || !strings.Contains(err.Error(), "builds for web") {
		t.Errorf("web toolchain, Android variant: %v", err)
	}
	android, _ := fakeAndroidToolchain(t)
	if _, err := BuildBaseline(ctx, android, t.TempDir(), Presets["safe"], Variant{}); err == nil || !strings.Contains(err.Error(), "builds for android") {
		t.Errorf("Android toolchain, Web variant: %v", err)
	}
}
