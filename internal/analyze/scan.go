// Package analyze finds the engine classes a Godot project uses.
//
// The scan follows spike/scripts/gen_build_profile.py. It reads text, so it
// over-detects: a class name in a script's string still counts, whatever
// the string is for. Keeping an unused class costs bytes; dropping a used
// one breaks the game. A script's comments are the exception (see
// blankComments): nothing at run time reads them.
package analyze

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// rsrcMagic starts every binary Godot resource.
var rsrcMagic = []byte("RSRC")

// rsrcToken is a run that could be a class name in a binary resource. Binary
// resources store class names as plain ASCII.
var rsrcToken = regexp.MustCompile(`[A-Z][A-Za-z0-9_]{2,}`)

// resourceBytes returns a file's bytes as the resource loader reads them: a
// compressed resource (RSCC) as the plain one (RSRC) it holds, any other file
// as it is. A compressed resource that cannot be read is an error naming the
// file: the classes it names are unknown, and a profile that guessed could
// disable one.
func resourceBytes(p string, data []byte) ([]byte, error) {
	if !bytes.HasPrefix(data, rsccMagic) {
		return data, nil
	}
	body, err := DecompressRSCC(data, maxResourceSize)
	if err != nil {
		return nil, fmt.Errorf("%s: %w; gdslim cannot tell which classes it names, so it makes no profile", p, err)
	}
	return append(slices.Clip(rsrcMagic), body...), nil
}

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
// does is a different name, so it is skipped whole. Words in strings count;
// words in comments don't (see blankComments).
func ScriptIdentifiers(text []byte) []string {
	return names(scriptIdentifiers(blankComments(decodeLossy(text))))
}

// blankComments returns GDScript source with each comment, from its '#' up to
// the end of its line, turned into spaces: every other byte, each line end
// included, stays where it was, so offsets and lines in the result are the
// source's.
//
// A comment is what GDScript's tokenizer skips as one (Godot 4.8,
// GDScriptTokenizerText::_skip_whitespace): a '#' outside a string, up to the
// next line feed. Documentation comments (##) and #region lines are
// comments too. Nothing in an exported game reads them, so a class or member
// named only there is not used.
//
// Strings are read as the tokenizer reads them (GDScriptTokenizerText::
// string), so a '#' inside one starts no comment:
//   - a string starts at " or ' wherever one stands outside a string and a
//     comment (after r, &, ^, $ or % too) and ends at the next same quote;
//   - three of the quote start a string that ends at the next three;
//   - a backslash takes the character after it along, so \" ends nothing.
//     A raw string (r"...") reads \" and \\ the same way and no other
//     escape, which ends it at the same place;
//   - a line end ends no string, of either kind.
//
// A string that never ends runs to the end of the source: GDScript refuses
// such a script, and nothing after the quote is blanked.
func blankComments(s string) string {
	var out []byte // a copy of s, made at the first comment
	for i := 0; i < len(s); {
		switch s[i] {
		case '#':
			end := len(s)
			if n := strings.IndexByte(s[i:], '\n'); n >= 0 {
				end = i + n
			}
			if out == nil {
				out = []byte(s)
			}
			for ; i < end; i++ {
				out[i] = ' '
			}
		case '"', '\'':
			i = stringEnd(s, i)
		default:
			i++
		}
	}
	if out == nil {
		return s
	}
	return string(out)
}

// stringEnd returns the offset after the GDScript string that starts with
// the quote at s[at], or len(s) if it never ends.
func stringEnd(s string, at int) int {
	quote := s[at]
	i := at + 1
	multiline := i+1 < len(s) && s[i] == quote && s[i+1] == quote
	if multiline {
		i += 2
	}
	for i < len(s) {
		switch s[i] {
		case '\\':
			// The escaped character is never the end. Past one that is no
			// quote or backslash, a raw string goes on the same.
			i += 2
		case quote:
			i++
			if !multiline {
				return i
			}
			if i+1 < len(s) && s[i] == quote && s[i+1] == quote {
				return i + 2
			}
		default:
			i++
		}
	}
	return len(s)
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

// quoted reports whether a name in a script is a whole string: "Name" or
// 'Name', also as a StringName (&"Name").
func quoted(text string, sp span) bool {
	end := sp.at + len(sp.name)
	if sp.at == 0 || end >= len(text) {
		return false
	}
	q := text[sp.at-1]
	return (q == '"' || q == '\'') && text[end] == q
}

// lines counts the lines of a text up to offsets asked in increasing order.
type lines struct {
	text       string
	from, line int
}

func newLines(text string) *lines { return &lines{text: text, line: 1} }

// of returns the line, from 1, of the character at offset i.
func (l *lines) of(i int) int {
	l.line += strings.Count(l.text[l.from:i], "\n")
	l.from = i
	return l.line
}

// builtinScript is the source of a script saved inside a scene or resource,
// and the offset in the file each of its bytes comes from.
type builtinScript struct {
	source string
	at     []int
}

// scriptSource starts a built-in script's source in a text scene or resource.
var scriptSource = regexp.MustCompile(`(?m)^script/source\s*=\s*"`)

// builtinScripts returns the built-in scripts of a text scene or resource:
// each script/source property, unescaped. A string Godot couldn't read ends
// the search.
func builtinScripts(text string) []builtinScript {
	var found []builtinScript
	for _, loc := range scriptSource.FindAllStringIndex(text, -1) {
		var at []int
		source, _, ok := unquoteAt(text, loc[1]-1, &at)
		if !ok {
			break
		}
		found = append(found, builtinScript{source, at})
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

// Classes are the engine's class names, as the scan matches them.
type Classes struct {
	// Is reports whether a name is an engine class; it filters names found
	// in scripts and binary resources, which are mostly not classes.
	Is func(string) bool
	// Compat maps the old names the runtime still resolves to their classes
	// (ClassDB::add_compatibility_class): OpenSimplexNoise to FastNoiseLite.
	Compat map[string]string
}

// UsedClasses returns the classes a project names. Declared types are kept as
// written, and with the class an old name stands for (see ClassSources).
// excluded holds the paths the export leaves out, from CompileExcludes.
func UsedClasses(project fs.FS, classes Classes, excluded Excludes) (map[string]struct{}, error) {
	sources, err := ClassSources(project, classes, excluded)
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
// then a whole file, then an imported file in the project data folder.
func (s Source) rank(dataDir string) int {
	switch {
	case strings.HasPrefix(s.Path, dataDir+"/"):
		return 2
	case s.Line == 0:
		return 1
	}
	return 0
}

// ClassSources returns the classes UsedClasses does, each with the place a
// report should point at: the best ranked, and of those the first in path
// order, then line order.
//
// It reads the files the editor would (see walkProject), and of the project
// data folder (.godot) only the imported files of the sources it reads, as
// their .import files name them. The rest of .godot is the editor's and the
// export's caches, which also hold files the export leaves out. Built-in
// scripts (script/source in a text scene or resource) are read as scripts.
// A script's comments are not read (see blankComments); its strings are.
//
// An old class name (classes.Compat) also keeps the class it stands for
// where the runtime would instantiate it: a declared type, a binary
// resource, and in a script a string (ClassDB.instantiate("Spatial")).
// GDScript doesn't resolve old names as identifiers, so a script's are
// checked only when the name is no longer a class: Viewport and Light2D are
// still (abstract) classes, so only "Viewport" in quotes stands for
// SubViewport.
func ClassSources(project fs.FS, classes Classes, excluded Excludes) (map[string]Source, error) {
	dataDir := projectDataDir(project)
	sources := map[string]Source{}
	add1 := func(name string, at Source) {
		old, ok := sources[name]
		// WalkDir visits main/menu.gd before main.gd, so compare full paths.
		earlier := at.Path < old.Path || at.Path == old.Path && at.Line < old.Line
		if r, oldR := at.rank(dataDir), old.rank(dataDir); !ok || r < oldR || r == oldR && earlier {
			sources[name] = at
		}
	}
	// addNamed adds a name found where the runtime instantiates it, and the
	// class it stands for if it is an old name.
	addNamed := func(name string, at Source) {
		add1(name, at)
		if now, ok := classes.Compat[name]; ok {
			add1(now, at)
		}
	}
	// add adds the names found in text, a file's or a built-in script's;
	// lineOf gives the line of the file each offset in text is on.
	add := func(p, text string, found []span, script bool, lineOf func(int) int) {
		for _, sp := range found {
			at := Source{p, lineOf(sp.at)}
			switch {
			case !script:
				addNamed(sp.name, at)
			case classes.Is(sp.name):
				add1(sp.name, at)
				if quoted(text, sp) {
					addNamed(sp.name, at)
				}
			case classes.Compat[sp.name] != "":
				addNamed(sp.name, at)
			}
		}
	}
	// Binary resources, plain or compressed: imported files, and importer
	// output next to its source, such as .translation files.
	addBinary := func(p string, data []byte) error {
		data, err := resourceBytes(p, data)
		if err != nil {
			return err
		}
		for _, name := range RSRCTokens(data) {
			if classes.Is(name) || classes.Compat[name] != "" {
				addNamed(name, Source{Path: p})
			}
		}
		return nil
	}
	imported := map[string]bool{}
	err := walkProject(project, dataDir, excluded, func(p string) error {
		data, err := fs.ReadFile(project, p)
		if err != nil {
			return err
		}
		if err := addBinary(p, data); err != nil {
			return err
		}
		// Each file's own resource type counts too, as in the editor.
		ext := strings.ToLower(suffix(p))
		switch ext {
		case ".tscn", ".tres":
			if ext == ".tscn" {
				add1("PackedScene", Source{Path: p})
			}
			text := decodeLossy(data)
			add(p, text, typeDeclarations(text), false, newLines(text).of)
			for _, b := range builtinScripts(text) {
				lines := newLines(text)
				source := blankComments(b.source)
				add(p, source, scriptIdentifiers(source), true, func(i int) int { return lines.of(b.at[i]) })
			}
		case ".import":
			values := ConfigValues(data)
			for _, f := range importedFiles(values, dataDir) {
				imported[f] = true
			}
			for _, name := range importerClasses(values) {
				add1(name, Source{Path: p})
			}
			fallthrough
		case ".godot":
			text := decodeLossy(data)
			add(p, text, typeDeclarations(text), false, newLines(text).of)
		case ".gd":
			add1("GDScript", Source{Path: p})
			text := blankComments(decodeLossy(data))
			add(p, text, scriptIdentifiers(text), true, newLines(text).of)
		}
		return nil
	})
	if err != nil {
		return sources, err
	}
	// Read imported files in path order for deterministic errors.
	for _, p := range slices.Sorted(maps.Keys(imported)) {
		info, err := fs.Stat(project, p)
		if errors.Is(err, fs.ErrNotExist) {
			continue // not imported yet
		}
		if err != nil {
			return sources, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		data, err := fs.ReadFile(project, p)
		if err != nil {
			return sources, err
		}
		if err := addBinary(p, data); err != nil {
			return sources, err
		}
	}
	return sources, nil
}

// importerClasses returns the classes an import's output holds besides the
// type its .import file declares. A project that was never imported has no
// output to read, only the .import file, which names the importer and its
// options; the export imports it first, so the output's classes are needed.
//
// In Godot 4.8:
//   - the CSV translation importer writes one Translation per locale next to
//     the source, compressed to an OptimizedTranslation unless its compress
//     option is Disabled (0). Auto (1, the default) compresses when the file
//     has no context or plural columns; this keeps OptimizedTranslation
//     whenever it may.
//   - the Ogg Vorbis importer writes an AudioStreamOggVorbis that holds its
//     data in an OggPacketSequence.
//
// Other importers' outputs are only known once imported: a fresh clone's
// imported 3D scenes, for one, are read only after an import (they are
// compressed resources; see DecompressRSCC).
func importerClasses(values map[string]string) []string {
	switch settingValue(values["remap/importer"]) {
	case "csv_translation":
		switch values["params/compress"] {
		case "0", "false":
			return nil
		}
		return []string{"OptimizedTranslation"}
	case "oggvorbisstr":
		return []string{"OggPacketSequence"}
	}
	return nil
}

// importedFiles returns the files in the project data folder's imported/ an
// .import file names: its [remap] path, one per feature (path.s3tc, ...), and
// [deps] dest_files.
func importedFiles(values map[string]string, dataDir string) []string {
	var found []string
	for name, value := range values {
		if name != "remap/path" && !strings.HasPrefix(name, "remap/path.") && name != "deps/dest_files" {
			continue
		}
		for _, p := range resPaths(value) {
			if strings.HasPrefix(p, dataDir+"/imported/") {
				found = append(found, p)
			}
		}
	}
	return found
}

// projectDataDir is the folder the editor keeps its caches and imported files
// in: .godot, or godot when project.godot sets
// application/config/use_hidden_project_data_directory to false.
func projectDataDir(project fs.FS) string {
	text, err := fs.ReadFile(project, "project.godot")
	if err == nil && settingValue(ConfigValues(text)["application/config/use_hidden_project_data_directory"]) == false {
		return "godot"
	}
	return ".godot"
}

// walkProject calls visit with each file of the project the editor's file
// system holds (EditorFileSystem::_scan_new_dir), in directory walk order: it skips
// hidden folders, the project data folder, and any folder that holds a
// .gdignore file or another project. The export reads the same file system,
// so it ships none of them. Hidden files are kept: the editor lists them on
// Windows, and over-detecting is safe. It also skips the paths the export
// leaves out (excluded); an .import file goes with its source.
func walkProject(project fs.FS, dataDir string, excluded Excludes, visit func(p string) error) error {
	return fs.WalkDir(project, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || p == dataDir || hasFile(project, p, ".gdignore") || hasFile(project, p, "project.godot") {
				return fs.SkipDir
			}
			return nil
		}
		source := p
		if strings.ToLower(suffix(p)) == ".import" {
			source = p[:len(p)-len(".import")]
		}
		if !d.Type().IsRegular() || isExcluded(source, excluded) {
			return nil
		}
		return visit(p)
	})
}

func hasFile(project fs.FS, dir, name string) bool {
	info, err := fs.Stat(project, dir+"/"+name)
	return err == nil && !info.IsDir()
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
