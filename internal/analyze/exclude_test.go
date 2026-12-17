package analyze

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExcludesMatch(t *testing.T) {
	ex := SplitFilter(" tests/*,addons/gut/* , *.MD,LICENSE,res://docs/*, ,a?c.txt,\t")
	if want := (Excludes{"tests/*", "addons/gut/*", "*.MD", "LICENSE", "res://docs/*", "a?c.txt"}); !slices.Equal(ex, want) {
		t.Fatalf("SplitFilter = %q, want %q", ex, want)
	}
	if got := ex.Filter(); got != "tests/*, addons/gut/*, *.MD, LICENSE, res://docs/*, a?c.txt" {
		t.Errorf("Filter = %q", got)
	}
	for p, want := range map[string]bool{
		"tests/a.gd":         true,
		"tests/deep/b.tscn":  true, // * crosses folders
		"src/tests/a.gd":     false,
		"addons/gut/gut.gd":  true,
		"addons/other/x.gd":  false,
		"README.md":          true, // either case
		"docs/notes/x.md":    true,
		"LICENSE":            true,
		"license":            true,
		"sub/LICENSE":        false, // the pattern names the root's
		"docs/a.png":         true,  // through res://
		"abc.txt":            true,
		"a.c.txt":            false, // ? never matches a '.'
		"main.tscn":          false,
		"tests":              false, // a file named tests, not the folder
		"addons/gut/sub/x.x": true,
	} {
		if got := ex.Match(p); got != want {
			t.Errorf("Match(%q) = %v, want %v", p, got, want)
		}
	}
	if (Excludes{}).Match("a") || (Excludes(nil)).Filter() != "" {
		t.Error("no patterns must match nothing")
	}
}

func TestParseExcludes(t *testing.T) {
	ex, err := ParseExcludes("tests/*, addons/gut/*", "*.md", "")
	if err != nil || !slices.Equal(ex, Excludes{"tests/*", "addons/gut/*", "*.md"}) {
		t.Errorf("ParseExcludes = %q, %v", ex, err)
	}
	// The regular expressions -exclude once took match nothing the editor
	// exports as filters; each is refused with the glob to use instead.
	for _, p := range []string{"tests/.*", ".*\\.md", "^tests/", "a/b, addons/gut/.*"} {
		if _, err := ParseExcludes(p); err == nil || !strings.Contains(err.Error(), "'tests/*'") {
			t.Errorf("ParseExcludes(%q) = %v, want a regular expression refused", p, err)
		}
	}
	// gdslim serve's form can send a NUL, which no command line carries
	// and which ends a Godot config string: refused, as a 400.
	if _, err := ParseExcludes("tests/\x00*"); err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Errorf("ParseExcludes with a NUL = %v", err)
	}
	if _, err := ParseExcludes("tests/\xc4*"); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Errorf("ParseExcludes with invalid UTF-8 = %v", err)
	}
	// A filter in a project's preset is the editor's to judge: taken as is.
	if got := SplitFilter("tests/.*"); !slices.Equal(got, Excludes{"tests/.*"}) {
		t.Errorf("SplitFilter = %q", got)
	}
}

// godotWildcard is String::matchn's _wildcard_match, as Godot 4.8 writes it
// (core/string/ustring.cpp), recursion and all.
func godotWildcard(p, s []rune) bool {
	switch {
	case len(p) == 0:
		return len(s) == 0
	case p[0] == '*':
		return godotWildcard(p[1:], s) || len(s) > 0 && godotWildcard(p, s[1:])
	case p[0] == '?':
		return len(s) > 0 && s[0] != '.' && godotWildcard(p[1:], s[1:])
	default:
		return len(s) > 0 && sameLetter(p[0], s[0]) && godotWildcard(p[1:], s[1:])
	}
}

func FuzzMatchn(f *testing.F) {
	for _, s := range [][2]string{
		{"tests/*", "tests/a.gd"}, {"*.md", "docs/README.MD"}, {"a?c", "a.c"}, {"*a*b*c", "xaxbxcxc"},
		{"**", ""}, {"*?", "."}, {"res://*", "res://x"}, {"ß*", "SS"}, {"*", "\x00"}, {"?", "é"},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, pattern, s string) {
		if !utf8.ValidString(pattern) || !utf8.ValidString(s) {
			return // Godot's strings hold code points, not bytes
		}
		p, r := []rune(pattern), []rune(s)
		// The reference takes exponential time on many stars.
		if len(p) > 24 || len(r) > 48 || strings.Count(pattern, "*") > 6 {
			return
		}
		want := len(p) > 0 && len(r) > 0 && godotWildcard(p, r)
		if got := matchn(pattern, s); got != want {
			t.Fatalf("matchn(%q, %q) = %v, Godot's gives %v", pattern, s, got, want)
		}
	})
}

func FuzzSplitFilter(f *testing.F) {
	f.Add("tests/*, addons/gut/*,,  *.md ")
	f.Add(" , \t,")
	f.Fuzz(func(t *testing.T, filter string) {
		ex := SplitFilter(filter)
		for _, p := range ex {
			if p == "" || p != stripEdges(p) || strings.Contains(p, ",") {
				t.Fatalf("pattern %q", p)
			}
		}
		// Written back as a filter, it reads the same.
		if again := SplitFilter(ex.Filter()); !slices.Equal(again, ex) {
			t.Fatalf("SplitFilter(%q) = %q, then %q", filter, ex, again)
		}
	})
}
