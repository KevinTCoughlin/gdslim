package main

import (
	"archive/zip"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
)

func TestPlanForGodot48(t *testing.T) {
	items, skip, err := plan("4.8", platforms[analyze.PlatformWeb])
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]item{}
	measured := map[string]bool{}
	for _, it := range items {
		if _, dup := byName[it.name]; dup {
			t.Errorf("%s is planned twice", it.name)
		}
		byName[it.name] = it
		for _, id := range it.ids {
			if measured[id] || skip[id] != "" {
				t.Errorf("%s is measured twice, or measured and skipped", id)
			}
			measured[id] = true
			if _, ok := it.options[id]; !ok {
				t.Errorf("%s: the profile doesn't set %s", it.name, id)
			}
		}
	}
	// One option off a build: disable_* by true, the rest by false.
	if it := byName["disable_3d"]; !maps.Equal(it.options, map[string]bool{"disable_3d": true}) || it.with != nil {
		t.Errorf("disable_3d: %+v", it)
	}
	// The csg module doesn't compile without 3D physics, so it goes too.
	if it := byName["disable_physics_3d"]; !maps.Equal(it.options, map[string]bool{"disable_physics_3d": true, "module_csg_enabled": false}) ||
		!maps.Equal(it.with, map[string]bool{"module_csg_enabled": false}) {
		t.Errorf("disable_physics_3d: %+v", it)
	}
	if it := byName["module_jolt_physics_enabled"]; !maps.Equal(it.options, map[string]bool{"module_jolt_physics_enabled": false}) {
		t.Errorf("module_jolt_physics_enabled: %+v", it)
	}
	// The class group's option, which the editor's table doesn't have.
	if it := byName["disable_advanced_gui"]; !maps.Equal(it.options, map[string]bool{"disable_advanced_gui": true}) {
		t.Errorf("disable_advanced_gui: %+v", it)
	}
	// And the group as a profile leaves it for a project that names none
	// of its classes: FileDialog and PopupMenu inherit from Window, which
	// the editor always keeps, and FileDialog needs a Tree and an
	// OptionButton. The rest of the group is disabled, with what inherits
	// from it.
	keeping := byName["disable_advanced_gui+always"]
	if keeping.keptOf != "disable_advanced_gui" || len(keeping.options) != 0 || len(keeping.ids) != 0 ||
		!slices.Equal(keeping.kept, []string{"AcceptDialog", "ConfirmationDialog", "FileDialog", "OptionButton", "PopupMenu", "TextEdit", "Tree"}) {
		t.Errorf("disable_advanced_gui+always: %+v", keeping)
	}
	for _, class := range []string{"RichTextLabel", "CodeEdit", "SpinBox", "GraphEdit", "HSplitContainer"} {
		if !slices.Contains(keeping.classes, class) {
			t.Errorf("disable_advanced_gui+always doesn't disable %s", class)
		}
	}
	for _, class := range []string{"PopupMenu", "Tree", "LineEdit", "Button", "Window", "Control"} {
		if slices.Contains(keeping.classes, class) {
			t.Errorf("disable_advanced_gui+always disables %s", class)
		}
	}
	// The fallback text server replaces the advanced one, and has no build
	// of its own.
	if it := byName[textServerAdvanced]; !maps.Equal(it.options, map[string]bool{textServerAdvanced: false, textServerFallback: true}) ||
		!maps.Equal(it.with, map[string]bool{textServerFallback: true}) {
		t.Errorf("%s: %+v", textServerAdvanced, it)
	}
	if skip[textServerFallback] == "" || skip["opengl3"] == "" || measured[textServerFallback] || measured["opengl3"] {
		t.Errorf("skipped: %v", skip)
	}
	// What the Web platform never builds goes off in one build.
	absent := byName[webAbsentName]
	if !slices.Contains(absent.ids, "vulkan") || !slices.Contains(absent.ids, "wayland") || len(absent.ids) != len(webAbsent) || len(absent.options) != len(webAbsent) {
		t.Errorf("%s: %+v", webAbsentName, absent)
	}
	// A module takes the modules that require it out with it.
	if it := byName["module_ogg_enabled"]; !maps.Equal(it.with, map[string]bool{"module_vorbis_enabled": false, "module_theora_enabled": false}) {
		t.Errorf("module_ogg_enabled goes with %v", it.with)
	}
	if _, _, err := plan("3.0", platforms[analyze.PlatformWeb]); err == nil {
		t.Error("a plan for a version without data")
	}
}

func TestDependents(t *testing.T) {
	table := map[string]analyze.Module{
		"ogg":    {},
		"vorbis": {Requires: []string{"ogg"}},
		"music":  {Requires: []string{"vorbis"}},
		"off":    {Requires: []string{"ogg"}, DisabledByDefault: true},
		"gltf":   {Uses: []string{"ogg"}},
	}
	if got := dependents("ogg", table); !slices.Equal(got, []string{"music", "vorbis"}) {
		t.Errorf("dependents(ogg) = %v", got)
	}
	if got := dependents("music", table); len(got) != 0 {
		t.Errorf("dependents(music) = %v", got)
	}
}

func TestChoose(t *testing.T) {
	items := []item{{name: "a", ids: []string{"a"}}, {name: "pair", ids: []string{"b", "c"}}, {name: "d", ids: []string{"d"}}}
	items = append(items, item{name: "a+always", keptOf: "a", kept: []string{"K"}})
	table := analyze.Savings{Options: map[string]analyze.OptionSaving{"a": {}, "b": {}}}
	names := func(items []item) []string {
		var out []string
		for _, it := range items {
			out = append(out, it.name)
		}
		return out
	}
	// By default, what the table lacks: a pair with one entry is not done.
	if todo, err := choose(items, "", table); err != nil || !slices.Equal(names(todo), []string{"pair", "d", "a+always"}) {
		t.Errorf("choose = %v, %v", names(todo), err)
	}
	table.Options["a"] = analyze.OptionSaving{Keeping: []analyze.KeepingSaving{{Kept: []string{"K"}}}}
	if todo, err := choose(items, "", table); err != nil || !slices.Equal(names(todo), []string{"pair", "d"}) {
		t.Errorf("choose with the keeping build measured = %v, %v", names(todo), err)
	}
	if todo, err := choose(items, "d, a", table); err != nil || !slices.Equal(names(todo), []string{"d", "a"}) {
		t.Errorf("choose -only = %v, %v", names(todo), err)
	}
	if _, err := choose(items, "a,nope", table); err == nil {
		t.Error("no error for an unknown option")
	}
}

func TestMeasure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in brotli is a shell script")
	}
	dir := t.TempDir()
	// A stand-in for brotli that halves its input.
	tool := filepath.Join(dir, "brotli")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nn=$(wc -c)\nhead -c $((n / 2)) /dev/zero\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "web_nothreads_release.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for name, size := range map[string]int{"godot.wasm": 1000, "godot.js": 100} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(make([]byte, size)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	files, err := measure(t.Context(), path, tool)
	if err != nil {
		t.Fatal(err)
	}
	if got := total(files); got != (analyze.Size{Raw: 1100, Brotli: 550}) || len(files) != 2 || files["godot.wasm"].SHA256 == files["godot.js"].SHA256 {
		t.Errorf("measure = %+v, total %+v", files, got)
	}
	if _, err := measure(t.Context(), filepath.Join(dir, "none.zip"), tool); err == nil {
		t.Error("no error for a missing template")
	}
}

// TestPlanForAndroid: the Android table measures RenderingDevice, its
// renderers and OpenGL each alone (an Android template has them all), the
// modules only Android builds, and what Android never builds in one build.
// Vulkan alone is skipped: Godot 4.8 does not compile for Android without it.
func TestPlanForAndroid(t *testing.T) {
	on := platforms[analyze.PlatformAndroid]
	if !on.variant.IsAndroid() || on.table != "savings_android.json" {
		t.Fatalf("platform = %+v", on)
	}
	items, skip, err := plan("4.8", on)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]item{}
	for _, it := range items {
		byName[it.name] = it
	}
	for _, alone := range []string{"rendering_device", "forward_plus_renderer", "forward_mobile_renderer", "opengl3",
		"disable_3d", "module_camera_enabled", "module_raycast_enabled"} {
		if it, ok := byName[alone]; !ok || !slices.Equal(it.ids, []string{alone}) {
			t.Errorf("%s is not measured alone: %+v", alone, it)
		}
	}
	if _, ok := byName["vulkan"]; ok {
		t.Error("vulkan is planned alone")
	}
	absent := byName["android-absent"]
	if !slices.Equal(absent.ids, []string{"accesskit", "sdl", "wayland", "x11", "pulseaudio", "alsa", "d3d12", "metal"}) {
		t.Errorf("android-absent: %v", absent.ids)
	}
	if _, ok := byName[webAbsentName]; ok || skip["opengl3"] != "" || skip[textServerFallback] == "" || skip["vulkan"] == "" {
		t.Errorf("web-absent planned, or skipped: %v", skip)
	}
	// Web's plan has neither Android-only module.
	web, _, err := plan("4.8", platforms[analyze.PlatformWeb])
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range web {
		if it.name == "module_camera_enabled" || it.name == "module_raycast_enabled" {
			t.Errorf("Web plans %s", it.name)
		}
	}
}

// TestMeasureEngineLibrary: an Android template is one file, measured as
// it is.
func TestMeasureEngineLibrary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in brotli is a shell script")
	}
	dir := t.TempDir()
	tool := filepath.Join(dir, "brotli")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nn=$(wc -c)\nhead -c $((n / 4)) /dev/zero\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	lib := filepath.Join(dir, "libgodot_android.arm64-v8a.release.so")
	if err := os.WriteFile(lib, make([]byte, 4000), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := measure(t.Context(), lib, tool)
	if err != nil {
		t.Fatal(err)
	}
	if got := total(files); got != (analyze.Size{Raw: 4000, Brotli: 1000}) || len(files) != 1 {
		t.Errorf("measure = %+v", files)
	}
	if err := os.WriteFile(lib, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := measure(t.Context(), lib, tool); err == nil {
		t.Error("no error for an empty library")
	}
}
