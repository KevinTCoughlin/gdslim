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
	}
}

func TestUnknownVersion(t *testing.T) {
	for _, v := range []string{"3.6", "", "../4.8", "4.8/classdb.json"} {
		if _, err := ClassDB(v); err == nil {
			t.Errorf("ClassDB(%q) did not fail", v)
		}
	}
}
