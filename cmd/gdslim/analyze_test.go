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
	Modules         struct {
		Kept     map[string]string `json:"kept"`
		Disabled []string          `json:"disabled"`
	} `json:"modules"`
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

	// The scripts need GDScript; nothing needs networking. Each disabled
	// module is turned off in the profile, and modules a build option decides
	// are in neither list.
	if r.Modules.Kept["gdscript"] != "class GDScript is kept" || !slices.Contains(r.Modules.Disabled, "websocket") {
		t.Errorf("modules = %+v", r.Modules)
	}
	for _, m := range r.Modules.Disabled {
		if v, ok := r.BuildOptions["module_"+m+"_enabled"]; !ok || v {
			t.Errorf("module %s is disabled, but build_options has %v", m, v)
		}
	}
	if _, ok := r.Modules.Kept["text_server_adv"]; ok || slices.Contains(r.Modules.Disabled, "godot_physics_2d") {
		t.Errorf("modules lists ones a build option decides: %+v", r.Modules)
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
