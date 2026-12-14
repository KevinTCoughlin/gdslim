package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeProject creates a small Godot 4.8 project and returns its directory.
func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

var smallProject = map[string]string{
	"project.godot": "config_version=5\n\n[application]\n\nconfig/features=PackedStringArray(\"4.8\", \"GL Compatibility\")\n" +
		"\n[rendering]\n\nrenderer/rendering_method=\"gl_compatibility\"\nrenderer/rendering_method.mobile=\"gl_compatibility\"\n",
	"main.tscn":       "[gd_scene format=3]\n\n[node name=\"Main\" type=\"Control\"]\n\n[node name=\"Play\" type=\"Button\" parent=\".\"]\n",
	"main.gd":         "extends Control\n",
	"tests/test.gd":   "extends Node3D\n",
	"tests/test.tscn": "[node name=\"T\" type=\"Camera3D\"]\n",
}

type report struct {
	GodotVersion    string          `json:"godot_version"`
	Profile         string          `json:"profile"`
	UsedClasses     []string        `json:"used_classes"`
	DisabledClasses []string        `json:"disabled_classes"`
	BuildOptions    map[string]bool `json:"build_options"`
}

func TestAnalyzeWritesProfileAndReport(t *testing.T) {
	dir := writeProject(t, smallProject)
	out := filepath.Join(t.TempDir(), "slim.gdbuild")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"analyze", "-exclude", "tests/.*", "-o", out, dir}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}

	var r report
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
		t.Fatalf("stdout is not a JSON report: %v\n%s", err, stdout.String())
	}
	if r.GodotVersion != "4.8" || r.Profile != out {
		t.Errorf("report = %+v", r)
	}
	for _, c := range []string{"Button", "Control", "GDScript", "PackedScene"} {
		if !slices.Contains(r.UsedClasses, c) {
			t.Errorf("used_classes lacks %s: %q", c, r.UsedClasses)
		}
	}
	// tests/ is excluded, so its 3D classes are not used.
	if slices.Contains(r.UsedClasses, "Node3D") || !slices.Contains(r.DisabledClasses, "Node3D") {
		t.Errorf("Node3D should be disabled: used %q", r.UsedClasses)
	}

	// No 3D anywhere but in tests/, and the project renders with Compatibility
	// everywhere, so RenderingDevice goes.
	if rd, ok := r.BuildOptions["rendering_device"]; !r.BuildOptions["disable_3d"] || !ok || rd {
		t.Errorf("build_options = %v", r.BuildOptions)
	}
	if _, ok := r.BuildOptions["opengl3"]; ok {
		t.Errorf("opengl3 is needed, but build_options = %v", r.BuildOptions)
	}

	var profile struct {
		Type                 string          `json:"type"`
		DisabledClasses      []string        `json:"disabled_classes"`
		DisabledBuildOptions map[string]bool `json:"disabled_build_options"`
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &profile); err != nil || profile.Type != "build_profile" ||
		!slices.Equal(profile.DisabledClasses, r.DisabledClasses) || !maps.Equal(profile.DisabledBuildOptions, r.BuildOptions) {
		t.Errorf("profile %s does not match the report: %v", data, err)
	}
	if !strings.Contains(stderr.String(), "wrote "+out) {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestAnalyzeErrors(t *testing.T) {
	project := writeProject(t, smallProject)
	noVersion := writeProject(t, map[string]string{"project.godot": "config_version=5\n"})
	oldVersion := writeProject(t, map[string]string{"project.godot": "config/features=PackedStringArray(\"3.6\")\n"})
	notProject := t.TempDir()
	out := filepath.Join(t.TempDir(), "x.gdbuild")

	tests := []struct {
		name   string
		args   []string
		code   int
		stderr string
	}{
		{"no project", []string{"analyze"}, 2, "usage: gdslim analyze"},
		{"two projects", []string{"analyze", project, project}, 2, "usage: gdslim analyze"},
		{"bad exclude", []string{"analyze", "-exclude", "(", project}, 2, "-exclude"},
		{"unknown flag", []string{"analyze", "-nope", project}, 2, "-nope"},
		{"not a project", []string{"analyze", "-o", out, notProject}, 1, "no project.godot"},
		{"missing directory", []string{"analyze", "-o", out, filepath.Join(notProject, "gone")}, 1, "no project.godot"},
		{"version not found", []string{"analyze", "-o", out, noVersion}, 1, "-godot"},
		{"version without data", []string{"analyze", "-o", out, oldVersion}, 1, "have 4.8"},
		{"-godot overrides", []string{"analyze", "-godot", "4.8", "-o", out, oldVersion}, 0, "wrote"},
		{"unwritable output", []string{"analyze", "-o", filepath.Join(notProject, "gone", "x.gdbuild"), project}, 1, "x.gdbuild"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tc.args, &stdout, &stderr)
			if code != tc.code || !strings.Contains(stderr.String(), tc.stderr) {
				t.Errorf("exit %d, stderr %q; want %d and %q", code, stderr.String(), tc.code, tc.stderr)
			}
		})
	}
}

type link struct {
	Class string `json:"class"`
	How   string `json:"how"`
}

type keeper struct {
	Class  string `json:"class"`
	Chain  []link `json:"chain"`
	Source *struct {
		Path string `json:"path"`
		Line int    `json:"line"`
	} `json:"source"`
	Setting string `json:"setting"`
	Value   any    `json:"value"`
	Default bool   `json:"default"`
	Import  string `json:"import"`
}

func TestAnalyzeReportsWhatKeepsEachOption(t *testing.T) {
	files := maps.Clone(smallProject)
	files["level.tscn"] = "[gd_scene format=3]\n\n[node name=\"Mesh\" type=\"MeshInstance3D\"]\n"
	files["fonts/title.ttf.import"] = "[remap]\n\nimporter=\"font_data_dynamic\"\n\n[params]\n\nmultichannel_signed_distance_field=true\n"
	dir := writeProject(t, files)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"analyze", "-exclude", "tests/.*", "-o", filepath.Join(t.TempDir(), "x.gdbuild"), dir}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var r struct {
		Tips []struct {
			Option string   `json:"option"`
			KeptBy []keeper `json:"kept_by"`
		} `json:"tips"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	tips := map[string][]keeper{}
	for _, tip := range r.Tips {
		tips[tip.Option] = tip.KeptBy
	}

	// 3D stays for Node3D, which MeshInstance3D inherits from; level.tscn
	// declares it on line 3.
	if k := tips["disable_3d"]; len(k) != 1 || k[0].Class != "Node3D" || k[0].Source == nil ||
		*k[0].Source != (struct {
			Path string `json:"path"`
			Line int    `json:"line"`
		}{"level.tscn", 3}) ||
		k[0].Chain[0] != (link{"Node3D", "ancestor"}) || k[0].Chain[len(k[0].Chain)-1] != (link{"MeshInstance3D", "used"}) {
		t.Errorf("disable_3d kept by %+v", k)
	}
	// The advanced text server stays for CanvasItem, which Control inherits
	// from; main.gd extends Control on line 1.
	if k := tips["module_text_server_adv_enabled"]; len(k) != 1 || k[0].Class != "CanvasItem" ||
		k[0].Source == nil || k[0].Source.Path != "main.gd" || k[0].Source.Line != 1 ||
		!slices.Equal(k[0].Chain, []link{{"CanvasItem", "ancestor"}, {"Control", "used"}}) {
		t.Errorf("module_text_server_adv_enabled kept by %+v", k)
	}
	// OpenGL stays for the project's renderer setting, and MSDF for the font.
	if k := tips["opengl3"]; len(k) == 0 || k[0].Setting != "rendering/renderer/rendering_method" ||
		k[0].Value != "gl_compatibility" || k[0].Default {
		t.Errorf("opengl3 kept by %+v", k)
	}
	if k := tips["module_msdfgen_enabled"]; len(k) != 1 || k[0].Import != "fonts/title.ttf.import" {
		t.Errorf("module_msdfgen_enabled kept by %+v", k)
	}
	// What the profile turns off, or what no rule decides, gets no tip.
	for _, option := range []string{"rendering_device", "disable_physics_3d", "pulseaudio", "module_text_server_fb_enabled"} {
		if k, ok := tips[option]; ok {
			t.Errorf("%s has a tip: %+v", option, k)
		}
	}
}
