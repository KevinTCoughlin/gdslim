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
