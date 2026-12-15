package analyze

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestCompatibilityClasses(t *testing.T) {
	db := ClassDB{"Node3D": {}, "FastNoiseLite": {}, "NoiseTexture2D": {}, "Button": {}}
	src := moduleFS(map[string]string{
		"scene/register_scene_types.cpp": `#ifndef DISABLE_DEPRECATED
	ClassDB::add_compatibility_class("Spatial", "Node3D");
	ClassDB::add_compatibility_class( "OpenSimplexNoise" , "FastNoiseLite" );
	ClassDB::add_compatibility_class("ClippedCamera", "ClippedCamera3D"); // gone in 4.8
#endif`,
		"core/object/class_db.cpp":           "void ClassDB::add_compatibility_class(const StringName &p_class, const StringName &p_fallback) {",
		"modules/noise/register_types.cpp":   `ClassDB::add_compatibility_class("NoiseTexture", "NoiseTexture2D");`,
		"modules/noise/editor/plugin.cpp":    `ClassDB::add_compatibility_class("EditorOnly", "Button");`,
		"editor/register_editor_types.cpp":   `ClassDB::add_compatibility_class("EditorOnly", "Button");`,
		"tests/core/test_class_db.h":         `ClassDB::add_compatibility_class("TestOnly", "Button");`,
		"thirdparty/x/x.cpp":                 `ClassDB::add_compatibility_class("Vendored", "Button");`,
		"scene/gui/register.py":              `ClassDB::add_compatibility_class("NotCpp", "Button");`,
		"platform/macos/display_server.mm":   `ClassDB::add_compatibility_class("ToolButton", "Button");`,
		"servers/rendering/rendering_x.h":    `ClassDB::add_compatibility_class("Spatial", "Node3D");`,
		"scene/resources/not_a_literal.cpp":  `ClassDB::add_compatibility_class(name, "Button");`,
		"modules/noise/doc_classes/noise.md": `ClassDB::add_compatibility_class("Doc", "Button");`,
	})
	got, err := CompatibilityClasses(src, db)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"Spatial": "Node3D", "OpenSimplexNoise": "FastNoiseLite", "NoiseTexture": "NoiseTexture2D", "ToolButton": "Button"}
	if !maps.Equal(got, want) {
		t.Errorf("CompatibilityClasses = %v, want %v", got, want)
	}
	data, err := MarshalCompatibilityClasses(got)
	if err != nil {
		t.Fatal(err)
	}
	wantText := "{\n \"NoiseTexture\": \"NoiseTexture2D\",\n \"OpenSimplexNoise\": \"FastNoiseLite\",\n \"Spatial\": \"Node3D\",\n \"ToolButton\": \"Button\"\n}\n"
	if string(data) != wantText {
		t.Errorf("MarshalCompatibilityClasses = %s", data)
	}

	src["scene/two.cpp"] = moduleFS(map[string]string{"x": `ClassDB::add_compatibility_class("Spatial", "Button");`})["x"]
	if _, err := CompatibilityClasses(src, db); err == nil || !strings.Contains(err.Error(), "both") {
		t.Errorf("an old name mapped twice: %v", err)
	}
}

// An old class name keeps the class the runtime gives it where the runtime
// instantiates it, and only there.
func TestClassSourcesCompat(t *testing.T) {
	classes := Classes{
		Is: func(n string) bool {
			return slices.Contains([]string{"Viewport", "SubViewport", "Node3D", "Camera3D", "Button", "FastNoiseLite", "Marker2D", "Label"}, n)
		},
		Compat: map[string]string{"Viewport": "SubViewport", "Spatial": "Node3D", "Camera": "Camera3D", "ToolButton": "Button",
			"OpenSimplexNoise": "FastNoiseLite", "Position2D": "Marker2D"},
	}
	project := fstest.MapFS{
		"old.tscn":  {Data: []byte("[gd_scene format=3]\n\n[node name=\"Root\" type=\"Spatial\"]\n\n[node name=\"Label\" type=\"Viewport\" parent=\".\"]\n")},
		"a.gd":      {Data: []byte("extends Node\n\nvar target: Viewport\nvar camera: Camera\n")},
		"b.gd":      {Data: []byte("func make():\n\treturn [ClassDB.instantiate('ToolButton'), ClassDB.instantiate(&\"Position2D\")]\n")},
		"noise.res": {Data: []byte("RSRC\x00\x00OpenSimplexNoise\x00")},
	}
	got, err := ClassSources(project, classes, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Source{
		"PackedScene": {"old.tscn", 0},
		"GDScript":    {"a.gd", 0},
		"Spatial":     {"old.tscn", 3},
		"Node3D":      {"old.tscn", 3},
		// A declared type is instantiated: Viewport is abstract, so the
		// runtime makes a SubViewport. A node's name is not a type.
		"Viewport":    {"a.gd", 3}, // the first in path order
		"SubViewport": {"old.tscn", 5},
		// A script that names Camera can't be compiled by 4.x, but the name
		// may be a string the scan can't tell apart, so it counts.
		"Camera":   {"a.gd", 4},
		"Camera3D": {"a.gd", 4},
		// Strings in scripts: ClassDB.instantiate resolves old names.
		"ToolButton": {"b.gd", 2},
		"Button":     {"b.gd", 2},
		"Position2D": {"b.gd", 2},
		"Marker2D":   {"b.gd", 2},
		// A binary resource.
		"OpenSimplexNoise": {"noise.res", 0},
		"FastNoiseLite":    {"noise.res", 0},
	}
	if !maps.Equal(got, want) {
		t.Errorf("ClassSources = %v\nwant %v", got, want)
	}

	// var target: Viewport alone is a type hint: no SubViewport.
	delete(project, "old.tscn")
	if got, err = ClassSources(project, classes, nil); err != nil || got["Viewport"] != (Source{"a.gd", 3}) {
		t.Fatalf("ClassSources = %v, %v", got, err)
	}
	if _, ok := got["SubViewport"]; ok {
		t.Errorf("a Viewport type hint keeps SubViewport: %v", got)
	}
	project["c.gd"] = &fstest.MapFile{Data: []byte(`var v = ClassDB.instantiate("Viewport")`)}
	if got, _ = ClassSources(project, classes, nil); got["SubViewport"] != (Source{"c.gd", 1}) {
		t.Errorf(`instantiate("Viewport"): %v`, got)
	}
}

// testdata/compat names Godot 3 classes in a scene and a script, as a
// project carried over from 3.x by hand may. Godot 4.8 makes the 4.x class
// for each (TestCompatMatchesGodot checks), and the profile keeps them.
func TestAnalyzeCompat(t *testing.T) {
	got, err := Analyze(os.DirFS(filepath.Join("testdata", "compat")), "4.8", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range compatFixtureClasses {
		if slices.Contains(got.DisabledClasses, c) || !slices.Contains(got.UsedClasses, c) {
			t.Errorf("%s: used %v, disabled %v", c, slices.Contains(got.UsedClasses, c), slices.Contains(got.DisabledClasses, c))
		}
	}
	if !got.Modules["noise"].Keep || got.BuildOptions["disable_3d"] {
		t.Errorf("noise module %+v, disable_3d %v", got.Modules["noise"], got.BuildOptions["disable_3d"])
	}
}

// compatFixtureClasses are the classes Godot 4.8 makes for testdata/compat,
// as testdata/compat_probe.gd prints them.
var compatFixtureClasses = []string{"Button", "Camera3D", "FastNoiseLite", "GDScript", "Marker2D", "Node3D", "NoiseTexture2D", "PointLight2D", "Sprite2D", "SubViewport"}

// TestCompatMatchesGodot runs the fixture with a Godot 4.8 editor, named by
// GDSLIM_GODOT, and checks that it makes exactly compatFixtureClasses.
func TestCompatMatchesGodot(t *testing.T) {
	godot := os.Getenv("GDSLIM_GODOT")
	if godot == "" {
		t.Skip("set GDSLIM_GODOT to a Godot 4.8 editor to run the fixture")
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "compat"))); err != nil {
		t.Fatal(err)
	}
	probe, err := os.ReadFile(filepath.Join("testdata", "compat_probe.gd"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "probe.gd"), probe, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, _ := exec.CommandContext(ctx, godot, "--headless", "--path", dir, "--script", "res://probe.gd").CombinedOutput()
	_, list, ok := strings.Cut(string(out), "GDSLIM_CLASSES ")
	list, _, _ = strings.Cut(list, "\n")
	var classes []string
	if !ok || json.Unmarshal([]byte(list), &classes) != nil {
		t.Fatalf("the probe printed no classes:\n%s", out)
	}
	if !slices.Equal(classes, compatFixtureClasses) {
		t.Errorf("Godot made %q, want %q", classes, compatFixtureClasses)
	}
}

func FuzzCompatibilityClasses(f *testing.F) {
	f.Add(`ClassDB::add_compatibility_class("Spatial", "Node3D");`, `ClassDB::add_compatibility_class("Spatial","Button")`)
	f.Add(`ClassDB::add_compatibility_class( "A" ,"Gone" )`, "")
	db := ClassDB{"Node3D": {}, "Button": {}}
	f.Fuzz(func(t *testing.T, a, b string) {
		src := moduleFS(map[string]string{"scene/a.cpp": a, "modules/x/b.h": b})
		got, err := CompatibilityClasses(src, db)
		if err != nil {
			if !strings.Contains(err.Error(), "both") {
				t.Fatal(err)
			}
			return
		}
		for old, now := range got {
			if _, ok := db[now]; !ok {
				t.Fatalf("%s -> %s, not a class", old, now)
			}
			call := `"` + old + `"`
			if !strings.Contains(a+b, call) || !strings.Contains(a+b, `"`+now+`"`) {
				t.Fatalf("%s -> %s is not in the source", old, now)
			}
		}
	})
}
