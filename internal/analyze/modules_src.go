package analyze

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Module is one engine module of a Godot version, as its source declares it.
type Module struct {
	// Classes are the classes the module's sources declare (GDCLASS) that
	// are in the class tree, outside its editor/ and tests/ folders.
	Classes []string `json:"classes,omitempty"`
	// Requires are the modules it cannot build without, and Uses the ones it
	// builds against when they are enabled: the module_add_dependencies calls
	// in config.py, required and optional.
	Requires []string `json:"requires,omitempty"`
	Uses     []string `json:"uses,omitempty"`
	// DisabledByDefault: config.py's is_enabled() returns False.
	DisabledByDefault bool `json:"disabled_by_default,omitempty"`
}

var (
	anyClassDecl = regexp.MustCompile(`\bGDCLASS\(\s*([A-Za-z_][A-Za-z0-9_]*)\s*,`)
	// module_add_dependencies("name", ["a", "b"]) or (..., True) for
	// optional ones, as config.py's can_build calls it.
	moduleDeps    = regexp.MustCompile(`module_add_dependencies\(\s*"([A-Za-z0-9_]+)"\s*,\s*\[([^\]]*)\]\s*(?:,\s*(?:optional\s*=\s*)?(True|False))?\s*\)`)
	quotedName    = regexp.MustCompile(`"([A-Za-z0-9_]+)"`)
	notEnabledDef = regexp.MustCompile(`(?m)^def is_enabled\(\):\s*(?:#[^\n]*\n\s*)*return False\b`)
)

// isModuleDir reports whether dir is a module as SCons detects one
// (methods.is_module): it holds register_types.h, SCsub and config.py.
func isModuleDir(src fs.FS, dir string) bool {
	for _, f := range []string{"register_types.h", "SCsub", "config.py"} {
		if info, err := fs.Stat(src, path.Join(dir, f)); err != nil || info.IsDir() {
			return false
		}
	}
	return true
}

// ModuleTable reads the modules of a Godot source tree (modules/*), each with
// the classes in db its sources declare and its dependencies. Lists are
// sorted and have no duplicates. A dependency declared for a name that is not
// a module is dropped, as SCons never checks it.
func ModuleTable(src fs.FS, db ClassDB) (map[string]Module, error) {
	entries, err := fs.ReadDir(src, "modules")
	if err != nil {
		return nil, err
	}
	table := map[string]Module{}
	configs := map[string][]byte{}
	for _, e := range entries {
		dir := path.Join("modules", e.Name())
		if !e.IsDir() || !isModuleDir(src, dir) {
			continue
		}
		var m Module
		err := fs.WalkDir(src, dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p != dir && (d.Name() == "editor" || d.Name() == "tests") {
					return fs.SkipDir
				}
				return nil
			}
			if s := suffix(p); s != ".h" && s != ".cpp" {
				return nil
			}
			text, err := fs.ReadFile(src, p)
			if err != nil {
				return err
			}
			for _, match := range anyClassDecl.FindAllSubmatch(text, -1) {
				if name := string(match[1]); db != nil {
					if _, ok := db[name]; ok {
						m.Classes = append(m.Classes, name)
					}
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		config, err := fs.ReadFile(src, path.Join(dir, "config.py"))
		if err != nil {
			return nil, err
		}
		configs[e.Name()] = config
		m.DisabledByDefault = notEnabledDef.Match(config)
		table[e.Name()] = m
	}
	for _, config := range configs {
		for _, call := range moduleDeps.FindAllSubmatch(config, -1) {
			name := string(call[1])
			m, ok := table[name]
			if !ok {
				continue
			}
			for _, dep := range quotedName.FindAllSubmatch(call[2], -1) {
				if _, ok := table[string(dep[1])]; !ok {
					continue
				}
				if bytes.Equal(call[3], []byte("True")) {
					m.Uses = append(m.Uses, string(dep[1]))
				} else {
					m.Requires = append(m.Requires, string(dep[1]))
				}
			}
			table[name] = m
		}
	}
	for name, m := range table {
		for _, list := range []*[]string{&m.Classes, &m.Requires, &m.Uses} {
			slices.Sort(*list)
			*list = slices.Compact(*list)
		}
		table[name] = m
	}
	return table, nil
}

// LoadModuleTable parses a module table written by genmodules.
func LoadModuleTable(data []byte) (map[string]Module, error) {
	var t map[string]Module
	err := json.Unmarshal(data, &t)
	return t, err
}

// MarshalModuleTable encodes a module table one module to a line, sorted by
// name, as the other tables in internal/godotdata are.
func MarshalModuleTable(table map[string]Module) ([]byte, error) {
	names := make([]string, 0, len(table))
	for name := range table {
		names = append(names, name)
	}
	slices.Sort(names)
	var b strings.Builder
	b.WriteString("{\n")
	for i, name := range names {
		m := table[name]
		var fields []string
		for _, f := range []struct {
			key  string
			list []string
		}{{"classes", m.Classes}, {"requires", m.Requires}, {"uses", m.Uses}} {
			if len(f.list) > 0 {
				quoted, err := json.Marshal(f.list)
				if err != nil {
					return nil, err
				}
				fields = append(fields, fmt.Sprintf("%q: %s", f.key, strings.ReplaceAll(string(quoted), `","`, `", "`)))
			}
		}
		if m.DisabledByDefault {
			fields = append(fields, `"disabled_by_default": true`)
		}
		fmt.Fprintf(&b, " %q: {%s}", name, strings.Join(fields, ", "))
		if i < len(names)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("}\n")
	return []byte(b.String()), nil
}
