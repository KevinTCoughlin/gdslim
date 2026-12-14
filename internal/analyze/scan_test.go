package analyze

import (
	"bytes"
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
		{"in a string or comment", `# uses Tween` + "\n" + `print("Label")`, []string{"Tween", "Label"}},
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
		"icon.svg.import":        {Data: []byte(`type="CompressedTexture2D"`)},
		".godot/imported/a.ctex": {Data: []byte("RSRC\x00Image\x00Unknown")},
		".godot/editor/x.tscn":   {Data: []byte(`[node type="Tree"]`)},
		"addons/gut/gut.gd":      {Data: []byte("extends Button")},
		"addons/gut/gut.tscn":    {Data: []byte(`[node type="Tree"]`)},
		"notes/.gd":              {Data: []byte("extends Tween")},
	}
	excluded, err := CompileExcludes([]string{`addons/gut/.*`})
	if err != nil {
		t.Fatal(err)
	}
	got, err := UsedClasses(project, func(n string) bool { return classes[n] }, excluded)
	if err != nil {
		t.Fatal(err)
	}
	// Control and Theme are declared types, kept without the class filter.
	// Tree is only in .godot (text skipped there) and an excluded path; Tween
	// only in a file named ".gd", which has no suffix.
	want := []string{"CompressedTexture2D", "Control", "GDScript", "Image", "PackedScene", "Theme", "Timer"}
	if keys := sortedKeys(got); !slices.Equal(keys, want) {
		t.Errorf("UsedClasses = %q, want %q", keys, want)
	}
}

func TestClassSources(t *testing.T) {
	classes := map[string]bool{"Button": true, "Timer": true, "Image": true, "Label": true}
	project := fstest.MapFS{
		".godot/imported/a.ctex": {Data: []byte("RSRC\x00Image\x00Button")},
		"a.png.ctex":             {Data: []byte("RSRC\x00Image")},
		"main.gd":                {Data: []byte("extends Control\n\n# a Timer\nvar t := Timer.new()\n")},
		"main.tscn":              {Data: []byte("[gd_scene]\n[node type=\"Control\"]\n\xff\n[node type=\"Button\"]\n")},
		"z/menu.tscn":            {Data: []byte("[node type=\"Label\"]\n")},
		"z/label.gd":             {Data: []byte("# Label\n")},
	}
	got, err := ClassSources(project, func(n string) bool { return classes[n] }, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Source{
		// A line in the project's text beats a binary resource, which beats
		// the .godot cache; a line beats the file's own type.
		"Button": {"main.tscn", 4}, // a byte that isn't UTF-8 still ends no line
		"Image":  {"a.png.ctex", 0},
		// The first mention wins, comments included: the scan over-detects.
		"Timer": {"main.gd", 3},
		// main.gd's Control isn't a class here; the scene declares it.
		"Control":     {"main.tscn", 2},
		"Label":       {"z/label.gd", 1},
		"GDScript":    {"main.gd", 0},
		"PackedScene": {"main.tscn", 0},
	}
	if !maps.Equal(got, want) {
		t.Errorf("ClassSources = %v\nwant %v", got, want)
	}
}

func TestCompileExcludesMatchesWholePath(t *testing.T) {
	excluded, err := CompileExcludes([]string{`a|ab`})
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{"a": true, "ab": true, "abc": false, "xab": false} {
		if got := isExcluded(p, excluded); got != want {
			t.Errorf("isExcluded(%q) = %v, want %v", p, got, want)
		}
	}
	if _, err := CompileExcludes([]string{`(`}); err == nil {
		t.Error("CompileExcludes accepted an invalid pattern")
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
			i := strings.Index(text, name)
			if i < 0 {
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
