package analyze

import (
	"encoding/json"
	"slices"
)

// Class is one engine class in a Godot version's class tree.
type Class struct {
	Parent string `json:"parent"`
	// Core is true for classes the engine registers itself, as opposed to
	// ones that come from an extension.
	Core bool `json:"core"`
}

// ClassDB is a Godot version's class tree, as spike/scripts/dump_classdb.gd
// writes it.
type ClassDB map[string]Class

// LoadClassDB parses a class tree written by dump_classdb.gd.
func LoadClassDB(data []byte) (ClassDB, error) {
	var db ClassDB
	if err := json.Unmarshal(data, &db); err != nil {
		return nil, err
	}
	return db, nil
}

// alwaysKept are the classes the editor keeps whatever the project uses,
// with every class that inherits from them.
var alwaysKept = []string{"Font", "InputEvent", "ShaderInclude", "StyleBox", "Window"}

// DisabledClasses returns, sorted, the classes a build profile disables, by
// the editor's rules (EditorBuildProfileManager::_detect_from_project):
//
//  1. keep the used classes, alwaysKept and everything inheriting from them;
//  2. keep each kept class's ancestors and declared dependencies, and theirs
//     (the editor does one pass; following dependencies of dependencies is
//     safer);
//  3. disable each core Node or Resource class that is not kept but whose
//     parent is: disabling a class disables everything below it.
//
// Names that are not in db are ignored.
func DisabledClasses(used map[string]struct{}, db ClassDB, deps map[string][]string) []string {
	return disabledClasses(KeptClasses(used, db, deps), db)
}

// KeptClasses returns the classes rules 1 and 2 of DisabledClasses keep.
func KeptClasses(used map[string]struct{}, db ClassDB, deps map[string][]string) map[string]bool {
	children := map[string][]string{}
	for name, c := range db {
		children[c.Parent] = append(children[c.Parent], name)
	}

	var todo []string
	for name := range used {
		todo = append(todo, name)
	}
	seen := map[string]bool{}
	for _, root := range alwaysKept {
		todo = append(todo, root)
		for stack := []string{root}; len(stack) > 0; {
			kids := children[stack[len(stack)-1]]
			stack = stack[:len(stack)-1]
			for _, k := range kids {
				if !seen[k] {
					seen[k] = true
					stack = append(stack, k)
					todo = append(todo, k)
				}
			}
		}
	}

	keep := map[string]bool{}
	for len(todo) > 0 {
		name := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for name != "" && !keep[name] {
			c, ok := db[name]
			if !ok {
				break
			}
			keep[name] = true
			todo = append(todo, deps[name]...)
			name = c.Parent
		}
	}
	return keep
}

func disabledClasses(keep map[string]bool, db ClassDB) []string {
	var disabled []string
	for name, c := range db {
		if c.Core && !keep[name] && (c.Parent == "" || keep[c.Parent]) &&
			(db.isA(name, "Node") || db.isA(name, "Resource")) {
			disabled = append(disabled, name)
		}
	}
	slices.Sort(disabled)
	return disabled
}

// isA reports whether name is base or inherits from it.
func (db ClassDB) isA(name, base string) bool {
	for seen := 0; name != "" && seen <= len(db); seen++ {
		if name == base {
			return true
		}
		name = db[name].Parent
	}
	return false
}

// BuildProfile is a Godot feature build profile (.gdbuild).
type BuildProfile struct {
	Type                 string          `json:"type"`
	DisabledClasses      []string        `json:"disabled_classes"`
	DisabledBuildOptions map[string]bool `json:"disabled_build_options"`
}

// NewBuildProfile returns a profile that disables the given classes and sets
// the given build options.
func NewBuildProfile(disabled []string, options map[string]bool) BuildProfile {
	if disabled == nil {
		disabled = []string{}
	}
	if options == nil {
		options = map[string]bool{}
	}
	return BuildProfile{Type: "build_profile", DisabledClasses: disabled, DisabledBuildOptions: options}
}

// Marshal encodes the profile as the spike does: tab-indented JSON.
func (p BuildProfile) Marshal() ([]byte, error) {
	return json.MarshalIndent(p, "", "\t")
}
