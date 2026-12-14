package godotdata

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestVersions(t *testing.T) {
	if got := Versions(); !slices.Equal(got, []string{"4.8"}) {
		t.Errorf("Versions() = %q", got)
	}
}

func TestEveryVersionHasValidData(t *testing.T) {
	for _, v := range Versions() {
		classes, err := ClassDB(v)
		if err != nil {
			t.Fatal(err)
		}
		var db map[string]struct {
			Parent string `json:"parent"`
			Core   bool   `json:"core"`
		}
		if err := json.Unmarshal(classes, &db); err != nil || db["Node"].Parent != "Object" {
			t.Errorf("Godot %s class tree: %v, Node's parent %q", v, err, db["Node"].Parent)
		}
		deps, err := ClassDependencies(v)
		if err != nil {
			t.Fatal(err)
		}
		var table map[string][]string
		if err := json.Unmarshal(deps, &table); err != nil {
			t.Errorf("Godot %s dependencies: %v", v, err)
		}
		for class, list := range table {
			for _, name := range append([]string{class}, list...) {
				if _, ok := db[name]; !ok {
					t.Errorf("Godot %s: dependency table names %q, not in the class tree", v, name)
				}
			}
		}
		checkBuildOptions(t, v, db)
		checkModules(t, v, db)
	}
}

// checkModules checks a version's module table and rules: every module has
// exactly one entry in the rules, and each rule names classes in the class
// tree, build options in the option table, and dependencies the module has.
func checkModules(t *testing.T, v string, db map[string]struct {
	Parent string `json:"parent"`
	Core   bool   `json:"core"`
}) {
	data, err := Modules(v)
	if err != nil {
		t.Fatal(err)
	}
	var table map[string]struct {
		Classes  []string `json:"classes"`
		Requires []string `json:"requires"`
		Uses     []string `json:"uses"`
	}
	if err := json.Unmarshal(data, &table); err != nil || len(table) == 0 {
		t.Fatalf("Godot %s modules: %v, %d modules", v, err, len(table))
	}
	for name, m := range table {
		for _, c := range m.Classes {
			if _, ok := db[c]; !ok {
				t.Errorf("Godot %s: module %s declares %q, not in the class tree", v, name, c)
			}
		}
		for _, d := range append(slices.Clone(m.Requires), m.Uses...) {
			if _, ok := table[d]; !ok {
				t.Errorf("Godot %s: module %s depends on %q, not a module", v, name, d)
			}
		}
	}
	if data, err = ModuleRules(v); err != nil {
		t.Fatal(err)
	}
	var rules struct {
		Leave   map[string]string `json:"leave"`
		Modules map[string]struct {
			Always      string            `json:"always"`
			BuiltUnless string            `json:"built_unless"`
			Classes     []string          `json:"classes"`
			IgnoreUses  map[string]string `json:"ignore_uses"`
		} `json:"modules"`
	}
	if err := json.Unmarshal(data, &rules); err != nil {
		t.Fatalf("Godot %s module rules: %v", v, err)
	}
	optionData, err := BuildOptions(v)
	if err != nil {
		t.Fatal(err)
	}
	var options struct {
		Options []struct {
			ID string `json:"id"`
		} `json:"options"`
	}
	if err := json.Unmarshal(optionData, &options); err != nil {
		t.Fatal(err)
	}
	for name := range table {
		_, left := rules.Leave[name]
		_, ruled := rules.Modules[name]
		if left == ruled {
			t.Errorf("Godot %s: module %s is in leave %v and in modules %v; want exactly one", v, name, left, ruled)
		}
	}
	for name, r := range rules.Modules {
		m, ok := table[name]
		if !ok {
			t.Errorf("Godot %s: rule for %q, not a module", v, name)
		}
		for _, c := range r.Classes {
			if _, ok := db[c]; !ok {
				t.Errorf("Godot %s: rule for %s names %q, not in the class tree", v, name, c)
			}
		}
		if r.BuiltUnless != "" && !slices.ContainsFunc(options.Options, func(o struct {
			ID string `json:"id"`
		}) bool {
			return o.ID == r.BuiltUnless
		}) {
			t.Errorf("Godot %s: rule for %s: built_unless %q is not a build option", v, name, r.BuiltUnless)
		}
		for u := range r.IgnoreUses {
			if !slices.Contains(m.Uses, u) {
				t.Errorf("Godot %s: rule for %s ignores %q, which it doesn't use", v, name, u)
			}
		}
	}
	for name := range rules.Leave {
		if _, ok := table[name]; !ok {
			t.Errorf("Godot %s: leave lists %q, not a module", v, name)
		}
	}
}

// checkBuildOptions checks a version's build option table: unique ids, each
// option requiring only earlier ones (the editor evaluates them in order),
// classes in the class tree, and a default for every setting.
func checkBuildOptions(t *testing.T, v string, db map[string]struct {
	Parent string `json:"parent"`
	Core   bool   `json:"core"`
}) {
	data, err := BuildOptions(v)
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Options []struct {
			ID       string           `json:"id"`
			Requires []string         `json:"requires"`
			Classes  []string         `json:"classes"`
			Settings map[string][]any `json:"settings"`
		} `json:"options"`
		SettingDefaults map[string]any `json:"setting_defaults"`
	}
	if err := json.Unmarshal(data, &table); err != nil || len(table.Options) == 0 {
		t.Fatalf("Godot %s build options: %v, %d options", v, err, len(table.Options))
	}
	seen := map[string]bool{}
	for _, o := range table.Options {
		for _, r := range o.Requires {
			if !seen[r] {
				t.Errorf("Godot %s: %s requires %q, not an earlier option", v, o.ID, r)
			}
		}
		if seen[o.ID] || o.ID == "" {
			t.Errorf("Godot %s: option %q twice or empty", v, o.ID)
		}
		seen[o.ID] = true
		for _, c := range o.Classes {
			if _, ok := db[c]; !ok {
				t.Errorf("Godot %s: %s names %q, not in the class tree", v, o.ID, c)
			}
		}
		for name := range o.Settings {
			if _, ok := table.SettingDefaults[name]; !ok {
				t.Errorf("Godot %s: %s checks %q, which has no default", v, o.ID, name)
			}
		}
	}
}

func TestUnknownVersion(t *testing.T) {
	for _, v := range []string{"3.6", "", "../4.8", "4.8/classdb.json"} {
		if _, err := ClassDB(v); err == nil {
			t.Errorf("ClassDB(%q) did not fail", v)
		}
	}
}
