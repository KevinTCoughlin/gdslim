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
	bindMethods    = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)::_bind_methods\(`)
	classDecl      = regexp.MustCompile(`GDCLASS\((` + pyWord + `+),` + pySpace + `*` + pyWord + `+\)`)
)

// BoundDependencies returns the ADD_CLASS_DEPENDENCY("Name") calls in Godot
// C++ source, by the class that makes them. The macro passes the enclosing
// class's get_class_static(), and the calls sit in Class::_bind_methods, so a
// call belongs to the nearest Class::_bind_methods( before it. Calls with none
// before them are listed under "".
func BoundDependencies(src []byte) map[string][]string {
	text := decodeLossy(src)
	binds := bindMethods.FindAllStringSubmatchIndex(text, -1)
	deps := map[string][]string{}
	for _, call := range dependencyCall.FindAllStringSubmatchIndex(text, -1) {
		owner := ""
		for _, b := range binds {
			if b[1] > call[0] {
				break
			}
			owner = text[b[2]:b[3]]
		}
		deps[owner] = append(deps[owner], text[call[2]:call[3]])
	}
	return deps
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
// tree: for each class, the classes it declares it needs (see
// BoundDependencies). A call outside any _bind_methods belongs to the first
// class declared in the matching header, or in the .cpp when there is none.
// Each list is sorted and has no duplicates.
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
		for owner, found := range BoundDependencies(text) {
			if owner == "" {
				declText := text
				if header, err := fs.ReadFile(src, headerFor(p)); err == nil {
					declText = header
				}
				var ok bool
				if owner, ok = FirstClassDecl(declText); !ok {
					continue
				}
			}
			deps[owner] = append(deps[owner], found...)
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
