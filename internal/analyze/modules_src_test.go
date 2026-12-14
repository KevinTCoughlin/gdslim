package analyze

import (
	"maps"
	"slices"
	"testing"
	"testing/fstest"
)

func moduleFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for p, text := range files {
		fsys[p] = &fstest.MapFile{Data: []byte(text)}
	}
	return fsys
}

// module adds the three files SCons needs to see a module.
func module(files map[string]string, name, config string) {
	files["modules/"+name+"/config.py"] = config
	files["modules/"+name+"/SCsub"] = ""
	files["modules/"+name+"/register_types.h"] = ""
}

func TestModuleTable(t *testing.T) {
	files := map[string]string{
		"modules/SCsub":                    "",
		"modules/register_module_types.h":  "",
		"modules/half/config.py":           "def can_build(env, platform):\n    return True\n",
		"modules/audio/audio_stream_x.h":   "class AudioStreamX : public AudioStream {\n\tGDCLASS(AudioStreamX, AudioStream);\n",
		"modules/audio/x_internal.h":       "GDCLASS( XInternal , RefCounted )\nGDSOFTCLASS(XSoft, RefCounted)",
		"modules/audio/editor/x_editor.h":  "GDCLASS(AudioStreamXEditorPlugin, EditorPlugin);",
		"modules/audio/tests/test_x.h":     "GDCLASS(AudioStreamXTest, AudioStreamX);",
		"modules/audio/doc_classes/x.xml":  "GDCLASS(Documented, Object)",
		"modules/audio/sub/audio_player.h": "GDCLASS(AudioPlayerX, Node)\nGDCLASS(AudioStreamX, AudioStream)",
		"modules/video/video.cpp":          "GDCLASS(VideoX, Resource)",
	}
	module(files, "audio", `def can_build(env, platform):
    env.module_add_dependencies("audio", ["codec"])
    env.module_add_dependencies("audio", ["net", "nowhere"], True)
    return True
`)
	module(files, "codec", "def can_build(env, platform):\n    return True\n\n\ndef is_enabled():\n    # Off unless asked for.\n    return False\n")
	module(files, "net", `def can_build(env, platform):
    if env.editor_build:
        env.module_add_dependencies("net", ["codec"], optional=True)
    env.module_add_dependencies("navigation", ["codec"], True)
    return True
`)
	module(files, "video", "def can_build(env, platform):\n    env.module_add_dependencies(\"video\", [\"audio\", \"codec\"], False)\n    return True\n")
	db := ClassDB{}
	for _, c := range []string{"AudioStreamX", "AudioPlayerX", "AudioStreamXEditorPlugin", "AudioStreamXTest", "Documented", "VideoX", "XInternal"} {
		db[c] = Class{Parent: "Object", Core: true}
	}
	got, err := ModuleTable(moduleFS(files), db)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Module{
		// Editor and test classes are left out, and so are classes not in the
		// class tree (XSoft); a class declared twice is listed once.
		"audio": {Classes: []string{"AudioPlayerX", "AudioStreamX", "XInternal"}, Requires: []string{"codec"}, Uses: []string{"net"}},
		"codec": {DisabledByDefault: true},
		// The call inside `if env.editor_build` counts: over-keeping is safe.
		"net":   {Uses: []string{"codec"}},
		"video": {Classes: []string{"VideoX"}, Requires: []string{"audio", "codec"}},
	}
	if !maps.EqualFunc(got, want, moduleEqual) {
		t.Errorf("ModuleTable =\n%v\nwant\n%v", got, want)
	}

	data, err := MarshalModuleTable(got)
	if err != nil {
		t.Fatal(err)
	}
	wantText := `{
 "audio": {"classes": ["AudioPlayerX", "AudioStreamX", "XInternal"], "requires": ["codec"], "uses": ["net"]},
 "codec": {"disabled_by_default": true},
 "net": {"uses": ["codec"]},
 "video": {"classes": ["VideoX"], "requires": ["audio", "codec"]}
}
`
	if string(data) != wantText {
		t.Errorf("MarshalModuleTable =\n%s\nwant\n%s", data, wantText)
	}
	back, err := LoadModuleTable(data)
	if err != nil || !maps.EqualFunc(back, got, moduleEqual) {
		t.Errorf("LoadModuleTable(MarshalModuleTable(t)) = %v, %v", back, err)
	}
}

func moduleEqual(a, b Module) bool {
	return slices.Equal(a.Classes, b.Classes) && slices.Equal(a.Requires, b.Requires) &&
		slices.Equal(a.Uses, b.Uses) && a.DisabledByDefault == b.DisabledByDefault
}

func TestModuleTableNoModulesFolder(t *testing.T) {
	if _, err := ModuleTable(fstest.MapFS{}, nil); err == nil {
		t.Error("ModuleTable of an empty tree did not fail")
	}
}

func FuzzModuleTable(f *testing.F) {
	f.Add("env.module_add_dependencies(\"a\", [\"b\"], True)\ndef is_enabled():\n    return False\n", "GDCLASS(A, Object)")
	f.Add("module_add_dependencies(\"a\",[\"a\"])", "GDCLASS(")
	f.Fuzz(func(t *testing.T, config, source string) {
		files := map[string]string{"modules/a/a.h": source}
		module(files, "a", config)
		module(files, "b", "")
		got, err := ModuleTable(moduleFS(files), ClassDB{"A": {}})
		if err != nil {
			t.Fatal(err)
		}
		for name, m := range got {
			for _, list := range [][]string{m.Classes, m.Requires, m.Uses} {
				if !slices.IsSorted(list) || len(slices.Compact(slices.Clone(list))) != len(list) {
					t.Errorf("%s: %q not sorted and unique", name, list)
				}
			}
			for _, d := range append(slices.Clone(m.Requires), m.Uses...) {
				if _, ok := got[d]; !ok {
					t.Errorf("%s depends on %q, not a module", name, d)
				}
			}
		}
		if _, err := LoadModuleTable(must(MarshalModuleTable(got))); err != nil {
			t.Errorf("table does not round-trip: %v", err)
		}
	})
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
