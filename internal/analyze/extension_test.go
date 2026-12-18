package analyze

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

const gdextension = `[configuration]

entry_symbol = "gdext_rust_init"
compatibility_minimum = 4.7

[libraries]

linux.debug.x86_64 = "res://target/debug/libgame.so"
android.debug.arm64 = "res://target/aarch64-linux-android/debug/libgame.so"
android.release.arm64 = "res://target/aarch64-linux-android/release/libgame.so"
android.release.x86_64 = "res://target/x86_64-linux-android/release/libgame.so"

[dependencies]

android.arm64 = {
"res://libs/libhelper.so": "",
"vendor/libother.so": ""
}
`

func TestLibraryClasses(t *testing.T) {
	names := []string{"AudioStreamPlayer", "Node", "Node2D", "Node3D", "Performance", "Sprite2D"}
	// Text stored end to end, as Rust stores it, between other bytes.
	lib := []byte("\x7fELF\x00\x01Node2DPerformanceset_stream\x00\xff_ZN5godot17AudioStreamPlayerE\x00N\x00ode3D")
	got := LibraryClasses(lib, names)
	if want := []string{"AudioStreamPlayer", "Node", "Node2D", "Performance"}; !slices.Equal(got, want) {
		t.Errorf("LibraryClasses = %v, want %v", got, want)
	}
	if got := LibraryClasses(nil, names); len(got) != 0 {
		t.Errorf("an empty library names %v", got)
	}
}

func extensionProject(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{
		"project.godot":    {Data: []byte("config_version=5\n\n[application]\n\nconfig/features=PackedStringArray(\"4.8\")\n")},
		"game.gdextension": {Data: []byte(gdextension)},
	}
	for name, text := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(text)}
	}
	return fsys
}

func TestProjectExtensionsReadsTheTargetsLibraryAndDependencies(t *testing.T) {
	fsys := extensionProject(map[string]string{
		"target/debug/libgame.so":                         "Node3D",
		"target/aarch64-linux-android/debug/libgame.so":   "Camera3D",
		"target/aarch64-linux-android/release/libgame.so": "\x00Sprite2D\x00",
		"libs/libhelper.so":                               "Timer",
		"vendor/libother.so":                              "Tween",
	})
	names := []string{"Camera3D", "GDExtension", "GDExtensionManager", "Node3D", "Sprite2D", "Timer", "Tween"}
	isClass := func(n string) bool { return slices.Contains(names, n) }
	uses, err := ProjectExtensions(fsys, nil, Target{Features: AndroidFeatures()}, isClass, names)
	if err != nil {
		t.Fatal(err)
	}
	if len(uses) != 1 || uses[0].File != "game.gdextension" ||
		!slices.Equal(uses[0].Libraries, []string{"target/aarch64-linux-android/release/libgame.so", "libs/libhelper.so", "vendor/libother.so"}) ||
		!slices.Equal(uses[0].Classes, []string{"GDExtension", "GDExtensionManager", "Sprite2D", "Timer", "Tween"}) {
		t.Errorf("uses = %+v", uses)
	}

	// No target: no library is read (the Web analysis).
	if uses, err := ProjectExtensions(fsys, nil, Target{}, isClass, names); err != nil || uses != nil {
		t.Errorf("without a target: %v, %v", uses, err)
	}
	// An excluded .gdextension is not exported, so not read.
	if uses, err := ProjectExtensions(fsys, Excludes{"*.gdextension"}, Target{Features: AndroidFeatures()}, isClass, names); err != nil || uses != nil {
		t.Errorf("excluded: %v, %v", uses, err)
	}
	// A target the file lists no library for is skipped, as the engine does.
	if uses, err := ProjectExtensions(fsys, nil, Target{Features: []string{"web", "wasm32", "release"}}, isClass, names); err != nil || uses != nil {
		t.Errorf("no library for the target: %v, %v", uses, err)
	}
}

func TestProjectExtensionsRefusesWhatItCannotRead(t *testing.T) {
	target := Target{Features: AndroidFeatures()}
	isClass := func(string) bool { return true }
	for name, tt := range map[string]struct {
		fsys fstest.MapFS
		want string
	}{
		"library not built": {extensionProject(nil), "build the extension for the target first"},
		"dependency missing": {extensionProject(map[string]string{
			"target/aarch64-linux-android/release/libgame.so": "x"}), "libs/libhelper.so"},
		"outside the project": {fstest.MapFS{
			"project.godot":    {Data: []byte("config_version=5\n")},
			"game.gdextension": {Data: []byte("[libraries]\n\nandroid.arm64 = \"res://../elsewhere/libgame.so\"\n")},
		}, "outside the project"},
		"absolute": {fstest.MapFS{
			"project.godot":    {Data: []byte("config_version=5\n")},
			"game.gdextension": {Data: []byte("[libraries]\n\nandroid.arm64 = \"/opt/libgame.so\"\n")},
		}, "outside the project"},
		"not a path": {fstest.MapFS{
			"project.godot":    {Data: []byte("config_version=5\n")},
			"game.gdextension": {Data: []byte("[libraries]\n\nandroid.arm64 = 3\n")},
		}, "cannot read as a path"},
	} {
		if _, err := ProjectExtensions(tt.fsys, nil, target, isClass, nil); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tt.want)
		}
	}
}

func TestBestTagged(t *testing.T) {
	values := map[string]string{
		"libraries/android":               `"a"`,
		"libraries/android.arm64":         `"b"`,
		"libraries/android.release.arm64": `"c"`,
		"libraries/android.debug.arm64":   `"d"`,
		"libraries/linux.release.x86_64":  `"e"`,
		"other/android.release.arm64.x":   `"f"`,
	}
	features := map[string]bool{"android": true, "arm64": true, "release": true}
	if got, ok := bestTagged(values, "libraries/", features); !ok || got != `"c"` {
		t.Errorf("bestTagged = %s, %v", got, ok)
	}
	if got, ok := bestTagged(values, "libraries/", map[string]bool{"android": true}); !ok || got != `"a"` {
		t.Errorf("bestTagged = %s, %v", got, ok)
	}
	if _, ok := bestTagged(values, "libraries/", map[string]bool{"web": true}); ok {
		t.Error("a library for web")
	}
}

// The analysis keeps what an extension's library names, and what those
// classes need: the build options and modules follow the kept classes.
func TestAnalyzeKeepsWhatAnExtensionNames(t *testing.T) {
	fsys := extensionProject(map[string]string{
		"target/aarch64-linux-android/release/libgame.so": "\x00MeshInstance3DAudioStreamOggVorbis\x00",
		"libs/libhelper.so":  "",
		"vendor/libother.so": "",
	})
	web, err := AnalyzeWith(fsys, "4.8", nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	android, err := AnalyzeWith(fsys, "4.8", nil, Options{Target: Target{Features: AndroidFeatures()}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"MeshInstance3D", "AudioStreamOggVorbis", "GDExtension"} {
		if slices.Contains(web.UsedClasses, c) {
			t.Errorf("without the library, %s is used", c)
		}
		if !slices.Contains(android.UsedClasses, c) || slices.Contains(android.DisabledClasses, c) {
			t.Errorf("with the library, %s is not kept", c)
		}
	}
	if slices.Contains(android.DisabledClasses, "Node3D") {
		t.Error("with the library, MeshInstance3D's ancestor Node3D is disabled")
	}
	if !web.BuildOptions["disable_3d"] || android.BuildOptions["disable_3d"] {
		t.Errorf("disable_3d: web %v, android %v", web.BuildOptions["disable_3d"], android.BuildOptions["disable_3d"])
	}
	if v, off := android.BuildOptions["module_vorbis_enabled"]; off && !v {
		t.Error("the vorbis module is off though the library names AudioStreamOggVorbis")
	}
	if len(android.Extensions) != 1 || len(web.Extensions) != 0 {
		t.Errorf("extensions: android %v, web %v", android.Extensions, web.Extensions)
	}
}

func FuzzLibraryClasses(f *testing.F) {
	f.Add([]byte("Node2DPerformance\x00Sprite2D"))
	f.Add([]byte{0x7f, 'E', 'L', 'F', 0, 0xff, 'N'})
	names := []string{"Node2D", "Performance", "Sprite2D", "Node"}
	f.Fuzz(func(t *testing.T, data []byte) {
		got := LibraryClasses(data, names)
		for _, name := range names {
			// Never fewer than the names stored whole.
			if strings.Contains(string(data), name) && !slices.Contains(got, name) {
				t.Errorf("%q holds %s, not found", data, name)
			}
		}
	})
}

func FuzzProjectExtensions(f *testing.F) {
	f.Add([]byte(gdextension))
	f.Add([]byte("[libraries]\nandroid = \"res://a.so\"\n[dependencies]\nandroid = {\"b.so\": \"\"}\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		fsys := fstest.MapFS{
			"project.godot":    {Data: []byte("config_version=5\n")},
			"game.gdextension": {Data: data},
			"a.so":             {Data: []byte("Node")},
		}
		// Must not panic, and must never read outside the project.
		_, _ = ProjectExtensions(fsys, nil, Target{Features: AndroidFeatures()}, func(string) bool { return true }, []string{"Node"})
	})
}

// Short names are kept for longer words (#17). A whole-word or whole-string
// rule would not be safe: this is how a Rust binding's library holds the
// names of classes a game uses, between method names and file names, with
// no terminator.
func TestLibraryClassesKeepsNamesStoredEndToEnd(t *testing.T) {
	names := []string{"Button", "IP", "InputEventJoypadButton", "InputEventScreenTouch", "Label", "Node2D", "Performance", "SceneTree", "Tree", "Viewport"}
	lib := []byte("\x00InputEventJoypadButtonInputEventScreenTouchLabelNode2DPerformanceset_text\x00" +
		"CompressedTexture2DSceneTreereport.json\x00+7% GRIPNoLaunch\x01\x02Viewportq=\x00")
	if got := LibraryClasses(lib, names); !slices.Equal(got, names) {
		t.Errorf("LibraryClasses = %v, want %v", got, names)
	}
}
