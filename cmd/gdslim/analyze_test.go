package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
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
	if code := run([]string{"analyze", "-exclude", "tests/*", "-o", out, dir}, &stdout, &stderr); code != 0 {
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
		{"bad exclude", []string{"analyze", "-exclude", "tests/.*", project}, 2, "-exclude: \"tests/.*\" looks like a regular expression"},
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

// A never-imported project is imported on a copy first, so the classes in
// the files the import writes (here a 3D scene's mesh) are read.
func TestAnalyzeImportsANeverImportedCopy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake editor is a shell script")
	}
	files := maps.Clone(smallProject)
	files["box.glb"] = "glTF"
	files["box.glb.import"] = "[remap]\nimporter=\"scene\"\npath=\"res://.godot/imported/box.glb-1.scn\"\n\n" +
		"[deps]\nsource_file=\"res://box.glb\"\ndest_files=[\"res://.godot/imported/box.glb-1.scn\"]\n"
	files["main.tscn"] = "[gd_scene format=3]\n\n[ext_resource type=\"PackedScene\" path=\"res://box.glb\" id=\"1\"]\n\n" +
		"[node name=\"Main\" type=\"Control\"]\n\n[node name=\"Box\" parent=\".\" instance=ExtResource(\"1\")]\n"
	dir := writeProject(t, files)
	editor := func(version, imports string) string {
		p := filepath.Join(t.TempDir(), "godot")
		script := "#!/bin/sh\ncase \"$*\" in\n*--version*) echo " + version + " ;;\n" +
			"*--import*) cd \"$3\" && mkdir -p .godot/imported && " + imports + " ;;\nesac\n"
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := editor("4.8.stable.official.6b1d9928d", `printf 'RSRC\0MeshInstance3D\0ArrayMesh\0StandardMaterial3D' >.godot/imported/box.glb-1.scn`)
	out := filepath.Join(t.TempDir(), "p.gdbuild")
	analyzeWith := func(editor string) (report, string, int) {
		var stdout, stderr bytes.Buffer
		code := run([]string{"analyze", "-editor", editor, "-o", out, dir}, &stdout, &stderr)
		var r report
		if code == 0 {
			if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
		}
		return r, stderr.String(), code
	}

	r, stderr, code := analyzeWith(good)
	if code != 0 || !strings.Contains(stderr, "never imported: importing a copy") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, c := range []string{"MeshInstance3D", "ArrayMesh", "StandardMaterial3D"} {
		if !slices.Contains(r.UsedClasses, c) {
			t.Errorf("used_classes lacks %s from the imported scene: %q", c, r.UsedClasses)
		}
	}
	if r.BuildOptions["disable_3d"] {
		t.Errorf("3D is disabled, but the imported scene is 3D: %v", r.BuildOptions)
	}
	if _, err := os.Stat(filepath.Join(dir, ".godot")); err == nil {
		t.Error("the original project was imported")
	}

	// Without an editor, analyze reads the project as it is and says so.
	r, stderr, code = analyzeWith("")
	if code != 0 || !strings.Contains(stderr, "was never imported") || slices.Contains(r.UsedClasses, "MeshInstance3D") {
		t.Errorf("no editor: exit %d, %s, used %q", code, stderr, r.UsedClasses)
	}
	for _, tt := range []struct{ editor, want string }{
		{editor("4.7.2.stable.fedora", "true"), "but the project is for Godot 4.8"},
		{editor("4.8.stable.official", "rmdir .godot/imported; echo import failed >&2"), "the editor imported nothing"},
		{filepath.Join(t.TempDir(), "none"), "cannot run the Godot editor"},
	} {
		if _, stderr, code := analyzeWith(tt.editor); code != 1 || !strings.Contains(stderr, tt.want) {
			t.Errorf("editor %s: exit %d, %s; want %q", tt.editor, code, stderr, tt.want)
		}
	}

	// An imported project whose scene's imported file is gone is imported
	// again, on a copy.
	if err := os.MkdirAll(filepath.Join(dir, ".godot", "imported"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, stderr, code = analyzeWith(good)
	if code != 0 || strings.Contains(stderr, "never imported") ||
		!strings.Contains(stderr, "has 1 file the editor would import first (box.glb: its .import file has no uid") ||
		!slices.Contains(r.UsedClasses, "MeshInstance3D") {
		t.Errorf("imported project: exit %d, %s", code, stderr)
	}
}

// fakeImporter is a fake Godot 4.8 editor whose import runs script in the
// project folder.
func fakeImporter(t *testing.T, script string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "godot")
	text := "#!/bin/sh\ncase \"$*\" in\n*--version*) echo 4.8.stable.official.6b1d9928d ;;\n" +
		"*--import*) cd \"$3\" && mkdir -p .godot/imported && " + script + " ;;\nesac\n"
	if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// importNewPNG imports new.png as the 4.8 editor records it: a .import file
// with a uid, the imported texture (naming a class) and the md5 record.
const importNewPNG = `h=$(printf 'res://new.png' | md5sum | cut -c1-32) && s=$(md5sum new.png | cut -c1-32) && ` +
	`printf '[remap]\nimporter="texture"\nuid="uid://n"\npath="res://.godot/imported/new.png-%s.ctex"\n[deps]\nsource_file="res://new.png"\n' $h >new.png.import && ` +
	`printf 'RSRC\0PortableCompressedTexture2D' >.godot/imported/new.png-$h.ctex && printf 'source_md5="%s"\n' $s >.godot/imported/new.png-$h.md5`

type importReport struct {
	report
	NotImported []struct{ Path, Why string } `json:"not_imported"`
}

func analyzeImporting(t *testing.T, dir, editor string) (importReport, string, int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run([]string{"analyze", "-editor", editor, "-o", filepath.Join(t.TempDir(), "p.gdbuild"), dir}, &stdout, &stderr)
	var r importReport
	if code == 0 {
		if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
	}
	return r, stderr.String(), code
}

// A project imported before a file was added: the new file is imported on
// a copy first, and what its import writes is read.
func TestAnalyzeImportsAPartiallyImportedCopy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake editor is a shell script")
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "internal", "analyze", "testdata", "imports"))); err != nil {
		t.Fatal(err)
	}
	png, err := os.ReadFile(filepath.Join(dir, "red.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.png"), png, 0o644); err != nil {
		t.Fatal(err)
	}

	r, stderr, code := analyzeImporting(t, dir, fakeImporter(t, importNewPNG))
	if code != 0 || !strings.Contains(stderr, "has 1 file the editor would import first (new.png: never imported: no .import file): importing a copy") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !slices.Contains(r.UsedClasses, "PortableCompressedTexture2D") || len(r.NotImported) != 0 || strings.Contains(stderr, "Note:") {
		t.Errorf("used %q, not imported %v, stderr %s", r.UsedClasses, r.NotImported, stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.png.import")); err == nil {
		t.Error("the original project was imported")
	}

	// Without an editor: the profile is made from what is there, and the
	// report and a note say what wasn't imported.
	r, stderr, code = analyzeImporting(t, dir, "")
	if code != 0 || !strings.Contains(stderr, "Note: "+dir+" has 1 file the editor would import first") ||
		len(r.NotImported) != 1 || r.NotImported[0].Path != "new.png" || slices.Contains(r.UsedClasses, "PortableCompressedTexture2D") {
		t.Errorf("no editor: exit %d, %s, report %+v", code, stderr, r.NotImported)
	}

	// An import that leaves the file out: the note says so.
	r, stderr, code = analyzeImporting(t, dir, fakeImporter(t, "true"))
	if code != 0 || !strings.Contains(stderr, "after the import, 1 file is still not imported (new.png: never imported") || len(r.NotImported) != 1 {
		t.Errorf("failed import: exit %d, %s, report %+v", code, stderr, r.NotImported)
	}

	// Up to date: nothing to import, and the editor isn't run.
	if err := os.Remove(filepath.Join(dir, "new.png")); err != nil {
		t.Fatal(err)
	}
	r, stderr, code = analyzeImporting(t, dir, filepath.Join(t.TempDir(), "none"))
	if code != 0 || strings.Contains(stderr, "import") || r.NotImported == nil || len(r.NotImported) != 0 {
		t.Errorf("up to date: exit %d, %s, report %+v", code, stderr, r.NotImported)
	}
}

// A project that commits no .import files and was never opened is still a
// never-imported one: its importable files are imported on a copy first.
func TestAnalyzeImportsACopyWithNoImportFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake editor is a shell script")
	}
	files := maps.Clone(smallProject)
	files["new.png"] = "\x89PNG"
	dir := writeProject(t, files)
	r, stderr, code := analyzeImporting(t, dir, fakeImporter(t, importNewPNG))
	if code != 0 || !strings.Contains(stderr, "was never imported: importing a copy") || !slices.Contains(r.UsedClasses, "PortableCompressedTexture2D") {
		t.Errorf("exit %d, %s, used %q", code, stderr, r.UsedClasses)
	}
	// Without importable files there is nothing to import.
	dir = writeProject(t, smallProject)
	if _, stderr, code := analyzeImporting(t, dir, filepath.Join(t.TempDir(), "none")); code != 0 || strings.Contains(stderr, "import") {
		t.Errorf("nothing to import: exit %d, %s", code, stderr)
	}
}

// The files the project's Web export preset leaves out are left out of
// the scan, as -exclude's are.
func TestAnalyzeTakesThePresetsExcludeFilter(t *testing.T) {
	files := maps.Clone(smallProject)
	files["export_presets.cfg"] = "[preset.0]\nname=\"Web\"\nplatform=\"Web\"\nexclude_filter=\"tests/*\"\n"
	dir := writeProject(t, files)
	for _, tt := range []struct {
		args   []string
		filter string
		camera bool
	}{
		{nil, "tests/*", false},
		{[]string{"-exclude", "*.md, tests/*"}, "tests/*, *.md", false},
		{[]string{"-export-preset", "none"}, "", true},
		{[]string{"-export-preset", "Web"}, "tests/*", false},
	} {
		var stdout, stderr bytes.Buffer
		args := append(append([]string{"analyze", "-o", filepath.Join(t.TempDir(), "p.gdbuild")}, tt.args...), dir)
		if code := run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("%q: exit %d: %s", tt.args, code, stderr.String())
		}
		var r analyzeReport
		if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		if r.ExcludeFilter != tt.filter || slices.Contains(r.UsedClasses, "Camera3D") != tt.camera {
			t.Errorf("%q: exclude_filter %q, used %q", tt.args, r.ExcludeFilter, r.UsedClasses)
		}
	}
	var stderr bytes.Buffer
	if code := run([]string{"analyze", "-export-preset", "Phone", dir}, &bytes.Buffer{}, &stderr); code != 1 || !strings.Contains(stderr.String(), `no Web export preset named "Phone" (it has "Web")`) {
		t.Errorf("exit %d: %s", code, stderr.String())
	}
}
