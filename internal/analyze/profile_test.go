package analyze

import (
	"encoding/json"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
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

// The profile for magic-square, from the 32 classes the scan finds there with
// -exclude 'tests/.*' -exclude 'addons/gut/.*' (the same with or without an
// earlier export's caches in .godot), and Godot 4.8's embedded class tree and
// dependency table. It is the spike's measured profile with two corrections.
//
// The spike gave Tree's dependencies to TreeItem, the first class in tree.h,
// so it disabled Slider although FileDialog (kept, as a Window) needs Tree,
// and Tree needs HSlider. Slider is kept now and VSlider, its other child, is
// the disabled root.
//
// The spike also read classes from .godot's caches, among them the converted
// scenes of an export that included GUT (#13). Without them these classes are
// disabled too, and with them, everything below them.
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
	onlyInCaches := []string{"ButtonGroup", "CanvasLayer", "CheckBox", "CheckButton", "ColorRect", "DPITexture",
		"Node2D", "Panel", "ProgressBar", "RichTextLabel", "ScrollContainer", "Shortcut", "SplitContainer",
		"StatusIndicator", "SyntaxHighlighter", "TabBar", "TabContainer", "TextureButton"}
	roots := map[string]bool{"VSlider": true}
	for _, c := range append(spike.DisabledClasses, onlyInCaches...) {
		roots[c] = c != "Slider"
	}
	var want []string
	for c, root := range roots {
		// A profile lists no class below another it disables.
		if root && !slices.ContainsFunc(onlyInCaches, func(r string) bool { return r != c && db.isA(c, r) }) {
			want = append(want, c)
		}
	}
	slices.Sort(want)

	got := DisabledClasses(used, db, deps)
	if len(used) != 32 || len(got) != 168 || !slices.Equal(got, want) {
		t.Errorf("used %d, disabled %d: %q\nwant %q", len(used), len(got), got, want)
	}
}

func loadGodot(t *testing.T, version string) (ClassDB, map[string][]string) {
	t.Helper()
	db, deps, err := loadVersion(version)
	if err != nil {
		t.Fatal(err)
	}
	return db, deps
}

func TestBuildProfileMarshal(t *testing.T) {
	got, err := NewBuildProfile(nil, nil).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n\t\"type\": \"build_profile\",\n\t\"disabled_classes\": [],\n\t\"disabled_build_options\": {}\n}"
	if string(got) != want {
		t.Errorf("Marshal = %q, want %q", got, want)
	}
	got, _ = NewBuildProfile([]string{"Node3D"}, map[string]bool{"disable_3d": true, "d3d12": false}).Marshal()
	if !strings.Contains(string(got), "\"disabled_classes\": [\n\t\t\"Node3D\"\n\t]") ||
		!strings.Contains(string(got), "\"disabled_build_options\": {\n\t\t\"d3d12\": false,\n\t\t\"disable_3d\": true\n\t}") {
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

// KeepReasons on random used sets over Godot 4.8's class tree: it keeps the
// closure a plain fixed point computes, every reason holds, and every chain of
// reasons ends at a used or always-kept class.
func TestKeepReasonsOnRandomProjects(t *testing.T) {
	db, deps := loadGodot(t, "4.8")
	names := slices.Sorted(maps.Keys(db))
	always := map[string]bool{}
	for _, root := range alwaysKept {
		for _, name := range names {
			if db.isA(name, root) {
				always[name] = true
			}
		}
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for run := range 300 {
		used := map[string]struct{}{"NotAClass": {}}
		for range rng.IntN(40) {
			used[names[rng.IntN(len(names))]] = struct{}{}
		}

		want := map[string]bool{}
		for name := range always {
			want[name] = true
		}
		for name := range used {
			if _, ok := db[name]; ok {
				want[name] = true
			}
		}
		for grew := true; grew; {
			grew = false
			for name := range maps.Clone(want) {
				for _, next := range append([]string{db[name].Parent}, deps[name]...) {
					if _, ok := db[next]; ok && !want[next] {
						want[next], grew = true, true
					}
				}
			}
		}

		reasons := KeepReasons(used, db, deps)
		if len(reasons) != len(want) {
			t.Fatalf("run %d: %d kept, want %d", run, len(reasons), len(want))
		}
		for name, why := range reasons {
			_, isUsed := used[name]
			ok := want[name] && (why.How == "used" && isUsed ||
				why.How == "always" && always[name] ||
				why.How == "ancestor" && db[why.Of].Parent == name ||
				why.How == "dependency" && slices.Contains(deps[why.Of], name))
			if !ok {
				t.Fatalf("run %d: %s kept as %+v", run, name, why)
			}
			for steps, at := 0, name; reasons[at].Of != ""; steps++ {
				if steps > len(db) {
					t.Fatalf("run %d: the reasons for %s loop", run, name)
				}
				at = reasons[at].Of
			}
		}
	}
}
