package analyze

import (
	"bytes"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"
)

func TestTypeDeclarations(t *testing.T) {
	tests := []struct {
		name, in string
		want     []string
	}{
		{"scene", `[gd_scene format=3]` + "\n" + `[node name="Root" type="Control"]` + "\n" + `[node name="B" type="Button" parent="."]`, []string{"Control", "Button"}},
		{"resource header", `[gd_resource type="Theme" format=3]`, []string{"Theme"}},
		{"ext resource", `[ext_resource type="Script" path="res://a.gd" id="1"]`, []string{"Script"}},
		{"import remap", "[remap]\nimporter=\"texture\"\ntype=\"CompressedTexture2D\"\n", []string{"CompressedTexture2D"}},
		{"underscore and digits", `type="_Foo2"`, []string{"_Foo2"}},
		{"type must start a word", `script_type="Node" mytype="Node"`, nil},
		{"letter before type is a word", `étype="Node"`, nil},
		{"punctuation before type", `(type="Node")`, []string{"Node"}},
		{"digit cannot start the name", `type="2D"`, nil},
		{"empty name", `type=""`, nil},
		{"unclosed", `type="Node`, nil},
		{"space in name", `type="Node 2D"`, nil},
		{"spaced equals", `type = "Node"`, nil},
		{"after a failed match", `type="a-b" type="Sprite2D"`, []string{"Sprite2D"}},
		{"invalid bytes are dropped", "ty\xffpe=\"Node\"", []string{"Node"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := TypeDeclarations([]byte(tc.in)); !slices.Equal(got, tc.want) {
				t.Errorf("TypeDeclarations(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestScriptIdentifiers(t *testing.T) {
	tests := []struct {
		name, in string
		want     []string
	}{
		{"extends and calls", "extends Control\nvar t := Timer.new()", []string{"Control", "Timer"}},
		{"lowercase skipped", "func _ready():\n\tpass", nil},
		{"digits and underscores", "Node2D _Hidden Label_3", []string{"Node2D", "Label_3"}},
		{"in a string, not in a comment", `# uses Tween` + "\n" + `print("Label")`, []string{"Label"}},
		{"non-ASCII letter makes another name", "NodeÉ ÉNode Button", []string{"Button"}},
		{"digit before", "3Label", nil},
		{"invalid bytes are dropped", "But\xffton", []string{"Button"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ScriptIdentifiers([]byte(tc.in)); !slices.Equal(got, tc.want) {
				t.Errorf("ScriptIdentifiers(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestRSRCTokens(t *testing.T) {
	tests := []struct {
		name, in string
		want     []string
	}{
		{"not a binary resource", "[gd_resource type=\"Theme\"]", nil},
		{"class names", "RSRC\x00\x00\x00\x04\x00CompressedTexture2D\x00\x01Image", []string{"RSRC", "CompressedTexture2D", "Image"}},
		{"short runs skipped", "RSRC\x00Ab\x00Abc", []string{"RSRC", "Abc"}},
		{"no word boundary needed", "RSRCxxOptimizedTranslation", []string{"RSRCxxOptimizedTranslation"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := RSRCTokens([]byte(tc.in)); !slices.Equal(got, tc.want) {
				t.Errorf("RSRCTokens(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestUsedClasses(t *testing.T) {
	classes := map[string]bool{"Button": true, "Timer": true, "Image": true, "CompressedTexture2D": true, "Tween": true}
	project := fstest.MapFS{
		"project.godot":          {Data: []byte("config_version=5\n")},
		"main.tscn":              {Data: []byte(`[node name="Main" type="Control"]`)},
		"theme.tres":             {Data: []byte(`[gd_resource type="Theme" format=3]`)},
		"main.gd":                {Data: []byte("extends Control\nvar t := Timer.new() # NotAClass")},
		"icon.svg.import":        {Data: []byte(`type="CompressedTexture2D"` + "\n[deps]\ndest_files=[\"res://.godot/imported/a.ctex\"]\n")},
		".godot/imported/a.ctex": {Data: []byte("RSRC\x00Image\x00Unknown")},
		".godot/editor/x.tscn":   {Data: []byte(`[node type="Tree"]`)},
		"addons/gut/gut.gd":      {Data: []byte("extends Button")},
		"addons/gut/gut.tscn":    {Data: []byte(`[node type="Tree"]`)},
		"notes/.gd":              {Data: []byte("extends Tween")},
	}
	excluded, err := ParseExcludes(`addons/gut/*`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UsedClasses(project, Classes{Is: func(n string) bool { return classes[n] }}, excluded)
	if err != nil {
		t.Fatal(err)
	}
	// Control and Theme are declared types, kept without the class filter;
	// Image is in icon.svg's imported file. Tree is only in .godot's editor
	// cache and an excluded path; Tween only in a file named ".gd", which has
	// no suffix.
	want := []string{"CompressedTexture2D", "Control", "GDScript", "Image", "PackedScene", "Theme", "Timer"}
	if keys := sortedKeys(got); !slices.Equal(keys, want) {
		t.Errorf("UsedClasses = %q, want %q", keys, want)
	}
}

// Issue #13: of .godot, only the imported files of sources the export ships
// count. An earlier export's converted scenes (.godot/exported), the editor's
// file index and the imported files of excluded or deleted sources are caches
// that hold classes the export leaves out.
func TestUsedClassesReadsOnlyImportedFilesOfExportedSources(t *testing.T) {
	classes := map[string]bool{"Button": true, "Image": true, "Node2D": true, "Sprite2D": true, "Timer": true,
		"TextEdit": true, "AudioStreamWAV": true, "PortableCompressedTexture2D": true, "CompressedTexture2D": true}
	imp := func(dest ...string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte("[remap]\nimporter=\"texture\"\npath.s3tc=\"res://" + dest[0] +
			"\"\n\n[deps]\nsource_file=\"res://x\"\ndest_files=[" + `"res://` + strings.Join(dest, `", "res://`) + `"` + "]\n")}
	}
	project := fstest.MapFS{
		"project.godot": {Data: []byte("config_version=5\n")},
		"main.tscn":     {Data: []byte(`[node name="Main" type="Button"]`)},
		// Shipped: its imported files count, for every feature.
		"icon.png.import":                      imp(".godot/imported/icon.png-1.s3tc.ctex", ".godot/imported/icon.png-1.etc2.ctex"),
		".godot/imported/icon.png-1.s3tc.ctex": {Data: []byte("RSRC\x00Image")},
		".godot/imported/icon.png-1.etc2.ctex": {Data: []byte("RSRC\x00PortableCompressedTexture2D")},
		// Excluded: its .import and imported file don't count.
		"addons/gut/logo.png.import":             imp(".godot/imported/logo.png-2.ctex"),
		".godot/imported/logo.png-2.ctex":        {Data: []byte("RSRC\x00Sprite2D")},
		"addons/gut/GutLogo.tscn":                {Data: []byte(`[node type="Node2D"]`)},
		".godot/exported/1/export-3-GutLogo.scn": {Data: []byte("RSRC\x00Node2D\x00Sprite2D\x00TextEdit")},
		".godot/editor/filesystem_cache10":       {Data: []byte("RSRC\x00Node2D")},
		// A deleted source leaves its imported file behind.
		".godot/imported/old.wav-4.sample": {Data: []byte("RSRC\x00AudioStreamWAV")},
		// Not imported yet, or a path outside imported/.
		"sound.wav.import": imp(".godot/imported/sound.wav-5.sample", ".godot/imported/../exported/1/export-3-GutLogo.scn", "addons/gut/GutLogo.tscn"),
	}
	excluded, err := ParseExcludes(`addons/gut/*`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ClassSources(project, Classes{Is: func(n string) bool { return classes[n] }}, excluded)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Source{
		"Button":                      {"main.tscn", 1},
		"PackedScene":                 {"main.tscn", 0},
		"Image":                       {".godot/imported/icon.png-1.s3tc.ctex", 0},
		"PortableCompressedTexture2D": {".godot/imported/icon.png-1.etc2.ctex", 0},
	}
	if !maps.Equal(got, want) {
		t.Errorf("ClassSources = %v\nwant %v", got, want)
	}
}

// The editor's file system, which the export reads too, leaves out hidden
// folders, folders with a .gdignore file, and nested projects.
func TestClassScanSkipsWhatTheEditorSkips(t *testing.T) {
	classes := map[string]bool{"Button": true, "Timer": true}
	msdf := []byte("[remap]\nimporter=\"font_data_dynamic\"\n[params]\nmultichannel_signed_distance_field=true\n")
	project := fstest.MapFS{
		"project.godot":              {Data: []byte("config_version=5\n")},
		"main.tscn":                  {Data: []byte(`[node type="Button"]`)},
		"docs/.gdignore":             {},
		"docs/sample.tscn":           {Data: []byte(`[node type="Label"]`)},
		"docs/font.ttf.import":       {Data: msdf},
		"vendor/demo/project.godot":  {Data: []byte("config_version=5\n")},
		"vendor/demo/demo.gd":        {Data: []byte("extends Timer")},
		".github/x.tscn":             {Data: []byte(`[node type="Label"]`)},
		"ui/.hidden/font.ttf.import": {Data: msdf},
	}
	got, err := UsedClasses(project, Classes{Is: func(n string) bool { return classes[n] }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if keys, want := sortedKeys(got), []string{"Button", "PackedScene"}; !slices.Equal(keys, want) {
		t.Errorf("UsedClasses = %q, want %q", keys, want)
	}
	if deps, err := BuildDependencies(project, nil); err != nil || len(deps) != 0 {
		t.Errorf("BuildDependencies = %v, %v; want none", deps, err)
	}
}

// With application/config/use_hidden_project_data_directory=false the editor
// keeps its caches in godot/, and that folder is read as .godot would be.
func TestClassScanVisibleProjectDataFolder(t *testing.T) {
	classes := map[string]bool{"Image": true, "Node2D": true}
	project := fstest.MapFS{
		"project.godot":                 {Data: []byte("[application]\nconfig/use_hidden_project_data_directory=false\n")},
		"icon.png.import":               {Data: []byte("[deps]\ndest_files=[\"res://godot/imported/icon.ctex\"]\n")},
		"godot/imported/icon.ctex":      {Data: []byte("RSRC\x00Image")},
		"godot/exported/1/export-x.scn": {Data: []byte("RSRC\x00Node2D")},
	}
	got, err := ClassSources(project, Classes{Is: func(n string) bool { return classes[n] }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]Source{"Image": {"godot/imported/icon.ctex", 0}}; !maps.Equal(got, want) {
		t.Errorf("ClassSources = %v, want %v", got, want)
	}
}

func TestClassSources(t *testing.T) {
	classes := map[string]bool{"Button": true, "Timer": true, "Image": true, "Label": true}
	project := fstest.MapFS{
		"a.png.import":           {Data: []byte("[deps]\ndest_files=[\"res://.godot/imported/a.ctex\"]\n")},
		".godot/imported/a.ctex": {Data: []byte("RSRC\x00Image\x00Button")},
		"a.png.ctex":             {Data: []byte("RSRC\x00Image")},
		"main/menu.gd":           {Data: []byte("extends Button")},
		"main.gd":                {Data: []byte("extends Control\n\n# a Timer\nvar t := Timer.new()\n")},
		"main.tscn":              {Data: []byte("[gd_scene]\n[node type=\"Control\"]\n\xff\n[node type=\"Button\"]\n")},
		"z/menu.tscn":            {Data: []byte("[node type=\"Label\"]\n")},
		"z/label.gd":             {Data: []byte("# Label\n")},
	}
	got, err := ClassSources(project, Classes{Is: func(n string) bool { return classes[n] }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Source{
		// A line in the project's text beats a binary resource, which beats
		// the .godot cache; a line beats the file's own type.
		"Button": {"main.tscn", 4}, // a byte that isn't UTF-8 still ends no line
		"Image":  {"a.png.ctex", 0},
		// The first mention wins, but not one in a comment.
		"Timer": {"main.gd", 4},
		// main.gd's Control isn't a class here; the scene declares it.
		"Control":     {"main.tscn", 2},
		"Label":       {"z/menu.tscn", 1},
		"GDScript":    {"main.gd", 0},
		"PackedScene": {"main.tscn", 0},
	}
	if !maps.Equal(got, want) {
		t.Errorf("ClassSources = %v\nwant %v", got, want)
	}
}

func sortedKeys(m map[string]struct{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func FuzzTypeDeclarations(f *testing.F) {
	for _, s := range []string{`[node name="A" type="Control"]`, `script_type="X"`, `étype="Node"`, "ty\xffpe=\"N\"", `type="type="X"`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		text := strings.ToValidUTF8(string(data), "")
		for _, name := range TypeDeclarations(data) {
			if !identifier.MatchString(name) {
				t.Fatalf("%q is not an identifier", name)
			}
			if !strings.Contains(text, `type="`+name+`"`) {
				t.Fatalf("%q is not declared in %q", name, text)
			}
		}
		checkSpans(t, text, typeDeclarations(text))
	})
}

// checkSpans: each span's offset is where its name starts in text, and the
// offsets only grow, as ClassSources' line count needs.
func checkSpans(t *testing.T, text string, spans []span) {
	t.Helper()
	for i, sp := range spans {
		if !strings.HasPrefix(text[sp.at:], sp.name) || i > 0 && sp.at <= spans[i-1].at {
			t.Fatalf("span %d %+v of %q", i, sp, text)
		}
	}
}

func FuzzScriptIdentifiers(f *testing.F) {
	for _, s := range []string{"extends Control", "NodeÉ ÉNode", "But\xffton", "3Label _X"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		text := strings.ToValidUTF8(string(data), "")
		for _, name := range ScriptIdentifiers(data) {
			if !identifier.MatchString(name) || name[0] < 'A' || name[0] > 'Z' {
				t.Fatalf("%q is not a capitalized ASCII identifier", name)
			}
			if !strings.Contains(text, name) {
				t.Fatalf("%q is not in %q", name, text)
			}
		}
		checkSpans(t, text, scriptIdentifiers(text))
	})
}

func FuzzRSRCTokens(f *testing.F) {
	for _, s := range []string{"RSRC\x00Image", "RSRC", "RSR", "\x00RSRC"} {
		f.Add([]byte(s))
	}
	token := regexp.MustCompile(`^[A-Z][A-Za-z0-9_]{2,}$`)
	f.Fuzz(func(t *testing.T, data []byte) {
		got := RSRCTokens(data)
		if !bytes.HasPrefix(data, rsrcMagic) {
			if got != nil {
				t.Fatalf("tokens from a non-resource: %q", got)
			}
			return
		}
		for _, name := range got {
			if !token.MatchString(name) || !utf8.ValidString(name) || !bytes.Contains(data, []byte(name)) {
				t.Fatalf("bad token %q", name)
			}
		}
	})
}

func FuzzClassSources(f *testing.F) {
	f.Add("main.tscn\nicon.svg.import\n.godot/imported/icon.ctex",
		[]byte("[gd_scene]\n[node name=\"A\" type=\"Control\"]\n"),
		[]byte("[remap]\ntype=\"CompressedTexture2D\"\npath=\"res://.godot/imported/icon.ctex\"\n[deps]\ndest_files=[\"res://.godot/imported/icon.ctex\"]\n"),
		[]byte("RSRC\x00Image\x00Node2D"))
	f.Add("a.gd\nb.tres\nc.scn", []byte("extends Node\n# Timer\nvar x := Timer.new()\n"), []byte(`[gd_resource type="Theme"]`), []byte("RSRC\x00Sprite2D"))
	f.Add("a.gd\nb.tscn\nc.gd", []byte("LIGHT = 1,  ## Light throttling: Abc.\nvar s := \"# Spatial\" # Viewport\n"),
		[]byte("script/source = \"extends Node\n# Abc\nvar s = \\\"# Spatial\\\"\n\"\n"), []byte("\"\"\"\n# Abcd\n\"\"\" # Viewport"))
	f.Add("old.tscn\nb.gd\nc.tres", []byte("[node type=\"Spatial\"]\n[node type=\"Viewport\"]\n"), []byte(`var v: Viewport = ClassDB.instantiate("Viewport")`),
		[]byte("script/source = \"extends Node\n\\u0041bc\n\\\"Viewport\\\"\"\n"))
	f.Add("x.png.import\nx.png.import\n.godot/imported/x", []byte("path.s3tc=\"res://.godot/imported/x\" ; \"res://.godot/imported/y\"\n"), []byte{}, []byte("RSRCImage"))
	excluded, err := ParseExcludes(`ex/*`)
	if err != nil {
		f.Fatal(err)
	}
	isClass := func(name string) bool { return len(name)%2 == 0 }
	compat := map[string]string{"Spatial": "Node3D", "Viewport": "SubViewport", "Abc": "Node3D"}
	scan := func(t *testing.T, project fstest.MapFS) (map[string]Source, bool) {
		got, err := ClassSources(project, Classes{Is: isClass, Compat: compat}, excluded)
		if err != nil {
			// Only a compressed resource it cannot read fails the scan.
			for _, file := range project {
				if bytes.HasPrefix(file.Data, rsccMagic) && strings.Contains(err.Error(), "compressed resource") {
					return nil, false
				}
			}
			t.Fatalf("ClassSources: %v", err)
		}
		return got, true
	}
	f.Fuzz(func(t *testing.T, paths string, a, b, c []byte) {
		project := fstest.MapFS{}
		for i, p := range strings.SplitN(paths, "\n", 3) {
			// No newlines or backslashes in paths.
			if !fs.ValidPath(p) || p == "." || strings.ContainsAny(p, "\\\n") {
				return
			}
			project[p] = &fstest.MapFile{Data: [][]byte{a, b, c}[i]}
		}
		// A path can't be both a file and a folder.
		for p := range project {
			for q := range project {
				if strings.HasPrefix(q, p+"/") {
					return
				}
			}
		}
		got, ok := scan(t, project)
		if !ok {
			return
		}
		dataDir := projectDataDir(project)
		for name, at := range got {
			file, ok := project[at.Path]
			if name == "" || !ok {
				t.Fatalf("%q from %+v, not a file", name, at)
			}
			// A line names the class; a cached file is an imported one.
			if at.Line > 0 {
				lines := strings.Split(decodeLossy(file.Data), "\n")
				named := func(line string) bool {
					if strings.Contains(line, name) {
						return true
					}
					for old, now := range compat {
						if now == name && strings.Contains(line, old) {
							return true
						}
					}
					// A built-in script's escapes (\u0041) can spell a name.
					return strings.Contains(line, `\`)
				}
				if at.Line > len(lines) || !named(lines[at.Line-1]) {
					t.Fatalf("%q is not on line %d of %q", name, at.Line, file.Data)
				}
			}
			if strings.HasPrefix(at.Path, dataDir+"/") && !strings.HasPrefix(at.Path, dataDir+"/imported/") {
				t.Fatalf("%q from the cache file %q", name, at.Path)
			}
		}
		// What the editor and the export leave out changes nothing: the same
		// files in an excluded folder, a hidden one, one with .gdignore, a
		// nested project, and the caches beside .godot/imported.
		more := maps.Clone(project)
		for p, file := range project {
			for _, dir := range []string{"ex/", ".hidden/", "ignored/", "nested/", dataDir + "/exported/1/", dataDir + "/editor/"} {
				more[dir+p] = file
			}
		}
		more["ignored/.gdignore"] = &fstest.MapFile{}
		more["nested/project.godot"] = &fstest.MapFile{}
		if more, _ := scan(t, more); !maps.Equal(more, got) {
			t.Fatalf("with skipped copies %v, alone %v", more, got)
		}
	})
}

// Issue #5: the CSV translation importer writes its .translation files next
// to the source, not in .godot, so a fresh clone has none. Its .import file
// says whether they are compressed to OptimizedTranslation.
func TestClassSourcesCSVTranslationNeverImported(t *testing.T) {
	csv := func(compress string) *fstest.MapFile {
		text := "[remap]\n\nimporter=\"csv_translation\"\ntype=\"Translation\"\n\n[params]\n\n"
		if compress != "" {
			text += "compress=" + compress + "\n"
		}
		return &fstest.MapFile{Data: []byte(text)}
	}
	tests := []struct {
		compress string
		want     bool
	}{
		{"", true},  // the default, Auto
		{"1", true}, // Auto
		{"true", true},
		{"0", false}, // Disabled
		{"false", false},
	}
	for _, tc := range tests {
		t.Run("compress="+tc.compress, func(t *testing.T) {
			project := fstest.MapFS{
				"project.godot":                    {Data: []byte("config_version=5\n")},
				"translations/text.csv":            {Data: []byte("keys,en\nHELLO,Hello\n")},
				"translations/text.csv.import":     csv(tc.compress),
				"excluded/other.csv.import":        csv("1"),
				"translations/not_csv.json.import": {Data: []byte("[remap]\nimporter=\"keep\"\n[params]\ncompress=1\n")},
			}
			excluded, err := ParseExcludes(`excluded/*`)
			if err != nil {
				t.Fatal(err)
			}
			got, err := ClassSources(project, Classes{Is: func(string) bool { return false }}, excluded)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]Source{"Translation": {"translations/text.csv.import", 4}}
			if tc.want {
				want["OptimizedTranslation"] = Source{Path: "translations/text.csv.import"}
			}
			if !maps.Equal(got, want) {
				t.Errorf("ClassSources = %v\nwant %v", got, want)
			}
		})
	}
}

// The Ogg Vorbis importer's AudioStreamOggVorbis holds an OggPacketSequence,
// which a fresh clone only names through the importer.
func TestClassSourcesOggNeverImported(t *testing.T) {
	project := fstest.MapFS{
		"project.godot":    {Data: []byte("config_version=5\n")},
		"music.ogg.import": {Data: []byte("[remap]\n\nimporter=\"oggvorbisstr\"\ntype=\"AudioStreamOggVorbis\"\n")},
	}
	got, err := ClassSources(project, Classes{Is: func(string) bool { return false }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Source{
		"AudioStreamOggVorbis": {"music.ogg.import", 4},
		"OggPacketSequence":    {Path: "music.ogg.import"},
	}
	if !maps.Equal(got, want) {
		t.Errorf("ClassSources = %v\nwant %v", got, want)
	}
}

func TestClassScanMarkerDirectory(t *testing.T) {
	project := fstest.MapFS{
		"ui/.gdignore": {Mode: fs.ModeDir},
		"ui/menu.gd":   {Data: []byte("extends Button")},
	}
	got, err := UsedClasses(project, Classes{Is: func(n string) bool { return n == "Button" }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["Button"]; !ok {
		t.Errorf("UsedClasses = %v, want Button", got)
	}
}

func TestClassSourcesUppercaseSuffixes(t *testing.T) {
	project := fstest.MapFS{
		"project.GODOT":           {Data: []byte("config_version=5\n")},
		"scene.TSCN":              {Data: []byte("[node name=\"A\" type=\"Sprite2D\"]\n")},
		"data.TRES":               {Data: []byte("[resource]\ntype=\"Label\"\n")},
		"player.GD":               {Data: []byte("extends CharacterBody2D\n")},
		"music.ogg.IMPORT":        {Data: []byte("[remap]\n\nimporter=\"oggvorbisstr\"\ntype=\"AudioStreamOggVorbis\"\n")},
		"skip/ignored.ogg":        {Data: []byte("")},
		"skip/ignored.ogg.IMPORT": {Data: []byte("[remap]\n\nimporter=\"oggvorbisstr\"\ntype=\"AudioStreamMP3\"\n")},
	}
	excluded, err := ParseExcludes("skip/ignored.ogg")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ClassSources(project, Classes{Is: func(n string) bool { return n == "CharacterBody2D" }}, excluded)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Source{
		"PackedScene":          {Path: "scene.TSCN"},
		"Sprite2D":             {"scene.TSCN", 1},
		"Label":                {"data.TRES", 2},
		"GDScript":             {Path: "player.GD"},
		"CharacterBody2D":      {"player.GD", 1},
		"AudioStreamOggVorbis": {"music.ogg.IMPORT", 4},
		"OggPacketSequence":    {Path: "music.ogg.IMPORT"},
	}
	if !maps.Equal(got, want) {
		t.Errorf("ClassSources = %v\nwant %v", got, want)
	}
}
