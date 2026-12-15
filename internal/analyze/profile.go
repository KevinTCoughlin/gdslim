package analyze

import (
	"encoding/json"
	"maps"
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
	return disabledClasses(KeptClasses(used, db, deps, Reach{}), db)
}

// KeptClasses returns the classes rules 1 and 2 of DisabledClasses keep,
// and those the kept classes' members reach (see KeepReasons).
func KeptClasses(used map[string]struct{}, db ClassDB, deps map[string][]string, reach Reach) map[string]bool {
	keep := map[string]bool{}
	for name := range KeepReasons(used, db, deps, reach) {
		keep[name] = true
	}
	return keep
}

// Why is why a build keeps a class. How is "used" (the project names it),
// "always" (the editor keeps it whatever the project uses), "ancestor" (Of
// inherits from it), "dependency" (Of depends on it) or "member" (Of's
// member Member uses it, and scripts may call or read that member).
type Why struct {
	How    string
	Of     string
	Member string
}

// KeepReasons returns the classes KeptClasses does, each with the shortest
// reason: a breadth-first walk from the used classes, then the always-kept
// ones, to each class's parent and declared dependencies, and to the classes
// its members use (reach.Members) that scripts name (reach.Named), until
// nothing new is added. A kept class's inherited members are its ancestors'
// own, and ancestors are kept, so they are followed too.
func KeepReasons(used map[string]struct{}, db ClassDB, deps map[string][]string, reach Reach) map[string]Why {
	children := map[string][]string{}
	for name, c := range db {
		children[c.Parent] = append(children[c.Parent], name)
	}
	reasons := map[string]Why{}
	var queue []string
	visit := func(name string, why Why) {
		if _, ok := db[name]; !ok {
			return
		}
		if _, ok := reasons[name]; !ok {
			reasons[name] = why
			queue = append(queue, name)
		}
	}
	names := make([]string, 0, len(used))
	for name := range used {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		visit(name, Why{How: "used"})
	}
	seen := map[string]bool{}
	for _, root := range alwaysKept {
		visit(root, Why{How: "always"})
		// Every descendant, even below a class already kept as used. seen
		// stops a loop in a malformed tree.
		for stack := []string{root}; len(stack) > 0; {
			kids := slices.Sorted(slices.Values(children[stack[len(stack)-1]]))
			stack = stack[:len(stack)-1]
			for _, k := range kids {
				if !seen[k] {
					seen[k] = true
					stack = append(stack, k)
					visit(k, Why{How: "always"})
				}
			}
		}
	}
	for i := 0; i < len(queue); i++ {
		name := queue[i]
		visit(db[name].Parent, Why{How: "ancestor", Of: name})
		for _, d := range deps[name] {
			visit(d, Why{How: "dependency", Of: name})
		}
		members := reach.Members[name]
		for _, m := range slices.Sorted(maps.Keys(members)) {
			if reach.Named == nil || reach.Named(m) {
				for _, c := range members[m] {
					visit(c, Why{How: "member", Of: name, Member: m})
				}
			}
		}
	}
	return reasons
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
