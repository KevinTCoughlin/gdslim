package analyze

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"
)

func TestParseKeepList(t *testing.T) {
	isClass := func(n string) bool { return n == "Sprite2D" || n == "Spatial" }
	isModule := func(n string) bool { return n == "jpg" }
	tests := []struct {
		name, in string
		want     KeepList
		err      string
	}{
		{"empty", "", KeepList{}, ""},
		{"entries", "# what the game makes by name\n\nSprite2D\n  module   jpg  # downloads\r\nSpatial\t# old name\n",
			KeepList{Classes: []KeepEntry{{"Sprite2D", 3}, {"Spatial", 5}}, Modules: []KeepEntry{{"jpg", 4}}}, ""},
		{"unknown class", "Sprite2D\nSprite\n", KeepList{}, `gdslim.keep:2: "Sprite" is not an engine class`},
		{"unknown module", "module png\n", KeepList{}, `gdslim.keep:1: "png" is not an engine module`},
		{"module without name", "module\n", KeepList{}, `"module" is not an engine class`},
		{"two classes on a line", "Sprite2D Spatial\n", KeepList{}, `gdslim.keep:1: want a class name or "module <name>"`},
		{"comma list", "Sprite2D, Spatial\n", KeepList{}, `want a class name`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseKeepList([]byte(tc.in), isClass, isModule)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Errorf("error %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || !slices.Equal(got.Classes, tc.want.Classes) || !slices.Equal(got.Modules, tc.want.Modules) {
				t.Errorf("ParseKeepList = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func FuzzParseKeepList(f *testing.F) {
	for _, s := range []string{"Sprite2D\nmodule jpg # x\n", "\xff module\tjpg", "#\n\n  Spatial  \r\n"} {
		f.Add([]byte(s))
	}
	isClass := func(n string) bool { return n == "Sprite2D" || n == "Spatial" }
	isModule := func(n string) bool { return n == "jpg" }
	f.Fuzz(func(t *testing.T, data []byte) {
		list, err := ParseKeepList(data, isClass, isModule)
		if err != nil {
			if !strings.HasPrefix(err.Error(), KeepFile+":") {
				t.Fatalf("error without a line: %v", err)
			}
			return
		}
		lines := strings.Split(decodeLossy(data), "\n")
		for _, e := range append(slices.Clone(list.Classes), list.Modules...) {
			if e.Line < 1 || e.Line > len(lines) || !strings.Contains(lines[e.Line-1], e.Name) {
				t.Fatalf("%+v is not on its line of %q", e, data)
			}
		}
		for _, e := range list.Classes {
			if !isClass(e.Name) {
				t.Fatalf("kept %q, not a class", e.Name)
			}
		}
		for _, e := range list.Modules {
			if !isModule(e.Name) {
				t.Fatalf("kept module %q", e.Name)
			}
		}
	})
}

// A project lists in gdslim.keep what it makes from names it builds at run
// time; the profile keeps them, and the modules it lists.
func TestAnalyzeKeepFile(t *testing.T) {
	project := func(keep string) fstest.MapFS {
		return fstest.MapFS{
			"project.godot": {Data: []byte("config/features=PackedStringArray(\"4.8\")\n[rendering]\nrenderer/rendering_method=\"gl_compatibility\"\n")},
			"main.tscn":     {Data: []byte(`[node name="Main" type="Node2D"]`)},
			// The class comes from level data the scan can't read.
			"spawn.gd":    {Data: []byte("extends Node2D\n\nfunc spawn(kind: String) -> Node:\n\treturn ClassDB.instantiate(kind)\n")},
			"gdslim.keep": {Data: []byte(keep)},
		}
	}
	without, err := Analyze(project(""), "4.8", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(without.DisabledClasses, "Sprite2D") || without.Modules["jpg"].Keep {
		t.Fatalf("the fixture already keeps Sprite2D or jpg: %+v", without)
	}
	got, err := Analyze(project("# Spawned by name from level data.\nSprite2D\nmodule jpg  # downloads\n"), "4.8", nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(got.DisabledClasses, "Sprite2D") || !slices.Contains(got.UsedClasses, "Sprite2D") {
		t.Errorf("Sprite2D is not kept: used %q", got.UsedClasses)
	}
	if c := got.Modules["jpg"]; !c.Keep || c.Why != "listed in gdslim.keep:3" {
		t.Errorf("jpg = %+v", c)
	}
	if v, ok := got.BuildOptions["module_jpg_enabled"]; ok {
		t.Errorf("module_jpg_enabled = %v", v)
	}
	// Nothing else moves.
	delete(got.Modules, "jpg")
	delete(without.Modules, "jpg")
	if !maps.Equal(got.Modules, without.Modules) {
		t.Errorf("modules changed beyond jpg")
	}

	// An old name keeps the class it stands for.
	if got, err = Analyze(project("Spatial\n"), "4.8", nil); err != nil || !slices.Contains(got.UsedClasses, "Node3D") || got.BuildOptions["disable_3d"] {
		t.Errorf("Spatial: %v, used %q, options %v", err, got.UsedClasses, got.BuildOptions)
	}

	for _, tc := range []struct{ keep, want string }{
		{"Sprit2D\n", `gdslim.keep:1: "Sprit2D" is not an engine class`},
		{"module text_server_adv\n", "gdslim.keep:1: gdslim leaves module text_server_adv alone"},
		{"\nmodule csg\n", "gdslim.keep:2: module csg is not built with disable_3d, which the profile sets"},
	} {
		if _, err := Analyze(project(tc.keep), "4.8", nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("keep %q: %v, want %q", tc.keep, err, tc.want)
		}
	}
}

// A built-in script, saved inside a scene, is read as a script; its classes
// point at their line of the scene.
func TestClassSourcesBuiltinScripts(t *testing.T) {
	classes := Classes{Is: func(n string) bool { return n == "Timer" || n == "Label" || n == "Node" }}
	scene := "[gd_scene format=3]\n\n[sub_resource type=\"GDScript\" id=\"s\"]\nscript/source = \"extends Node\n\n" +
		"func _ready():\n\tadd_child(Timer.new())\n\tprint(\\\"a \\\\\\\" Label\\\")\n\"\n\n[node name=\"Main\" type=\"Node\"]\nscript = SubResource(\"s\")\n"
	project := fstest.MapFS{
		"main.tscn": {Data: []byte(scene)},
		// A resource can hold one too; an unclosed one is not read.
		"r.tres": {Data: []byte("[gd_resource type=\"GDScript\"]\n[resource]\nscript/source = \"extends Label\"\nscript/source = \"Timer")},
	}
	got, err := ClassSources(project, classes, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Source{
		"PackedScene": {"main.tscn", 0},
		"GDScript":    {"main.tscn", 3},
		"Node":        {"main.tscn", 4},
		"Timer":       {"main.tscn", 7},
		"Label":       {"main.tscn", 8},
	}
	if !maps.Equal(got, want) {
		t.Errorf("ClassSources = %v\nwant %v", got, want)
	}
}

func FuzzBuiltinScripts(f *testing.F) {
	f.Add("script/source = \"extends Node\\n\\\"Timer\\\"\"\nscript/source = \"\\u0041\"")
	f.Add("script/source=\"\xff\"\n")
	f.Fuzz(func(t *testing.T, text string) {
		for _, b := range builtinScripts(text) {
			if len(b.at) != len(b.source) {
				t.Fatalf("%d offsets for %d bytes", len(b.at), len(b.source))
			}
			for i, at := range b.at {
				if at < 0 || at >= len(text) || i > 0 && at < b.at[i-1] {
					t.Fatalf("offset %d of %v", i, b.at)
				}
				// A byte that isn't escaped is the byte of the file, but
				// in invalid UTF-8, which Godot reads as U+FFFD.
				if text[at] != '\\' && text[at] != b.source[i] && (utf8.ValidString(text) || text[at] < utf8.RuneSelf) {
					t.Fatalf("byte %d is %q, the file's %q", i, b.source[i], text[at])
				}
			}
		}
	})
}

// Classes a script names only in a string, to make at run time, are kept
// like any other name in a script; a resource loaded by a string path is
// read like every file of the project, whether or not anything refers to it.
func TestAnalyzeClassesNamedAtRunTime(t *testing.T) {
	project := fstest.MapFS{
		"project.godot": {Data: []byte("config/features=PackedStringArray(\"4.8\")\n")},
		"main.tscn":     {Data: []byte(`[node name="Main" type="Node"]`)},
		"spawn.gd": {Data: []byte("extends Node\n\nfunc _ready() -> void:\n" +
			"\tif ClassDB.class_exists(\"Timer\"):\n\t\tadd_child(ClassDB.instantiate(&'Sprite2D'))\n" +
			"\tvar music = load(\"res://music/\" + \"theme.ogg\")\n")},
		// Referred to by nothing but the string above.
		"music/theme.ogg":        {Data: []byte("OggS")},
		"music/theme.ogg.import": {Data: []byte("[remap]\nimporter=\"oggvorbisstr\"\ntype=\"AudioStreamOggVorbis\"\n")},
	}
	got, err := Analyze(project, "4.8", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"Timer", "Sprite2D", "AudioStreamOggVorbis", "OggPacketSequence"} {
		if !slices.Contains(got.UsedClasses, c) || slices.Contains(got.DisabledClasses, c) {
			t.Errorf("%s is not kept: used %q", c, got.UsedClasses)
		}
	}
	if !got.Modules["vorbis"].Keep {
		t.Errorf("vorbis = %+v", got.Modules["vorbis"])
	}
}
