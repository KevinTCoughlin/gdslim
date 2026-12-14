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
		buildDeps map[string]bool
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
			[]string{"CanvasItem"}, "", map[string]bool{"module_msdfgen_enabled": true},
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
		want    map[string]bool
	}{
		{"no fonts", fstest.MapFS{"icon.svg.import": {Data: []byte("[remap]\nimporter=\"texture\"\n")}}, nil, map[string]bool{}},
		{"plain font", fstest.MapFS{"ui/font.ttf.import": {Data: []byte(plain)}}, nil, map[string]bool{}},
		{"MSDF font", fstest.MapFS{"ui/font.ttf.import": {Data: []byte(msdf)}}, nil,
			map[string]bool{"module_msdfgen_enabled": true}},
		{"MSDF setting under another importer", fstest.MapFS{"a.png.import": {Data: []byte(
			"[remap]\nimporter=\"texture\"\n[params]\nmultichannel_signed_distance_field=true\n")}}, nil, map[string]bool{}},
		{"excluded font", fstest.MapFS{"tests/font.ttf.import": {Data: []byte(msdf)}}, []string{"tests/.*"}, map[string]bool{}},
		{"hidden folder", fstest.MapFS{".godot/font.ttf.import": {Data: []byte(msdf)}}, nil, map[string]bool{}},
	} {
		excluded, err := CompileExcludes(tc.exclude)
		if err != nil {
			t.Fatal(err)
		}
		got, err := BuildDependencies(tc.project, excluded)
		if err != nil || !maps.Equal(got, tc.want) {
			t.Errorf("%s: BuildDependencies = %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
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

// testdata/magic-square-clean-used.txt holds the 32 classes the scan finds in
// a copy of magic-square without its tests, GUT and .godot caches. For that
// copy, Godot 4.8's own "Detect from Project" (run headless through an editor
// plugin) chose exactly these 12 options. The spike set 14 by hand: it kept
// 2D, and swapped the advanced text server for the fallback one to save size,
// where the editor keeps the advanced server whenever CanvasItem is kept.
func TestDisabledBuildOptionsForMagicSquare(t *testing.T) {
	db, deps := loadGodot(t, "4.8")
	used := map[string]struct{}{}
	for _, name := range strings.Fields(string(readFile(t, "testdata/magic-square-clean-used.txt"))) {
		used[name] = struct{}{}
	}
	options, err := loadBuildOptions("4.8")
	if err != nil {
		t.Fatal(err)
	}
	got := options.Disabled(KeptClasses(used, db, deps), ConfigValues([]byte(magicSquareRendering)), nil)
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
