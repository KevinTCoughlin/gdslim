// Package analyze finds the engine classes a Godot project uses.
//
// The scan follows spike/scripts/gen_build_profile.py. It reads text, so it
// over-detects: a class name in a script comment still counts. Keeping an
// unused class costs bytes; dropping a used one breaks the game.
package analyze

import (
	"bytes"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// rsrcMagic starts every binary Godot resource.
var rsrcMagic = []byte("RSRC")

// rsrcToken is a run that could be a class name in a binary resource. Binary
// resources store class names as plain ASCII.
var rsrcToken = regexp.MustCompile(`[A-Z][A-Za-z0-9_]{2,}`)

// TypeDeclarations returns each NAME in `type="NAME"` in a text scene,
// resource, .import or project file. `type` must start a word: `script_type`
// does not count.
func TypeDeclarations(text []byte) []string {
	return names(typeDeclarations(decodeLossy(text)))
}

// span is a name found in text, and the byte offset it starts at.
type span struct {
	name string
	at   int
}

func names(spans []span) []string {
	out := make([]string, len(spans))
	for i, sp := range spans {
		out[i] = sp.name
	}
	return out
}

func typeDeclarations(s string) []span {
	const key = `type="`
	var found []span
	for i := 0; ; {
		j := strings.Index(s[i:], key)
		if j < 0 {
			return found
		}
		start := i + j
		i = start + len(key)
		if r, _ := utf8.DecodeLastRuneInString(s[:start]); start > 0 && isWordRune(r) {
			continue
		}
		end := i
		for end < len(s) && isIdentByte(s[end], end == i) {
			end++
		}
		if end > i && end < len(s) && s[end] == '"' {
			found = append(found, span{s[i:end], i})
			i = end + 1
		}
	}
}

// ScriptIdentifiers returns each identifier in GDScript source that could name
// an engine class: ASCII letters, digits and underscores, starting with an
// uppercase letter. GDScript identifiers may contain other letters; one that
// does is a different name, so it is skipped whole.
func ScriptIdentifiers(text []byte) []string {
	return names(scriptIdentifiers(decodeLossy(text)))
}

func scriptIdentifiers(s string) []span {
	var found []span
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if !isWordRune(r) {
			i += n
			continue
		}
		start, ascii := i, true
		for i < len(s) {
			r, n = utf8.DecodeRuneInString(s[i:])
			if !isWordRune(r) {
				break
			}
			ascii = ascii && r < utf8.RuneSelf
			i += n
		}
		if ascii && s[start] >= 'A' && s[start] <= 'Z' {
			found = append(found, span{s[start:i], start})
		}
	}
	return found
}

// RSRCTokens returns the runs in a binary resource that could be class names.
// It returns nil when data is not a binary resource.
func RSRCTokens(data []byte) []string {
	if !bytes.HasPrefix(data, rsrcMagic) {
		return nil
	}
	found := rsrcToken.FindAll(data, -1)
	names := make([]string, len(found))
	for i, b := range found {
		names[i] = string(b)
	}
	return names
}

// UsedClasses returns the classes a project names. isClass reports whether a
// name is an engine class; it filters names found in scripts and binary
// resources, which are mostly not classes. Declared types are kept as written.
// excluded holds the paths the export leaves out, from CompileExcludes.
func UsedClasses(project fs.FS, isClass func(string) bool, excluded []*regexp.Regexp) (map[string]struct{}, error) {
	sources, err := ClassSources(project, isClass, excluded)
	used := make(map[string]struct{}, len(sources))
	for name := range sources {
		used[name] = struct{}{}
	}
	return used, err
}

// Source is a place a project names a class.
type Source struct {
	Path string `json:"path"`
	// Line counts from 1. 0 is the file as a whole: its own resource type, or
	// a binary resource.
	Line int `json:"line,omitempty"`
}

// rank orders places to show a developer: a line of the project's own text,
// then a whole file, then the editor's .godot cache.
func (s Source) rank() int {
	switch {
	case strings.HasPrefix(s.Path, ".godot/"):
		return 2
	case s.Line == 0:
		return 1
	}
	return 0
}

// ClassSources returns the classes UsedClasses does, each with the place a
// report should point at: the best ranked, and of those the first in path
// order, then line order.
func ClassSources(project fs.FS, isClass func(string) bool, excluded []*regexp.Regexp) (map[string]Source, error) {
	sources := map[string]Source{}
	add1 := func(name string, at Source) {
		if old, ok := sources[name]; !ok || at.rank() < old.rank() {
			sources[name] = at
		}
	}
	add := func(p, text string, found []span, filter bool) {
		line, from := 1, 0
		for _, sp := range found {
			if filter && !isClass(sp.name) {
				continue
			}
			line += strings.Count(text[from:sp.at], "\n")
			from = sp.at
			add1(sp.name, Source{p, line})
		}
	}
	err := fs.WalkDir(project, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() || p == "." || isExcluded(p, excluded) {
			return nil
		}
		data, err := fs.ReadFile(project, p)
		if err != nil {
			return err
		}
		// Imported files in .godot/imported, and importer output next to its
		// source, are binary resources.
		for _, name := range RSRCTokens(data) {
			if isClass(name) {
				add1(name, Source{Path: p})
			}
		}
		if strings.HasPrefix(p, ".godot/") {
			return nil
		}
		// Each file's own resource type counts too, as in the editor.
		switch suffix(p) {
		case ".tscn":
			add1("PackedScene", Source{Path: p})
			text := decodeLossy(data)
			add(p, text, typeDeclarations(text), false)
		case ".tres", ".import", ".godot":
			text := decodeLossy(data)
			add(p, text, typeDeclarations(text), false)
		case ".gd":
			add1("GDScript", Source{Path: p})
			text := decodeLossy(data)
			add(p, text, scriptIdentifiers(text), true)
		}
		return nil
	})
	return sources, err
}

// CompileExcludes compiles patterns for slash-separated paths relative to the
// project. Each must match a whole path, like Python's re.fullmatch.
func CompileExcludes(patterns []string) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, len(patterns))
	for i, p := range patterns {
		re, err := regexp.Compile(`^(?:` + p + `)$`)
		if err != nil {
			return nil, err
		}
		out[i] = re
	}
	return out, nil
}

func isExcluded(p string, excluded []*regexp.Regexp) bool {
	for _, re := range excluded {
		if re.MatchString(p) {
			return true
		}
	}
	return false
}

// suffix is a file's extension as Python's PurePath.suffix gives it: a name
// that only starts with a dot, such as ".gd", has none.
func suffix(p string) string {
	base := path.Base(p)
	if i := strings.LastIndexByte(base, '.'); i > 0 {
		return base[i:]
	}
	return ""
}

// decodeLossy drops bytes that are not UTF-8, as the spike's
// read_text(errors="ignore") does.
func decodeLossy(b []byte) string {
	return strings.ToValidUTF8(string(b), "")
}

// isWordRune matches the word characters of the spike's Python regular
// expressions: Unicode letters and numbers, and underscore.
func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r)
}

func isIdentByte(c byte, first bool) bool {
	return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || !first && c >= '0' && c <= '9'
}
