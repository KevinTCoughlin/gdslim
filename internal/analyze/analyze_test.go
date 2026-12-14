package analyze

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestProjectVersion(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"4.8", "config_version=5\n[application]\nconfig/features=PackedStringArray(\"4.8\", \"Forward Plus\")\n", "4.8"},
		{"only entry", `config/features=PackedStringArray("4.3")`, "4.3"},
		{"CRLF and indent", "  config/features=PackedStringArray( \"4.8\" )\r\n", "4.8"},
		{"empty list", `config/features=PackedStringArray()`, ""},
		{"empty string", `config/features=PackedStringArray("")`, ""},
		{"unclosed", `config/features=PackedStringArray("4.8`, ""},
		{"no features", "config_version=5\nconfig/name=\"x\"\n", ""},
		{"commented out", `; config/features=PackedStringArray("4.8")`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ProjectVersion([]byte(tc.in))
			if got != tc.want || ok != (tc.want != "") {
				t.Errorf("ProjectVersion(%q) = %q, %v, want %q", tc.in, got, ok, tc.want)
			}
		})
	}
}

func FuzzProjectVersion(f *testing.F) {
	for _, s := range []string{`config/features=PackedStringArray("4.8", "GL Compatibility")`, "config/features=PackedStringArray(\"4\xff.8\")", `config/features=PackedStringArray(`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		version, ok := ProjectVersion(data)
		if ok != (version != "") {
			t.Fatalf("ProjectVersion = %q, %v", version, ok)
		}
		if ok && (strings.ContainsAny(version, "\"\n") || !strings.Contains(strings.ToValidUTF8(string(data), ""), `"`+version+`"`)) {
			t.Fatalf("version %q is not a quoted entry of %q", version, data)
		}
	})
}

func TestAnalyze(t *testing.T) {
	project := fstest.MapFS{
		"project.godot": {Data: []byte(`config/features=PackedStringArray("4.8")`)},
		"main.tscn":     {Data: []byte(`[node name="Main" type="MyScriptClass"]` + "\n" + `[node name="B" type="Button"]`)},
	}
	got, err := Analyze(project, "4.8", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A declared type that is not an engine class is left out of the report.
	if want := []string{"Button", "PackedScene"}; !slices.Equal(got.UsedClasses, want) || got.GodotVersion != "4.8" {
		t.Errorf("Analyze = %+v, want used %q", got, want)
	}
	if !slices.Contains(got.DisabledClasses, "Node3D") || slices.Contains(got.DisabledClasses, "Button") {
		t.Errorf("disabled = %q", got.DisabledClasses)
	}
	if _, err := Analyze(project, "3.6", nil); err == nil || !strings.Contains(err.Error(), "4.8") {
		t.Errorf("Analyze for Godot 3.6: %v", err)
	}
}
