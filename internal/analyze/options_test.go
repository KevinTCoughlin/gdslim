package analyze

import (
	"maps"
	"strings"
	"testing"
	"testing/fstest"
)

// toyOptions follows the shape of Godot's table: dependencies always refer
// to earlier options.
var toyOptions = BuildOptions{
	Options: []BuildOption{
		{ID: "disable_3d", DisableValue: true, Classes: []string{"Node3D"}},
		{ID: "disable_physics_3d", DisableValue: true, Classes: []string{"CollisionObject3D"}},
		{ID: "module_jolt_physics_enabled", Requires: []string{"disable_physics_3d"},
			Settings: map[string][]any{"physics/3d/physics_engine": {"Jolt Physics"}}},
		{ID: "accesskit"},
		{ID: "opengl3", Settings: map[string][]any{"rendering/renderer/rendering_method": {"gl_compatibility"}}},
		{ID: "module_text_server_fb_enabled", DisabledByDefault: true},
		{ID: "module_text_server_adv_enabled", Classes: []string{"CanvasItem"}},
		{ID: "module_msdfgen_enabled", ExplicitUse: true,
			Settings: map[string][]any{"gui/theme/default_font_multichannel_signed_distance_field": {true}}},
	},
	SettingDefaults: map[string]any{
		"physics/3d/physics_engine":                                 "DEFAULT",
		"rendering/renderer/rendering_method":                       "forward_plus",
		"gui/theme/default_font_multichannel_signed_distance_field": false,
	},
}

func TestDisabledBuildOptions(t *testing.T) {
	for _, tc := range []struct {
		name      string
		kept      []string
		settings  string
		buildDeps map[string]string
		want      map[string]bool
	}{
		{"UI only: 3D, physics and MSDF off; the advanced text server stays",
			[]string{"CanvasItem"}, "", nil,
			map[string]bool{"disable_3d": true, "disable_physics_3d": true,
				"module_jolt_physics_enabled": false, "module_msdfgen_enabled": false, "opengl3": false}},
		{"a kept class keeps its option",
			[]string{"CanvasItem", "Node3D", "CollisionObject3D"}, "", nil,
			map[string]bool{"module_jolt_physics_enabled": false, "module_msdfgen_enabled": false, "opengl3": false}},
		{"a setting keeps its option even when the option it requires is on",
			[]string{"CanvasItem", "CollisionObject3D"}, "[physics]\n3d/physics_engine=\"Jolt Physics\"\n", nil,
			map[string]bool{"disable_3d": true, "module_msdfgen_enabled": false, "opengl3": false}},
		{"an option is off when every option it requires is off, whatever the settings",
			[]string{"CanvasItem"}, "[physics]\n3d/physics_engine=\"Jolt Physics\"\n", nil,
			map[string]bool{"disable_3d": true, "disable_physics_3d": true,
				"module_jolt_physics_enabled": false, "module_msdfgen_enabled": false, "opengl3": false}},
		{"a setting keeps its option: opengl3 stays only when Compatibility is chosen",
			[]string{"CanvasItem"}, "[rendering]\nrenderer/rendering_method=\"gl_compatibility\"\n", nil,
			map[string]bool{"disable_3d": true, "disable_physics_3d": true,
				"module_jolt_physics_enabled": false, "module_msdfgen_enabled": false}},
		{"an explicit-use option stays when an imported file asks for it",
			[]string{"CanvasItem"}, "", map[string]string{"module_msdfgen_enabled": "font.ttf.import"},
			map[string]bool{"disable_3d": true, "disable_physics_3d": true, "module_jolt_physics_enabled": false, "opengl3": false}},
		{"an explicit-use option stays when a setting asks for it",
			[]string{"CanvasItem"}, "[gui]\ntheme/default_font_multichannel_signed_distance_field=true\n", nil,
			map[string]bool{"disable_3d": true, "disable_physics_3d": true, "module_jolt_physics_enabled": false, "opengl3": false}},
		{"no CanvasItem: the advanced text server goes and the fallback comes in",
			nil, "", nil,
			map[string]bool{"disable_3d": true, "disable_physics_3d": true, "module_jolt_physics_enabled": false,
				"module_text_server_adv_enabled": false, "module_text_server_fb_enabled": true,
				"module_msdfgen_enabled": false, "opengl3": false}},
	} {
		kept := map[string]bool{}
		for _, c := range tc.kept {
			kept[c] = true
		}
		got := toyOptions.Disabled(kept, ConfigValues([]byte(tc.settings)), tc.buildDeps)
		if !maps.Equal(got, tc.want) {
			t.Errorf("%s:\n got %v\nwant %v", tc.name, got, tc.want)
		}
	}
}

func TestBuildDependencies(t *testing.T) {
	msdf := "[remap]\nimporter=\"font_data_dynamic\"\ntype=\"FontFile\"\n[params]\nmultichannel_signed_distance_field=true\n"
	plain := "[remap]\nimporter=\"font_data_dynamic\"\n[params]\nmultichannel_signed_distance_field=false\n"
	for _, tc := range []struct {
		name    string
		project fstest.MapFS
		exclude []string
		want    map[string]string
	}{
		{"no fonts", fstest.MapFS{"icon.svg.import": {Data: []byte("[remap]\nimporter=\"texture\"\n")}}, nil, map[string]string{}},
		{"plain font", fstest.MapFS{"ui/font.ttf.import": {Data: []byte(plain)}}, nil, map[string]string{}},
		{"MSDF font", fstest.MapFS{"ui/font.ttf.import": {Data: []byte(msdf)}}, nil,
			map[string]string{"module_msdfgen_enabled": "ui/font.ttf.import"}},
		{"mixed-case MSDF font import", fstest.MapFS{"ui/font.ttf.IMPORT": {Data: []byte(msdf)}}, nil,
			map[string]string{"module_msdfgen_enabled": "ui/font.ttf.IMPORT"}},
		{"the first MSDF font in path order is named", fstest.MapFS{
			"ui/b.ttf.import": {Data: []byte(msdf)}, "ui/a.ttf.import": {Data: []byte(msdf)}, "z.ttf.import": {Data: []byte(msdf)}}, nil,
			map[string]string{"module_msdfgen_enabled": "ui/a.ttf.import"}},
		{"MSDF setting under another importer", fstest.MapFS{"a.png.import": {Data: []byte(
			"[remap]\nimporter=\"texture\"\n[params]\nmultichannel_signed_distance_field=true\n")}}, nil, map[string]string{}},
		{"excluded font", fstest.MapFS{"tests/font.ttf.import": {Data: []byte(msdf)}}, []string{"tests/*"}, map[string]string{}},
		{"hidden folder", fstest.MapFS{".godot/font.ttf.import": {Data: []byte(msdf)}}, nil, map[string]string{}},
	} {
		excluded, err := ParseExcludes(tc.exclude...)
		if err != nil {
			t.Fatal(err)
		}
		got, err := BuildDependencies(tc.project, excluded)
		if err != nil || !maps.Equal(got, tc.want) {
			t.Errorf("%s: BuildDependencies = %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
}

func FuzzBuildDependencies(f *testing.F) {
	f.Add([]byte("[remap]\nimporter=\"font_data_dynamic\"\n[params]\nmultichannel_signed_distance_field=true\n"), []byte("[remap]\nimporter=\"texture\"\n"))
	f.Add([]byte("[remap]\nimporter=&\"font_data_dynamic\" ; x\n[params]\n# note\nmultichannel_signed_distance_field=true\n"), []byte("[params\n"))
	f.Add([]byte("[remap]\nimporter=\"font_data_dynamic\"\n[params]\nmultichannel_signed_distance_field=\"true\"\n"), []byte{})
	excluded, err := ParseExcludes("tests/*")
	if err != nil {
		f.Fatal(err)
	}
	deps := func(t *testing.T, project fstest.MapFS) map[string]string {
		got, err := BuildDependencies(project, excluded)
		if err != nil {
			t.Fatalf("BuildDependencies: %v", err)
		}
		return got
	}
	f.Fuzz(func(t *testing.T, a, b []byte) {
		gotA := deps(t, fstest.MapFS{"a.ttf.import": {Data: a}})
		gotB := deps(t, fstest.MapFS{"b.ttf.import": {Data: b}})
		// The only dependency is MSDF, asked for exactly when Godot's reader
		// (ConfigValues, checked against ConfigFile) finds a font imported as
		// MSDF. Keys can be quoted, escaped or broken by spaces, so the text
		// itself needn't spell either name.
		v := ConfigValues(a)
		msdf := settingValue(v["remap/importer"]) == "font_data_dynamic" &&
			settingValue(v["params/multichannel_signed_distance_field"]) == true
		if want := map[string]string{"module_msdfgen_enabled": "a.ttf.import"}; msdf && !maps.Equal(gotA, want) || !msdf && len(gotA) != 0 {
			t.Fatalf("%q asks for %v", a, gotA)
		}
		// Each file counts on its own: one that fails to parse doesn't hide
		// another's dependency. When both ask, the first in path order is named.
		both := deps(t, fstest.MapFS{"a.ttf.import": {Data: a}, "b.ttf.import": {Data: b}})
		union := maps.Clone(gotB)
		maps.Copy(union, gotA)
		if !maps.Equal(both, union) {
			t.Fatalf("together %v, apart %v and %v", both, gotA, gotB)
		}
		// The export leaves these out, and the editor doesn't scan them.
		if got := deps(t, fstest.MapFS{"tests/a.ttf.import": {Data: a}, ".hidden/a.ttf.import": {Data: a}}); len(got) != 0 {
			t.Fatalf("excluded and hidden files asked for %v", got)
		}
	})
}

// magic-square's rendering settings, from its project.godot.
const magicSquareRendering = `[rendering]

renderer/rendering_method.mobile="gl_compatibility"
textures/vram_compression/import_etc2_astc=true
anti_aliasing/quality/msaa_2d=2

# Intel Arc/Ultra GPU compatibility
# Vulkan fallback for broad compatibility
rendering_device/fallback_to_vulkan=true
rendering_device/fallback_to_opengl3=true
`

// testdata/magic-square-used.txt holds the 32 classes the scan finds in
// a copy of magic-square without its tests, GUT and .godot caches. For that
// copy, Godot 4.8's own "Detect from Project" (run headless through an editor
// plugin) chose exactly these 12 options. The spike set 14 by hand: it kept
// 2D, and swapped the advanced text server for the fallback one to save size,
// where the editor keeps the advanced server whenever CanvasItem is kept.
func TestDisabledBuildOptionsForMagicSquare(t *testing.T) {
	db, deps := loadGodot(t, "4.8")
	used := map[string]struct{}{}
	for name := range strings.FieldsSeq(string(readFile(t, "testdata/magic-square-used.txt"))) {
		used[name] = struct{}{}
	}
	options, err := loadBuildOptions("4.8")
	if err != nil {
		t.Fatal(err)
	}
	got := options.Disabled(KeptClasses(used, db, deps, Reach{}), ConfigValues([]byte(magicSquareRendering)), nil)
	want := map[string]bool{
		"disable_2d": true, "disable_3d": true, "disable_navigation_2d": true, "disable_navigation_3d": true,
		"disable_physics_2d": true, "disable_physics_3d": true, "disable_xr": true,
		"module_godot_physics_2d_enabled": false, "module_godot_physics_3d_enabled": false,
		"module_jolt_physics_enabled": false, "module_msdfgen_enabled": false, "module_openxr_enabled": false,
	}
	if !maps.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}
