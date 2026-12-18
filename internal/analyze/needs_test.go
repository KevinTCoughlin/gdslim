package analyze

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/kevintcoughlin/gdslim/internal/godotdata"
)

var androidTarget = Options{Target: Target{Features: AndroidFeatures()}}

// noVulkanSettings name another driver wherever the editor's table reads
// one and turn the fallback off, so the editor's rules turn vulkan off,
// while the default rendering method (Mobile) keeps RenderingDevice.
const noVulkanSettings = `[rendering]

rendering_device/driver="d3d12"
rendering_device/driver.windows="d3d12"
rendering_device/driver.linuxbsd="d3d12"
rendering_device/driver.android="d3d12"
rendering_device/fallback_to_vulkan=false
`

func needsProject(settings, script, keep string) fstest.MapFS {
	project := fstest.MapFS{
		"project.godot": {Data: []byte("config_version=5\n\n[application]\n\nconfig/features=PackedStringArray(\"4.8\")\n\n" + settings)},
		"main.tscn":     {Data: []byte("[gd_scene format=3]\n\n[node name=\"Main\" type=\"Control\"]\n")},
	}
	if script != "" {
		project["main.gd"] = &fstest.MapFile{Data: []byte(script)}
	}
	if keep != "" {
		project[KeepFile] = &fstest.MapFile{Data: []byte(keep)}
	}
	return project
}

// Godot 4.8 does not compile for Android with RenderingDevice and without
// Vulkan (platform/android/display_server_android.cpp), and the editor's
// rules turn vulkan off for a project that names another driver
// everywhere. The Android profile keeps it; the Web one, which builds no
// RenderingDevice, is as the editor's rules leave it.
func TestAndroidProfileKeepsVulkanWithRenderingDevice(t *testing.T) {
	project := needsProject(noVulkanSettings, "", "")
	web, err := Analyze(project, "4.8", nil)
	if err != nil {
		t.Fatal(err)
	}
	if v, set := web.BuildOptions["vulkan"]; !set || v || len(web.Needed) != 0 {
		t.Errorf("Web: vulkan = %v (set: %v), needed %v; want vulkan=false as the editor's rules say", v, set, web.Needed)
	}
	android, err := AnalyzeWith(project, "4.8", nil, androidTarget)
	if err != nil {
		t.Fatal(err)
	}
	if _, set := android.BuildOptions["vulkan"]; set {
		t.Errorf("Android: the profile sets vulkan=%v with RenderingDevice in the build", android.BuildOptions["vulkan"])
	}
	if _, set := android.BuildOptions["rendering_device"]; set {
		t.Errorf("Android: the profile sets rendering_device: %v", android.BuildOptions)
	}
	if need := android.Needed["vulkan"]; need.With != "rendering_device" || need.Why == "" {
		t.Errorf("Android: needed = %+v", android.Needed)
	}
	var tip *Tip
	for i := range android.Tips {
		if android.Tips[i].Option == "vulkan" {
			tip = &android.Tips[i]
		}
	}
	if tip == nil || len(tip.KeptBy) != 1 || tip.KeptBy[0].Option != "rendering_device" || tip.KeptBy[0].Needs == "" {
		t.Errorf("Android: vulkan's tip = %+v", tip)
	}
	// Without RenderingDevice nothing needs Vulkan: both go.
	compat := needsProject(noVulkanSettings+"renderer/rendering_method=\"gl_compatibility\"\nrenderer/rendering_method.mobile=\"gl_compatibility\"\n", "", "")
	got, err := AnalyzeWith(compat, "4.8", nil, androidTarget)
	if err != nil {
		t.Fatal(err)
	}
	if got.BuildOptions["rendering_device"] || got.BuildOptions["vulkan"] || len(got.Needed) != 0 {
		t.Errorf("Compatibility on Android: options %v, needed %v", got.BuildOptions, got.Needed)
	}
	if _, set := got.BuildOptions["vulkan"]; !set {
		t.Errorf("Compatibility on Android: vulkan is not turned off: %v", got.BuildOptions)
	}
}

// Godot 4.8's csg module does not compile without 3D physics
// (modules/csg/csg_shape.cpp). A project that loads glTF at run time and
// names no physics class keeps the gltf module, which uses csg, while the
// editor's rules turn 3D physics off. The profile keeps 3D physics, and
// decides the physics modules again with it kept.
func TestProfileKeepsPhysics3DWithCSG(t *testing.T) {
	const viewer = "extends Node3D\n\nfunc _ready() -> void:\n\tadd_child(GLTFDocument.new().generate_scene(GLTFState.new()))\n"
	for _, tc := range []struct {
		name, script, keep string
		options            Options
	}{
		{"gltf uses csg, Web", viewer, "", Options{}},
		{"gltf uses csg, Android", viewer, "", androidTarget},
		{"the keep file lists csg", "extends Node3D\n", "module csg\n", Options{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AnalyzeWith(needsProject("", tc.script, tc.keep), "4.8", nil, tc.options)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Modules["csg"].Keep {
				t.Fatalf("csg is not kept: %+v", got.Modules["csg"])
			}
			for _, o := range []string{"disable_3d", "disable_physics_3d", "module_godot_physics_3d_enabled"} {
				if v, set := got.BuildOptions[o]; set {
					t.Errorf("the profile sets %s=%v with the csg module in the build", o, v)
				}
			}
			// Jolt is not the project's physics engine, so it still goes.
			if v, set := got.BuildOptions["module_jolt_physics_enabled"]; !set || v {
				t.Errorf("module_jolt_physics_enabled = %v (set: %v), want false", v, set)
			}
			if need := got.Needed["disable_physics_3d"]; need.With != "module_csg_enabled" {
				t.Errorf("needed = %+v", got.Needed)
			}
		})
	}
	// A 2D project builds no csg module (disable_3d), so nothing is needed.
	got, err := Analyze(needsProject("", "extends Control\n", ""), "4.8", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !got.BuildOptions["disable_physics_3d"] || len(got.Needed) != 0 {
		t.Errorf("2D project: options %v, needed %v", got.BuildOptions, got.Needed)
	}
}

// No profile analyze writes breaks a need, whatever the project names and
// sets: checked here on the profile itself, by what SCons builds from it,
// not by the code that applies the needs.
func TestNoProfileBreaksANeed(t *testing.T) {
	classes := []string{"Node3D", "GLTFDocument", "FBXDocument", "CSGBox3D", "PhysicsServer3D", "RenderingDevice"}
	settings := []string{
		"",
		noVulkanSettings,
		"[rendering]\n\nrenderer/rendering_method=\"gl_compatibility\"\nrenderer/rendering_method.mobile=\"gl_compatibility\"\n",
		noVulkanSettings + "renderer/rendering_method=\"gl_compatibility\"\nrenderer/rendering_method.mobile=\"gl_compatibility\"\n",
		"[physics]\n\n3d/physics_engine=\"Jolt Physics\"\n",
	}
	platforms, err := LoadPlatformModules(mustData(t, godotdata.PlatformModules))
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for mask := range 1 << len(classes) {
		script := "extends Node\n\nfunc _ready() -> void:\n"
		for i, c := range classes {
			if mask&(1<<i) != 0 {
				script += "\tprint(" + c + ")\n"
			}
		}
		for si, s := range settings {
			for _, keep := range []string{"", "module csg\n"} {
				for _, target := range []Options{{}, androidTarget} {
					platform := target.Target.Platform()
					name := fmt.Sprintf("classes %06b, settings %d, keep %q, %s", mask, si, keep, platform)
					got, err := AnalyzeWith(needsProject(s, script, keep), "4.8", nil, target)
					if err != nil {
						// The keep file may not list a module SCons won't build.
						if keep != "" && strings.Contains(err.Error(), "is not built with disable_3d") {
							continue
						}
						t.Fatalf("%s: %v", name, err)
					}
					checked++
					o := got.BuildOptions
					set := func(option string, value bool) bool {
						v, ok := o[option]
						return ok && v == value
					}
					// SConstruct: web has no RenderingDevice.
					rd := platform != PlatformWeb && !set("rendering_device", false)
					if platform == PlatformAndroid && rd && set("vulkan", false) {
						t.Errorf("%s: RenderingDevice without Vulkan: %v", name, o)
					}
					// modules/csg/config.py: built unless disable_3d.
					csg := slices.Contains(platforms[platform], "csg") && !set("module_csg_enabled", false) && !set("disable_3d", true)
					if csg && set("disable_physics_3d", true) {
						t.Errorf("%s: the csg module without 3D physics: %v", name, o)
					}
				}
			}
		}
	}
	if checked < 1000 {
		t.Errorf("only %d profiles checked", checked)
	}
}

func mustData(t *testing.T, read func(string) ([]byte, error)) []byte {
	t.Helper()
	data, err := read("4.8")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Every version's needs name real options, modules and platforms. With
// GODOT_SRC set to a source tree of the one version there is, each need's
// source line is checked too (as genmodules -src does).
func TestOptionNeedsFiles(t *testing.T) {
	for _, v := range godotdata.Versions() {
		data, err := godotdata.OptionNeeds(v)
		if err != nil {
			t.Fatal(err)
		}
		needs, err := LoadOptionNeeds(data)
		if err != nil {
			t.Fatalf("%s: %v", v, err)
		}
		options, err := loadBuildOptions(v)
		if err != nil {
			t.Fatal(err)
		}
		_, rules, err := loadModules(v, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := CheckOptionNeeds(needs, options, rules, nil); err != nil {
			t.Errorf("%s: %v", v, err)
		}
		if len(needs.Needs) == 0 {
			t.Errorf("%s: no needs", v)
		}
		if src := os.Getenv("GODOT_SRC"); src != "" && len(godotdata.Versions()) == 1 {
			if err := CheckOptionNeeds(needs, options, rules, os.DirFS(src)); err != nil {
				t.Errorf("%s against %s: %v", v, src, err)
			}
		}
	}
}

func TestCheckOptionNeeds(t *testing.T) {
	options := BuildOptions{Options: []BuildOption{{ID: "rendering_device"}, {ID: "vulkan"}}}
	rules := ModuleRules{Modules: map[string]ModuleRule{"csg": {}}, Leave: map[string]string{"openxr": "an option"}}
	src := fstest.MapFS{"a.cpp": {Data: []byte("void f() {\n\tfree_context();\n}\n")}}
	good := OptionNeed{With: "rendering_device", Option: "vulkan", Why: "w", Source: NeedSource{"a.cpp", "free_context();"}, Platforms: []string{PlatformAndroid}}
	change := func(f func(*OptionNeed)) OptionNeed {
		n := good
		f(&n)
		return n
	}
	for _, tc := range []struct {
		name string
		need OptionNeed
		want string
	}{
		{"good", good, ""},
		{"a module with a rule", change(func(n *OptionNeed) { n.With = "module_csg_enabled" }), ""},
		{"unknown option", change(func(n *OptionNeed) { n.Option = "vulkn" }), "is not a build option"},
		{"a module is not an option to keep", change(func(n *OptionNeed) { n.Option = "module_csg_enabled" }), "is not a build option"},
		{"unknown with", change(func(n *OptionNeed) { n.With = "module_nope_enabled" }), "neither a build option nor a module"},
		{"a module a build option decides", change(func(n *OptionNeed) { n.With = "module_openxr_enabled" }), "neither a build option nor a module"},
		{"unknown platform", change(func(n *OptionNeed) { n.Platforms = []string{"ios"} }), "unknown platform"},
		{"no why", change(func(n *OptionNeed) { n.Why = "" }), "needs a why"},
		{"no source", change(func(n *OptionNeed) { n.Source = NeedSource{} }), "needs a why"},
		{"file gone", change(func(n *OptionNeed) { n.Source.File = "b.cpp" }), "b.cpp"},
		{"text gone", change(func(n *OptionNeed) { n.Source.Text = "free_vulkan();" }), "no longer holds"},
	} {
		err := CheckOptionNeeds(OptionNeeds{Needs: []OptionNeed{tc.need}}, options, rules, src)
		if (err == nil) != (tc.want == "") || (err != nil && !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	if _, err := LoadOptionNeeds([]byte(`{"needs": [{"with": "a", "option": "b", "platform": "android"}]}`)); err == nil {
		t.Error("a misspelled field is accepted")
	}
}

// unmet reads a module as in the build only when DeriveModules keeps it:
// one SCons does not build for the platform, or with an option the
// profile sets, needs nothing.
func TestUnmet(t *testing.T) {
	options := BuildOptions{Options: []BuildOption{{ID: "disable_physics_3d", DisableValue: true}, {ID: "rendering_device"}, {ID: "vulkan"}}}
	needs := []OptionNeed{{With: "module_csg_enabled", Option: "disable_physics_3d"}, {With: "rendering_device", Option: "vulkan"}}
	for _, tc := range []struct {
		name    string
		off     map[string]bool
		modules map[string]ModuleChoice
		want    []string
	}{
		{"both in", map[string]bool{"disable_physics_3d": false, "rendering_device": false, "vulkan": false}, map[string]ModuleChoice{"csg": {Keep: true}}, nil},
		{"csg kept, physics off", map[string]bool{"disable_physics_3d": true, "rendering_device": false, "vulkan": false},
			map[string]ModuleChoice{"csg": {Keep: true}}, []string{"disable_physics_3d"}},
		{"csg not built", map[string]bool{"disable_physics_3d": true, "rendering_device": false, "vulkan": false},
			map[string]ModuleChoice{"csg": {Leave: true}}, nil},
		{"csg disabled", map[string]bool{"disable_physics_3d": true, "rendering_device": false, "vulkan": false},
			map[string]ModuleChoice{"csg": {}}, nil},
		{"RenderingDevice without Vulkan", map[string]bool{"disable_physics_3d": false, "rendering_device": false, "vulkan": true}, nil, []string{"vulkan"}},
		{"neither", map[string]bool{"disable_physics_3d": false, "rendering_device": true, "vulkan": true}, nil, nil},
	} {
		var got []string
		for _, need := range options.unmet(needs, tc.off, tc.modules) {
			got = append(got, need.Option)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: unmet = %q, want %q", tc.name, got, tc.want)
		}
	}
}
