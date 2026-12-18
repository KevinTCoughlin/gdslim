package analyze

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// Issue #46: a comment is not read, and a string is, as GDScript's tokenizer
// tells them apart.
func TestBlankComments(t *testing.T) {
	tests := []struct {
		name, in string
		want     []string // the identifiers left
	}{
		{"whole line", "# Light\nButton", []string{"Button"}},
		{"after code", "var t := Timer.new() # a Label", []string{"Timer"}},
		{"documentation comment", "LIGHT = 1,  ## Light throttling.\nButton", []string{"LIGHT", "Button"}},
		{"region", "#region Label\nButton\n#endregion Label", []string{"Button"}},
		{"last line, no line end", "Button\n# Label", []string{"Button"}},
		{"carriage return ends no comment", "# Label\rTimer\r\nButton", []string{"Button"}},
		{"other letters in a comment", "# é Label \u202e\nButton", []string{"Button"}},
		{"hash in a string", `print("# Label") # Timer`, []string{"Label"}},
		{"hash in a single-quoted string", `print('# Label') # Timer`, []string{"Label"}},
		{"other quote in a string", `"it's # Label" + 'say "# Button"' # Timer`, []string{"Label", "Button"}},
		{"escaped quote", `"a\"# Label" # Timer`, []string{"Label"}},
		{"escaped backslash ends the string", `"a\\" # Timer` + "\nButton", []string{"Button"}},
		{"escaped backslash then quote", `"a\\\"# Label" # Timer`, []string{"Label"}},
		{"raw string", `r"\"# Label" # Timer`, []string{"Label"}},
		{"raw string, backslash at the end", `r"a\\" # Timer` + "\nButton", []string{"Button"}},
		{"raw string, other escape", `r"\d# Label" # Timer`, []string{"Label"}},
		{"string name, node path, node", `&"A#Label" ^"B#Button" $"C#Timer" %"D#Tween" # Tree`,
			[]string{"A", "Label", "B", "Button", "C", "Timer", "D", "Tween"}},
		{"empty string", `"" # Timer` + "\n" + `'' # Label` + "\nButton", []string{"Button"}},
		{"string over lines", "\"a\n# Label\nb\" # Timer", []string{"Label"}},
		{"multiline", "\"\"\"\n# Label\n\"\"\" # Timer", []string{"Label"}},
		{"multiline, single quotes", "'''\n# Label\n''' # Timer", []string{"Label"}},
		{"multiline holds quotes", `"""a "" # Label " # Button""" # Timer`, []string{"Label", "Button"}},
		{"multiline, escaped quote", `"""a \""" # Label""" # Timer`, []string{"Label"}},
		{"multiline, empty", `"""""" # Timer` + "\nButton", []string{"Button"}},
		{"multiline ends at the first three quotes", `"""a"""" # Label`, []string{"Label"}},
		{"four quotes start a multiline", `"""" # Label`, []string{"Label"}},
		{"string that never ends", "\"a # Label\n# Timer", []string{"Label", "Timer"}},
		{"backslash last", `Button "a\`, []string{"Button"}},
		{"quote last", `Button "`, []string{"Button"}},
		{"comment holds a quote", "# don't \"\nButton # \"Label\"\nTimer", []string{"Button", "Timer"}},
		{"string after a comment", "# x\nprint(\"# Label\")", []string{"Label"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := blankComments(tc.in)
			if ids := names(scriptIdentifiers(got)); !slices.Equal(ids, tc.want) {
				t.Errorf("blankComments(%q) = %q, with %q; want %q", tc.in, got, ids, tc.want)
			}
			checkBlanked(t, tc.in, got)
			if strings.Contains(tc.name, "never ends") || strings.HasSuffix(tc.name, " last") {
				if stringsEnd(tc.in) {
					t.Errorf("stringsEnd(%q)", tc.in)
				}
			}
		})
	}
}

// checkBlanked: blanking changes bytes to spaces and nothing else, never a
// line end, and only from a '#' up to the end of its line.
func checkBlanked(t *testing.T, in, got string) {
	t.Helper()
	if len(got) != len(in) {
		t.Fatalf("blankComments(%q) = %q: %d bytes from %d", in, got, len(got), len(in))
	}
	comment := false
	for i := range len(in) {
		switch {
		case in[i] == '\n':
			comment = false
		case got[i] != in[i] && in[i] == '#':
			comment = true
		}
		if got[i] != in[i] && (got[i] != ' ' || !comment) {
			t.Fatalf("blankComments(%q) = %q: byte %d changed", in, got, i)
		}
		if comment && got[i] != ' ' {
			t.Fatalf("blankComments(%q) = %q: byte %d is in a comment", in, got, i)
		}
	}
}

// stringsEnd reports whether GDScript source ends outside a string, read the
// slow way: a character at a time, as the tokenizer does.
func stringsEnd(s string) bool {
	r := []rune(s)
	at := func(i int) rune {
		if i < len(r) {
			return r[i]
		}
		return 0
	}
	for i := 0; i < len(r); i++ {
		switch r[i] {
		case '#':
			for i < len(r) && r[i] != '\n' {
				i++
			}
		case '"', '\'':
			quote := r[i]
			multiline := at(i+1) == quote && at(i+2) == quote
			if multiline {
				i += 2
			}
			for i++; ; i++ {
				if i >= len(r) {
					return false
				}
				if r[i] == '\\' {
					i++
					continue
				}
				if r[i] != quote {
					continue
				}
				if !multiline {
					break
				}
				if at(i+1) == quote && at(i+2) == quote {
					i += 2
					break
				}
			}
		}
	}
	return true
}

// A comment names nothing, wherever a source that ends outside a string has
// one added; inside a string that never ends, the same text is the string's.
func FuzzBlankComments(f *testing.F) {
	for _, s := range []string{
		"LIGHT = 1,  ## Light throttling.\nvar s := \"# Label\" # Timer",
		"r\"\\\"#A\" '''#B\n''' \"\"\"\"#C",
		"\"a\\\\\" # Timer",
		"# don't\nButton",
		"\"never # ends",
		"é'\u202e#'#",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		text = strings.ToValidUTF8(text, "")
		blank := blankComments(text)
		checkBlanked(t, text, blank)
		if !strings.Contains(text, "#") && blank != text {
			t.Fatalf("blankComments(%q) = %q", text, blank)
		}
		// Without a quote nothing is a string: every '#' starts a comment.
		if !strings.ContainsAny(text, "\"'") && strings.Contains(blank, "#") {
			t.Fatalf("blankComments(%q) = %q: a comment is left", text, blank)
		}
		// Blanked once, nothing is left to blank.
		if again := blankComments(blank); again != blank {
			t.Fatalf("blankComments(%q) = %q, and of that %q", text, blank, again)
		}
		ids := names(scriptIdentifiers(blank))
		more := names(scriptIdentifiers(blankComments(text + "\n# Extra_Name \"'\nprint(\"# Quoted_Name\")")))
		if stringsEnd(text) {
			if want := append(slices.Clone(ids), "Quoted_Name"); !slices.Equal(more, want) {
				t.Fatalf("after %q, a comment and a string give %q, want %q", text, more, want)
			}
		} else if !slices.Contains(more, "Extra_Name") {
			t.Fatalf("%q ends in a string, but the text added to it gives %q", text, more)
		}
	})
}

// Issue #46: racer names no 3D class, but "Light" in a documentation comment
// is Godot 3's name for Light3D, which kept 3D in the build. saltline's
// "Portal-specific" kept Node3D the same way.
func TestClassSourcesSkipsScriptComments(t *testing.T) {
	classes := Classes{
		Is: func(n string) bool {
			return slices.Contains([]string{"Light3D", "Node3D", "Timer", "Label", "Tween"}, n)
		},
		Compat: map[string]string{"Light": "Light3D", "Portal": "Node3D", "Spatial": "Node3D"},
	}
	scan := func(t *testing.T, project fstest.MapFS) map[string]Source {
		t.Helper()
		got, err := ClassSources(project, classes, nil)
		if err != nil {
			t.Fatal(err)
		}
		delete(got, "GDScript")
		delete(got, "PackedScene")
		return got
	}
	t.Run("comments", func(t *testing.T) {
		got := scan(t, fstest.MapFS{
			"power.gd": {Data: []byte("enum ThermalStatus {\n\tLIGHT = 1,  ## Light throttling, without noticeable impact.\n}\n" +
				"## Portal-specific, and an extra.\n# Node3D, Light3D and Timer are not used\nvar url := \"https://example.com/#\" # Tween\n")},
			"a.tscn": {Data: []byte("[sub_resource id=\"1\"]\nscript/source = \"extends Node\n# a Label, or a Light\n## Spatial\n\"\n")},
		})
		if len(got) != 0 {
			t.Errorf("ClassSources = %v, want none", got)
		}
	})
	// A string keeps its class, an old name's too, with a '#' or without.
	t.Run("strings", func(t *testing.T) {
		got := scan(t, fstest.MapFS{
			"main.gd": {Data: []byte("# see below\nvar a = ClassDB.instantiate(\"Light3D\") # Timer\nvar b = ClassDB.instantiate(\"Portal\")\nvar c := \"# Label\"\n")},
			"a.tscn":  {Data: []byte("[sub_resource id=\"1\"]\nscript/source = \"extends Node\n# not this Timer\nvar t = \\\"# Tween\\\" # nor this Timer\n\"\n")},
		})
		want := map[string]Source{
			"Light3D": {"main.gd", 2},
			"Portal":  {"main.gd", 3},
			"Node3D":  {"main.gd", 3},
			"Label":   {"main.gd", 4},
			"Tween":   {"a.tscn", 4},
		}
		if !maps.Equal(got, want) {
			t.Errorf("ClassSources = %v\nwant %v", got, want)
		}
	})
}
