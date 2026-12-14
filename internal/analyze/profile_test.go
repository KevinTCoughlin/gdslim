package analyze

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kevintcoughlin/gdslim/internal/godotdata"
)

// A small tree: Node and Resource roots, one always-kept root, and a
// dependency.
var toyDB = ClassDB{
	"Object":       {Core: true},
	"Node":         {Parent: "Object", Core: true},
	"CanvasItem":   {Parent: "Node", Core: true},
	"Control":      {Parent: "CanvasItem", Core: true},
	"Button":       {Parent: "Control", Core: true},
	"OptionButton": {Parent: "Button", Core: true},
	"PopupMenu":    {Parent: "Window", Core: true},
	"Window":       {Parent: "Node", Core: true},
	"Label":        {Parent: "Control", Core: true},
	"Node3D":       {Parent: "Node", Core: true},
	"Camera3D":     {Parent: "Node3D", Core: true},
	"Resource":     {Parent: "Object", Core: true},
	"Texture":      {Parent: "Resource", Core: true},
	"Mesh":         {Parent: "Resource", Core: true},
	"ExtNode":      {Parent: "Node", Core: false},
	"Thread":       {Parent: "Object", Core: true},
}

func TestDisabledClasses(t *testing.T) {
	deps := map[string][]string{"OptionButton": {"PopupMenu"}, "Label": {"Missing"}}
	tests := []struct {
		name string
		used []string
		want []string
	}{
		// Window is always kept, so PopupMenu (a Window) is too. Node3D is
		// disabled as a root, not Camera3D under it; with no resource used,
		// so is Resource. Thread is neither Node nor Resource; ExtNode is
		// not core.
		{"nothing used", nil, []string{"CanvasItem", "Node3D", "Resource"}},
		{"ancestors kept", []string{"Label"}, []string{"Button", "Node3D", "Resource"}},
		{"dependency kept", []string{"OptionButton", "Texture"}, []string{"Label", "Node3D", "Mesh"}},
		{"unknown names ignored", []string{"NotAClass"}, []string{"CanvasItem", "Node3D", "Resource"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			used := map[string]struct{}{}
			for _, u := range tc.used {
				used[u] = struct{}{}
			}
			want := slices.Sorted(slices.Values(tc.want))
			if got := DisabledClasses(used, toyDB, deps); !slices.Equal(got, want) {
				t.Errorf("DisabledClasses(%q) = %q, want %q", tc.used, got, want)
			}
		})
	}
}

func TestDisabledClassesSurvivesAParentLoop(t *testing.T) {
	db := ClassDB{"A": {Parent: "B", Core: true}, "B": {Parent: "A", Core: true}, "Window": {Parent: "A", Core: true}}
	if got := DisabledClasses(nil, db, nil); len(got) != 0 {
		t.Errorf("DisabledClasses = %q, want none", got)
	}
}

// The profile for magic-square, from the 61 classes the scan finds there and
// Godot 4.8's embedded class tree and dependency table. It is the spike's
// measured profile with one correction: the spike gave Tree's dependencies to
// TreeItem, the first class in tree.h, so it disabled Slider although
// FileDialog (kept, as a Window) needs Tree, and Tree needs HSlider. Slider
// is kept now and VSlider, its other child, is the disabled root.
func TestDisabledClassesForMagicSquare(t *testing.T) {
	db, deps := loadGodot(t, "4.8")
	used := map[string]struct{}{}
	for _, name := range strings.Fields(string(readFile(t, "testdata/magic-square-used.txt"))) {
		used[name] = struct{}{}
	}
	var spike BuildProfile
	if err := json.Unmarshal(readFile(t, "../../spike/results/magic-square.gdbuild"), &spike); err != nil {
		t.Fatal(err)
	}
	want := slices.DeleteFunc(slices.Clone(spike.DisabledClasses), func(c string) bool { return c == "Slider" })
	want = append(want, "VSlider")
	slices.Sort(want)

	got := DisabledClasses(used, db, deps)
	if len(used) != 61 || len(got) != 187 || !slices.Equal(got, want) {
		t.Errorf("used %d, disabled %d: %q", len(used), len(got), got)
	}
}

func loadGodot(t *testing.T, version string) (ClassDB, map[string][]string) {
	t.Helper()
	classes, err := godotdata.ClassDB(version)
	if err != nil {
		t.Fatal(err)
	}
	db, err := LoadClassDB(classes)
	if err != nil {
		t.Fatal(err)
	}
	table, err := godotdata.ClassDependencies(version)
	if err != nil {
		t.Fatal(err)
	}
	var deps map[string][]string
	if err := json.Unmarshal(table, &deps); err != nil {
		t.Fatal(err)
	}
	return db, deps
}

func TestBuildProfileMarshal(t *testing.T) {
	got, err := NewBuildProfile(nil).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n\t\"type\": \"build_profile\",\n\t\"disabled_classes\": [],\n\t\"disabled_build_options\": {}\n}"
	if string(got) != want {
		t.Errorf("Marshal = %q, want %q", got, want)
	}
	got, _ = NewBuildProfile([]string{"Node3D"}).Marshal()
	if !strings.Contains(string(got), "\"disabled_classes\": [\n\t\t\"Node3D\"\n\t]") {
		t.Errorf("Marshal = %q", got)
	}
}

func TestLoadClassDBRejectsMalformedJSON(t *testing.T) {
	if _, err := LoadClassDB([]byte(`{"A": {"parent": 3}}`)); err == nil {
		t.Error("LoadClassDB accepted a numeric parent")
	}
}

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
