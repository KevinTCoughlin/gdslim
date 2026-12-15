package analyze

import (
	"crypto/md5"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// importedFixture copies testdata/imports, a project Godot 4.8 imported (its
// .godot/editor caches left out), to a temporary folder and returns it.
func importedFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "imports"))); err != nil {
		t.Fatal(err)
	}
	return dir
}

func staleIn(t *testing.T, dir string, excluded ...string) []Unimported {
	t.Helper()
	ex, err := CompileExcludes(excluded)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := StaleImports(os.DirFS(dir), "4.8", ex)
	if err != nil {
		t.Fatal(err)
	}
	return stale
}

func TestStaleImports(t *testing.T) {
	write := func(t *testing.T, dir, name, text string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(t *testing.T, dir, glob string) {
		t.Helper()
		matches, err := filepath.Glob(filepath.Join(dir, filepath.FromSlash(glob)))
		if err != nil || len(matches) == 0 {
			t.Fatalf("%s matches nothing: %v", glob, err)
		}
		for _, m := range matches {
			if err := os.Remove(m); err != nil {
				t.Fatal(err)
			}
		}
	}
	edit := func(t *testing.T, dir, name, old, new string) {
		t.Helper()
		p := filepath.Join(dir, name)
		data, err := os.ReadFile(p)
		if err != nil || !strings.Contains(string(data), old) {
			t.Fatalf("%s lacks %q: %v", name, old, err)
		}
		if err := os.WriteFile(p, []byte(strings.Replace(string(data), old, new, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	png, err := os.ReadFile(filepath.Join("testdata", "imports", "red.png"))
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		change   func(t *testing.T, dir string)
		excluded []string
		want     []Unimported // nil: up to date
	}{
		{"as Godot left it", func(*testing.T, string) {}, nil, nil},
		{"a new file", func(t *testing.T, dir string) { write(t, dir, "art/green.PNG", string(png)) }, nil,
			[]Unimported{{"art/green.PNG", "never imported: no .import file"}}},
		{"a new file the export leaves out", func(t *testing.T, dir string) { write(t, dir, "art/green.png", string(png)) }, []string{`art/.*`}, nil},
		{"a new file the editor skips", func(t *testing.T, dir string) {
			write(t, dir, "docs/.gdignore", "")
			write(t, dir, "docs/shot.png", string(png))
			write(t, dir, ".github/logo.png", string(png))
			write(t, dir, ".hidden.png", string(png))
			write(t, dir, "notes.txt", "not imported")
		}, nil, nil},
		{"an imported file deleted", func(t *testing.T, dir string) { remove(t, dir, ".godot/imported/blue.png-*.ctex") }, nil,
			[]Unimported{{"blue.png", "its imported file res://.godot/imported/blue.png-4d748ed6429caf8afc2e9d3803eadf6e.ctex is missing"}}},
		{"a translation deleted", func(t *testing.T, dir string) { remove(t, dir, "text.fr.translation") }, nil,
			[]Unimported{{"text.csv", "its imported file res://text.fr.translation is missing"}}},
		{"a source changed", func(t *testing.T, dir string) { write(t, dir, "text.csv", "keys,en\nBYE,Bye\n") }, nil,
			[]Unimported{{"text.csv", "changed since its import"}}},
		{"an imported file changed", func(t *testing.T, dir string) {
			write(t, dir, "text.en.translation", "RSRC")
		}, nil, []Unimported{{"text.csv", "its imported files changed since its import"}}},
		{"no import record", func(t *testing.T, dir string) { remove(t, dir, ".godot/imported/beep.wav-*.md5") }, nil,
			[]Unimported{{"beep.wav", "not imported here: no import record"}}},
		{"an old .import file", func(t *testing.T, dir string) { edit(t, dir, "red.png.import", "uid=", "old_uid=") }, nil,
			[]Unimported{{"red.png", "its .import file has no uid (an older Godot wrote it)"}}},
		{"moved", func(t *testing.T, dir string) {
			edit(t, dir, "red.png.import", `source_file="res://red.png"`, `source_file="res://old/red.png"`)
		}, nil, []Unimported{{"red.png", "moved since its import, from res://old/red.png"}}},
		{"a failed import", func(t *testing.T, dir string) {
			remove(t, dir, ".godot/imported/blue.png-*")
			edit(t, dir, "blue.png.import", "[remap]\n", "[remap]\n\nvalid=false\n")
		}, nil, nil},
		{"kept as it is", func(t *testing.T, dir string) {
			write(t, dir, "raw.png", string(png))
			write(t, dir, "raw.png.import", "[remap]\n\nimporter=\"keep\"\n")
			write(t, dir, "skipped.wav", "")
			write(t, dir, "skipped.wav.import", "[remap]\n\nimporter=\"skip\"\n")
		}, nil, nil},
		// Item 3 of the #5 checklist: no .import files committed, and no
		// imported files, is a project the editor never opened.
		{"never imported, no .import files", func(t *testing.T, dir string) {
			remove(t, dir, "*.import")
			remove(t, dir, "*.translation")
			if err := os.RemoveAll(filepath.Join(dir, ".godot")); err != nil {
				t.Fatal(err)
			}
		}, nil, []Unimported{
			{"beep.wav", "never imported: no .import file"},
			{"blue.png", "never imported: no .import file"},
			{"red.png", "never imported: no .import file"},
			{"text.csv", "never imported: no .import file"},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := importedFixture(t)
			tc.change(t, dir)
			if got := staleIn(t, dir, tc.excluded...); !slices.Equal(got, tc.want) {
				t.Errorf("StaleImports = %q\nwant %q", got, tc.want)
			}
		})
	}
}

// A clone with .import files committed but no .godot: every import is
// missing, and HasImports says the project was never imported.
func TestStaleImportsNeverImported(t *testing.T) {
	dir := importedFixture(t)
	if !HasImports(os.DirFS(dir)) {
		t.Error("HasImports is false for an imported project")
	}
	if err := os.RemoveAll(filepath.Join(dir, ".godot")); err != nil {
		t.Fatal(err)
	}
	if HasImports(os.DirFS(dir)) {
		t.Error("HasImports is true without .godot/imported")
	}
	stale := staleIn(t, dir)
	var paths []string
	for _, u := range stale {
		paths = append(paths, u.Path)
		if !strings.Contains(u.Why, "is missing") && u.Why != "not imported here: no import record" {
			t.Errorf("%s: %s", u.Path, u.Why)
		}
	}
	// The CSV translations sit next to the source, so only its record is gone.
	if want := []string{"beep.wav", "blue.png", "red.png", "text.csv"}; !slices.Equal(paths, want) {
		t.Errorf("stale %q, want %q", paths, want)
	}
}

// With use_hidden_project_data_directory=false the records are in godot/.
func TestStaleImportsVisibleDataFolder(t *testing.T) {
	project := fstest.MapFS{
		"project.godot": {Data: []byte("[application]\nconfig/use_hidden_project_data_directory=false\n")},
		"a.wav":         {Data: []byte("x")},
		"a.wav.import": {Data: []byte("[remap]\nimporter=\"wav\"\nuid=\"uid://a\"\npath=\"res://godot/imported/a.wav-1.sample\"\n" +
			"[deps]\nsource_file=\"res://a.wav\"\ndest_files=[\"res://godot/imported/a.wav-1.sample\"]\n")},
		"godot/imported/a.wav-1.sample":                          {Data: []byte("RSRC")},
		"godot/imported/a.wav-" + md5Hex("res://a.wav") + ".md5": {Data: []byte("source_md5=\"" + md5Hex("x") + "\"\n")},
	}
	stale, err := staleImports(project, map[string]bool{".wav": true}, nil)
	if err != nil || len(stale) != 0 {
		t.Errorf("staleImports = %q, %v", stale, err)
	}
	project["a.wav"] = &fstest.MapFile{Data: []byte("y")}
	if stale, _ := staleImports(project, map[string]bool{".wav": true}, nil); len(stale) != 1 || stale[0].Why != "changed since its import" {
		t.Errorf("staleImports after a change = %q", stale)
	}
}

func FuzzStaleImports(f *testing.F) {
	importFile, err := os.ReadFile(filepath.Join("testdata", "imports", "red.png.import"))
	if err != nil {
		f.Fatal(err)
	}
	record, err := os.ReadFile(filepath.Join("testdata", "imports", ".godot", "imported", "red.png-13f6abb0e0c70056504666ed9c349d99.md5"))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(importFile, record, []byte("png"))
	f.Add([]byte("[remap]\nvalid=false\n"), []byte{}, []byte{})
	f.Add([]byte("[deps]\nuid=\"x\"\nfiles=[\"res://a.png\", \"res://../x\"; \"res://\"]\n"), []byte("source_md5=\"\"\ndest_md5=1"), []byte("x"))
	f.Fuzz(func(t *testing.T, importFile, record, source []byte) {
		project := fstest.MapFS{
			"a.png":        {Data: source},
			"a.png.import": {Data: importFile},
			".godot/imported/a.png-" + md5Hex("res://a.png") + ".md5": {Data: record},
			".godot/imported/a.png-1.ctex":                            {Data: []byte("RSRC")},
		}
		stale, err := staleImports(project, map[string]bool{".png": true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(stale) > 1 || len(stale) == 1 && (stale[0].Path != "a.png" || stale[0].Why == "") {
			t.Fatalf("staleImports = %q", stale)
		}
		// Up to date means what the editor checks holds.
		if len(stale) == 0 {
			values := ConfigValues(importFile)
			if settingValue(values["remap/valid"]) == false || settingValue(values["deps/valid"]) == false {
				return
			}
			for _, k := range []string{"remap/importer", "deps/importer"} {
				if v := settingValue(values[k]); v == "keep" || v == "skip" {
					return
				}
			}
			if !strings.Contains(string(record), md5Hex(string(source))) {
				t.Fatalf("up to date, but the record %q lacks the source's md5", record)
			}
		}
	})
}

func TestResPaths(t *testing.T) {
	got := resPaths(`["res://a.png", "user://b", "res://../c", "res://", "res://d/./e.ctex"] ; "res://f"` + "\n" + `"res://g"`)
	if want := []string{"a.png", "d/e.ctex", "g"}; !slices.Equal(got, want) {
		t.Errorf("resPaths = %q, want %q", got, want)
	}
	if got := resPaths(`"res://a`); got != nil {
		t.Errorf("unclosed: %q", got)
	}
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}
