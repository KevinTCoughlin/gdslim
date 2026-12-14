package analyze

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
)

// The spike's Python patterns, with Python's Unicode \w and \s spelled out:
// Go's are ASCII-only.
const (
	pyWord  = `[\p{L}\p{N}_]`
	pySpace = `[\t\n\v\f\r\x1c-\x1f \x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]`
)

var (
	dependencyCall = regexp.MustCompile(`ADD_CLASS_DEPENDENCY\("([A-Za-z0-9_]+)"\)`)
	classDecl      = regexp.MustCompile(`GDCLASS\((` + pyWord + `+),` + pySpace + `*` + pyWord + `+\)`)
)

// DependencyCalls returns the class named in each ADD_CLASS_DEPENDENCY("Name")
// call in Godot C++ source.
func DependencyCalls(src []byte) []string {
	var names []string
	for _, m := range dependencyCall.FindAllStringSubmatch(decodeLossy(src), -1) {
		names = append(names, m[1])
	}
	return names
}

// FirstClassDecl returns the class declared by the first GDCLASS(Name, Parent)
// in Godot C++ source: the file's main class.
func FirstClassDecl(src []byte) (string, bool) {
	m := classDecl.FindStringSubmatch(decodeLossy(src))
	if m == nil {
		return "", false
	}
	return m[1], true
}

// ClassDependencies reads the ADD_CLASS_DEPENDENCY table from a Godot source
// tree: for each class, the classes it declares it needs. A call in foo.cpp
// belongs to the first class declared in foo.h, or in foo.cpp when there is no
// header. Each list is sorted and has no duplicates.
func ClassDependencies(src fs.FS) (map[string][]string, error) {
	deps := map[string][]string{}
	err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(p, ".cpp") {
			return nil
		}
		text, err := fs.ReadFile(src, p)
		if err != nil {
			return err
		}
		found := DependencyCalls(text)
		if len(found) == 0 {
			return nil
		}
		declText := text
		if header, err := fs.ReadFile(src, headerFor(p)); err == nil {
			declText = header
		}
		if class, ok := FirstClassDecl(declText); ok {
			deps[class] = append(deps[class], found...)
		}
		return nil
	})
	for class, list := range deps {
		slices.Sort(list)
		deps[class] = slices.Compact(list)
	}
	return deps, err
}

// headerFor is the header next to a C++ file, as Python's with_suffix(".h")
// names it.
func headerFor(p string) string {
	if suffix(p) == ".cpp" {
		return strings.TrimSuffix(p, ".cpp") + ".h"
	}
	return p + ".h"
}
