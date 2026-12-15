package analyze

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

// compatCall is a ClassDB::add_compatibility_class("Old", "New") call.
var compatCall = regexp.MustCompile(`ClassDB::add_compatibility_class\(\s*"([A-Za-z_][A-Za-z0-9_]*)"\s*,\s*"([A-Za-z_][A-Za-z0-9_]*)"\s*\)`)

// CompatibilityClasses reads the compatibility classes a Godot source tree
// registers: ClassDB::add_compatibility_class("Old", "New") calls, by old
// name. They are the names of classes Godot 3 had, which the 4.x runtime
// still loads: a scene or resource that declares type="OpenSimplexNoise", or
// ClassDB.instantiate("OpenSimplexNoise"), gets a FastNoiseLite.
//
// It reads the C++ sources an export template builds: not the editor, tests,
// thirdparty or a module's editor/ folder. Calls behind DISABLE_DEPRECATED or
// a disabled feature (NAVIGATION_3D_DISABLED, ...) count too: the template
// gdslim builds keeps deprecated code, and a class kept by its new name keeps
// its feature. A call whose new name is not in db is left out: the runtime
// cannot instantiate it either (ClippedCamera3D, for one, is gone in 4.8).
// An old name mapped to two new ones is an error.
func CompatibilityClasses(src fs.FS, db ClassDB) (map[string]string, error) {
	compat := map[string]string{}
	err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "editor", "tests", "thirdparty", "doc", "bin":
				if p != "." {
					return fs.SkipDir
				}
			}
			if strings.HasPrefix(d.Name(), ".") && p != "." {
				return fs.SkipDir
			}
			return nil
		}
		if s := suffix(p); s != ".cpp" && s != ".h" && s != ".mm" {
			return nil
		}
		text, err := fs.ReadFile(src, p)
		if err != nil {
			return err
		}
		for _, m := range compatCall.FindAllSubmatch(text, -1) {
			old, now := string(m[1]), string(m[2])
			if _, ok := db[now]; !ok {
				continue // the runtime resolves it to nothing
			}
			if prev, ok := compat[old]; ok && prev != now {
				return fmt.Errorf("%s: compatibility class %s maps to both %s and %s", path.Clean(p), old, prev, now)
			}
			compat[old] = now
		}
		return nil
	})
	return compat, err
}

// MarshalCompatibilityClasses encodes a compatibility class table one entry
// to a line, sorted by old name.
func MarshalCompatibilityClasses(compat map[string]string) ([]byte, error) {
	var b strings.Builder
	b.WriteString("{\n")
	names := slices.Sorted(maps.Keys(compat))
	for i, old := range names {
		k, err := json.Marshal(old)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(compat[old])
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, " %s: %s", k, v)
		if i < len(names)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("}\n")
	return []byte(b.String()), nil
}
