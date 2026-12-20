package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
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

func TestAnalyzeReportsWhatKeepsEachOption(t *testing.T) {
	files := maps.Clone(smallProject)
	files["level.tscn"] = "[gd_scene format=3]\n\n[node name=\"Mesh\" type=\"MeshInstance3D\"]\n"
	files["fonts/title.ttf.import"] = "[remap]\n\nimporter=\"font_data_dynamic\"\n\n[params]\n\nmultichannel_signed_distance_field=true\n"
	dir := writeProject(t, files)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"analyze", "-exclude", "tests/*", "-o", filepath.Join(t.TempDir(), "x.gdbuild"), dir}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	type link struct {
		Class string `json:"class"`
		How   string `json:"how"`
	}
	type source struct {
		Path string `json:"path"`
		Line int    `json:"line"`
	}
	type keeper struct {
		Class   string  `json:"class"`
		Chain   []link  `json:"chain"`
		Source  *source `json:"source"`
		Setting string  `json:"setting"`
		Value   any     `json:"value"`
		Default bool    `json:"default"`
		Import  string  `json:"import"`
		Option  string  `json:"option"`
	}
	type saving struct {
		Raw    int64 `json:"raw"`
		Brotli int64 `json:"brotli"`
	}
	var r struct {
		Tips []struct {
			Option     string   `json:"option"`
			Group      string   `json:"group"`
			KeptBy     []keeper `json:"kept_by"`
			Kept       []string `json:"kept"`
			ByProject  *bool    `json:"by_project"`
			Saving     *saving  `json:"saving"`
			Unmeasured string   `json:"unmeasured"`
		} `json:"tips"`
		Savings struct {
			Godot    string `json:"godot"`
			Platform string `json:"platform"`
			Preset   string `json:"preset"`
			Baseline saving `json:"baseline"`
			Note     string `json:"note"`
		} `json:"savings"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	tips := map[string][]keeper{}
	for _, tip := range r.Tips {
		tips[tip.Option] = tip.KeptBy
		// Every tip has a measured saving or says why it has none.
		if (tip.Saving == nil) == (tip.Unmeasured == "") {
			t.Errorf("%s: saving %+v, unmeasured %q", tip.Option, tip.Saving, tip.Unmeasured)
		}
		if tip.Saving != nil && (tip.Saving.Raw >= r.Savings.Baseline.Raw || tip.Saving.Brotli >= r.Savings.Baseline.Brotli) {
			t.Errorf("%s saves %+v of a baseline of %+v", tip.Option, tip.Saving, r.Savings.Baseline)
		}
		// The advanced GUI classes are a group: the project names none, and
		// the ones the editor always keeps are in the build all the same.
		if tip.Group != "" {
			if tip.Group != "advanced_gui" || tip.Option != "disable_advanced_gui" || tip.ByProject == nil || *tip.ByProject ||
				!slices.Contains(tip.Kept, "PopupMenu") || len(tip.KeptBy) == 0 || tip.KeptBy[0].Chain[0].How != "always" {
				t.Errorf("group tip %+v", tip)
			}
		} else if tip.ByProject != nil || tip.Kept != nil {
			t.Errorf("%s is no group, but has by_project or kept", tip.Option)
		}
	}
	if _, ok := tips["disable_advanced_gui"]; !ok {
		t.Error("no tip for the advanced GUI class group")
	}
	if s := r.Savings; s.Godot != "4.8.stable" || s.Platform != "web" || s.Preset != "safe" || s.Baseline.Raw <= s.Baseline.Brotli ||
		s.Baseline.Brotli <= 0 || !strings.Contains(s.Note, "don't add up") {
		t.Errorf("savings = %+v", s)
	}

	// 3D stays for Node3D, which MeshInstance3D inherits from; level.tscn
	// declares it on line 3.
	if k := tips["disable_3d"]; len(k) != 1 || k[0].Class != "Node3D" || k[0].Source == nil ||
		*k[0].Source != (source{"level.tscn", 3}) ||
		k[0].Chain[0] != (link{"Node3D", "ancestor"}) || k[0].Chain[len(k[0].Chain)-1] != (link{"MeshInstance3D", "used"}) {
		t.Errorf("disable_3d kept by %+v", k)
	}
	// The advanced text server stays for CanvasItem, which Control inherits
	// from; main.gd extends Control on line 1, and main.tscn declares one on
	// line 3: a script line ranks with a scene line, and main.gd comes first.
	if k := tips["module_text_server_adv_enabled"]; len(k) != 1 || k[0].Class != "CanvasItem" ||
		k[0].Source == nil || *k[0].Source != (source{"main.gd", 1}) ||
		!slices.Equal(k[0].Chain, []link{{"CanvasItem", "ancestor"}, {"Control", "used"}}) {
		t.Errorf("module_text_server_adv_enabled kept by %+v", k)
	}
	// FreeType goes with the advanced text server.
	if k := tips["module_freetype_enabled"]; len(k) != 1 || k[0].Option != "module_text_server_adv_enabled" {
		t.Errorf("module_freetype_enabled kept by %+v", k)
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

func TestAnalyzePrintsTipsWithTheFlag(t *testing.T) {
	files := maps.Clone(smallProject)
	files["level.tscn"] = "[gd_scene format=3]\n\n[sub_resource type=\"FastNoiseLite\" id=\"Noise\"]\n\n[node name=\"Mesh\" type=\"MeshInstance3D\"]\n"
	files["fonts/title.ttf.import"] = "[remap]\n\nimporter=\"font_data_dynamic\"\n\n[params]\n\nmultichannel_signed_distance_field=true\n"
	dir := writeProject(t, files)
	analyzeWith := func(flags ...string) (stdout, stderr string) {
		t.Helper()
		var out, errOut bytes.Buffer
		args := append([]string{"analyze", "-exclude", "tests/*", "-o", filepath.Join(t.TempDir(), "x.gdbuild")}, flags...)
		if code := run(append(args, dir), &out, &errOut); code != 0 {
			t.Fatalf("exit %d: %s", code, errOut.String())
		}
		return out.String(), errOut.String()
	}

	plainOut, plain := analyzeWith()
	if strings.Contains(plain, "Tips:") || strings.Contains(plain, "Modules (savings") {
		t.Errorf("tips without -tips:\n%s", plain)
	}
	tipsOut, withTips := analyzeWith("-tips")
	// The JSON report on stdout is the same either way, -o aside.
	var a, b map[string]any
	if err := json.Unmarshal([]byte(plainOut), &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(tipsOut), &b); err != nil {
		t.Fatal(err)
	}
	delete(a, "profile")
	delete(b, "profile")
	if ja, jb := mustJSON(t, a), mustJSON(t, b); ja != jb {
		t.Errorf("-tips changed the report:\n%s\n%s", ja, jb)
	}
	if want := "Tips: what in the project keeps each build option the build keeps, and what a template without it saves\n"; !strings.Contains(withTips, want) {
		t.Errorf("stderr lacks %q:\n%s", want, withTips)
	}
	var report struct{ Modules modulesReport }
	if err := json.Unmarshal([]byte(tipsOut), &report); err != nil {
		t.Fatal(err)
	}
	if why := report.Modules.Kept["noise"]; why != "class FastNoiseLite is kept" {
		t.Errorf("modules.kept.noise = %q, want the class-based reason", why)
	}
	for _, want := range []string{
		"Modules (savings not measured):\n",
		"  disabled: " + strings.Join(report.Modules.Disabled, ", ") + "\n",
		"  keeps svg: " + report.Modules.Kept["svg"] + "\n",
		"  keeps noise: level.tscn:3 uses FastNoiseLite\n",
	} {
		if !strings.Contains(withTips, want) {
			t.Errorf("stderr lacks %q:\n%s", want, withTips)
		}
	}
	// Each option's line says what a template without it saves, or that
	// nothing measured it; then what keeps it.
	for option, keeper := range map[string]string{
		"disable_3d":                     "level.tscn:5 uses MeshInstance3D, which inherits from GeometryInstance3D, which inherits from VisualInstance3D, which inherits from Node3D",
		"module_text_server_adv_enabled": "main.gd:1 uses Control, which inherits from CanvasItem",
		"module_freetype_enabled":        "it goes with module_text_server_adv_enabled, which the build keeps",
		"opengl3":                        `project.godot sets rendering/renderer/rendering_method to "gl_compatibility"`,
		"module_msdfgen_enabled":         "fonts/title.ttf.import asks for it",
		`disable_advanced_gui \(class group advanced_gui: keeps [A-Za-z, ]*FileDialog[A-Za-z, ]*\)`: "the editor always keeps AcceptDialog, ConfirmationDialog, FileDialog, PopupMenu",
	} {
		name := option
		if !strings.Contains(option, `\(`) {
			name = regexp.QuoteMeta(option)
		}
		want := regexp.MustCompile(`(?m)^` + name + `: (saves |no measured saving \()[^\n]+\n  ` + regexp.QuoteMeta(keeper) + `\n`)
		if !want.MatchString(withTips) {
			t.Errorf("stderr lacks %s:\n%s", want, withTips)
		}
	}
	// The project names no advanced GUI class, and the tip says how the
	// group's option gets into a build; the last line says how to read the
	// savings.
	for _, want := range []string{
		`  nothing the project names keeps it, but gdslim never sets this option: to drop the group, add "disable_advanced_gui": true to the profile's disabled_build_options and build with -profile` + "\n",
		"\nSavings: measured on Godot 4.8.stable Web templates (safe preset, no threads, release) of ",
		"Savings overlap, so they don't add up",
	} {
		if !strings.Contains(withTips, want) {
			t.Errorf("stderr lacks %q:\n%s", want, withTips)
		}
	}
	if strings.Contains(withTips, "\ndisable_physics_3d:") {
		t.Errorf("a tip for an option the profile turns off:\n%s", withTips)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestWriteTips(t *testing.T) {
	yes, no := true, false
	always := func(class string) analyze.Keeper {
		return analyze.Keeper{Class: class, Chain: []analyze.Link{{Class: class, How: "always"}}}
	}
	option := analyze.Keeper{Class: "OptionButton", Source: &analyze.Source{Path: "game.gd", Line: 40},
		Chain: []analyze.Link{{Class: "OptionButton", How: "used"}}}
	size := func(raw, brotli int64) analyze.Size { return analyze.Size{Raw: raw, Brotli: brotli} }
	tips := []analyze.Tip{
		{Option: "disable_3d", Saving: &analyze.Saving{Size: size(3_456_789, 912_345)},
			KeptBy: []analyze.Keeper{{Class: "Node3D", Chain: []analyze.Link{{Class: "Node3D", How: "used"}}}}},
		{Option: "module_text_server_adv_enabled", KeptBy: []analyze.Keeper{always("CanvasItem")},
			Saving: &analyze.Saving{Size: size(1_500_000, 400_000), With: map[string]bool{"module_text_server_fb_enabled": true}}},
		{Option: "module_ogg_enabled", KeptBy: []analyze.Keeper{{Import: "a.ogg.import"}},
			Saving: &analyze.Saving{Size: size(90_000, 40_000), With: map[string]bool{"module_vorbis_enabled": false, "disable_xr": true}}},
		{Option: "wayland", Saving: &analyze.Saving{Together: []string{"x11"}}, KeptBy: []analyze.Keeper{{Setting: "a/b", Value: "default", Default: true}}},
		{Option: "vulkan", Saving: &analyze.Saving{Size: size(4_153, 5_386), Together: []string{"d3d12", "metal"}}, KeptBy: []analyze.Keeper{{Option: "forward_plus_renderer"}}},
		{Option: "graphite", Saving: &analyze.Saving{Size: size(-12, 3)}, KeptBy: []analyze.Keeper{{Option: "module_text_server_adv_enabled"}}},
		{Option: "opengl3", Unmeasured: "not measured: the only renderer", KeptBy: []analyze.Keeper{{Setting: "r/m", Value: "gl_compatibility"}}},
		{Option: "disable_advanced_gui", Group: "advanced_gui", Kept: []string{"FileDialog", "OptionButton", "PopupMenu"}, ByProject: &yes,
			Saving: &analyze.Saving{Size: size(1_050_000, 220_000)}, KeptBy: []analyze.Keeper{always("FileDialog"), option, always("PopupMenu")}},
		{Option: "disable_fancy", Group: "fancy", Kept: []string{"Fancy"}, ByProject: &no, Unmeasured: "no reference build has measured it",
			KeptBy: []analyze.Keeper{always("Fancy")}},
		{Option: "disable_plain", Group: "plain", Kept: []string{"Plain"}, ByProject: &no,
			Saving: &analyze.Saving{Size: size(1_533_253, 326_339), EveryClass: true}, KeptBy: []analyze.Keeper{always("Plain")}},
	}
	from := savingsReport{Godot: "4.8.stable", Emscripten: "6.0.12", Platform: "web", Preset: "safe", Variant: "no threads, release",
		Baseline: size(29_100_000, 7_800_000), Note: savingsNote}
	var out bytes.Buffer
	writeTips(&out, tips, from)
	want := `Tips: what in the project keeps each build option the build keeps, and what a template without it saves
disable_3d: saves 3.46 MB raw, 0.91 MB brotli
  the project uses Node3D
module_text_server_adv_enabled: saves 1.50 MB raw, 0.40 MB brotli, measured with module_text_server_fb_enabled on
  the editor always keeps CanvasItem
module_ogg_enabled: saves 90.0 kB raw, 40.0 kB brotli, measured with disable_xr off, module_vorbis_enabled off
  a.ogg.import asks for it
wayland: saves nothing: the template is the same without it
  a/b is "default" by default (project.godot leaves it out)
vulkan: saves at most 4.2 kB raw, 5.4 kB brotli: that is what a template without it and 2 other options saves
  it goes with forward_plus_renderer, which the build keeps
graphite: saves nothing (measured -12 bytes raw, +3 brotli)
  it goes with module_text_server_adv_enabled, which the build keeps
opengl3: no measured saving (not measured: the only renderer)
  project.godot sets r/m to "gl_compatibility"
disable_advanced_gui (class group advanced_gui: keeps FileDialog, OptionButton, PopupMenu): saves 1.05 MB raw, 0.22 MB brotli
  game.gd:40 uses OptionButton
  the editor always keeps FileDialog, PopupMenu
  gdslim never sets this option, and the classes the editor always keeps stay in every profile: to drop the group, do without the classes above, then add "disable_advanced_gui": true to the profile's disabled_build_options and build with -profile
disable_fancy (class group fancy: keeps Fancy): no measured saving (no reference build has measured it)
  the editor always keeps Fancy
  nothing the project names keeps it, but gdslim never sets this option: to drop the group, add "disable_fancy": true to the profile's disabled_build_options and build with -profile
disable_plain (class group plain: keeps Plain): saves at most 1.53 MB raw, 0.33 MB brotli: measured against a build with every class of the group, and the profile already disables the rest
  the editor always keeps Plain
  nothing the project names keeps it, but gdslim never sets this option: to drop the group, add "disable_plain": true to the profile's disabled_build_options and build with -profile
Savings: measured on Godot 4.8.stable Web templates (safe preset, no threads, release) of 29.10 MB raw, 7.80 MB brotli with everything in. ` + savingsNote + "\n"
	if out.String() != want {
		t.Errorf("writeTips:\n%s\nwant:\n%s", out.String(), want)
	}

	out.Reset()
	writeTips(&out, tips[:1], savingsReport{})
	if !strings.HasSuffix(out.String(), "\nSavings: no reference builds have been measured for this platform and Godot version\n") {
		t.Errorf("writeTips without a table:\n%s", out.String())
	}
	out.Reset()
	writeTips(&out, nil, from)
	if out.String() != "Tips: the project keeps no build option the profile could turn off\n" {
		t.Errorf("writeTips without tips: %s", out.String())
	}
}

func TestDescribeKeeper(t *testing.T) {
	for _, tc := range []struct {
		keeper analyze.Keeper
		want   string
	}{
		{analyze.Keeper{Class: "Node3D", Source: &analyze.Source{Path: "level.tscn", Line: 3}, Chain: []analyze.Link{
			{Class: "Node3D", How: "ancestor"}, {Class: "MeshInstance3D", How: "used"}}},
			"level.tscn:3 uses MeshInstance3D, which inherits from Node3D"},
		{analyze.Keeper{Class: "Node3D", Chain: []analyze.Link{{Class: "Node3D", How: "used"}}, Source: &analyze.Source{Path: "scene.scn"}},
			"scene.scn uses Node3D"},
		{analyze.Keeper{Class: "Node3D", Chain: []analyze.Link{{Class: "Node3D", How: "used"}}},
			"the project uses Node3D"},
		{analyze.Keeper{Class: "CanvasItem", Chain: []analyze.Link{{Class: "CanvasItem", How: "always"}}},
			"the editor always keeps CanvasItem"},
		{analyze.Keeper{Class: "CollisionObject3D", Source: &analyze.Source{Path: "gdslim.keep", Line: 2}, Chain: []analyze.Link{
			{Class: "CollisionObject3D", How: "member", Member: "get_body"}, {Class: "Node3D", How: "dependency"}, {Class: "Sprite3D", How: "used"}}},
			"gdslim.keep:2 uses Sprite3D, which depends on Node3D, whose get_body uses CollisionObject3D"},
		{analyze.Keeper{Setting: "rendering/renderer/rendering_method", Value: "forward_plus", Default: true},
			`rendering/renderer/rendering_method is "forward_plus" by default (project.godot leaves it out)`},
		{analyze.Keeper{Setting: "xr/openxr/enabled", Value: true},
			"project.godot sets xr/openxr/enabled to true"},
		{analyze.Keeper{Import: "fonts/title.ttf.import"}, "fonts/title.ttf.import asks for it"},
		{analyze.Keeper{Option: "module_text_server_adv_enabled"}, "it goes with module_text_server_adv_enabled, which the build keeps"},
		{analyze.Keeper{Option: "rendering_device", Needs: "the Android display server does not compile without it"},
			"the build keeps rendering_device: the Android display server does not compile without it"},
	} {
		if got := describeKeeper(tc.keeper); got != tc.want {
			t.Errorf("describeKeeper(%+v) = %q, want %q", tc.keeper, got, tc.want)
		}
	}
}

// A profile that keeps an option only because the engine does not compile
// without it says so: on stderr, and in the report under "needed".
func TestAnalysisNamesNeededOptions(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("project.godot", "config_version=5\n\n[application]\n\nconfig/features=PackedStringArray(\"4.8\")\n\n[rendering]\n\nrenderer/rendering_method=\"gl_compatibility\"\n")
	write("main.tscn", "[gd_scene format=3]\n\n[node name=\"Main\" type=\"Node3D\"]\n")
	write("main.gd", "extends Node3D\n\nfunc _ready() -> void:\n\tGLTFDocument.new()\n")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"analyze", "-o", filepath.Join(dir, "out.gdbuild"), dir}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if want := "Note: the profile does not set disable_physics_3d, because the build keeps module_csg_enabled: "; !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr lacks %q:\n%s", want, stderr.String())
	}
	var report struct {
		BuildOptions map[string]bool `json:"build_options"`
		Needed       map[string]struct{ With, Why string }
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if need := report.Needed["disable_physics_3d"]; need.With != "module_csg_enabled" || need.Why == "" {
		t.Errorf("needed = %+v", report.Needed)
	}
	if report.BuildOptions["disable_physics_3d"] {
		t.Errorf("the profile sets disable_physics_3d: %v", report.BuildOptions)
	}
}
