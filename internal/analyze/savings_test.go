package analyze

import (
	"encoding/json"
	"reflect"
	"testing"
	"testing/fstest"
)

func TestSavingsAnnotate(t *testing.T) {
	table := Savings{
		Options: map[string]OptionSaving{
			"disable_3d":                     {Size: Size{Raw: 3_000_000, Brotli: 700_000}},
			"module_text_server_adv_enabled": {Size: Size{Raw: 1_500_000, Brotli: 400_000}, With: map[string]bool{"module_text_server_fb_enabled": true}},
			"wayland":                        {Together: []string{"x11"}},
			"disable_advanced_gui": {Size: Size{Raw: 1_500_000, Brotli: 300_000},
				Keeping: []KeepingSaving{{Kept: []string{"FileDialog", "PopupMenu"}, Size: Size{Raw: 1_000_000, Brotli: 200_000}}}},
		},
		Unmeasured: map[string]string{"opengl3": "the only renderer"},
	}
	tips := []Tip{
		{Option: "disable_3d"},
		{Option: "module_text_server_adv_enabled"},
		{Option: "wayland"},
		{Option: "opengl3"},
		{Option: "module_new_enabled"},
		{Option: "disable_advanced_gui", Group: "advanced_gui", Kept: []string{"FileDialog", "PopupMenu"}},
		{Option: "disable_advanced_gui", Group: "advanced_gui", Kept: []string{"FileDialog", "PopupMenu", "Tree"}},
		// Stale values go.
		{Option: "sdl", Saving: &Saving{Size: Size{Raw: 1}}},
		{Option: "disable_3d", Unmeasured: "old"},
	}
	table.Annotate(tips)
	want := []Tip{
		{Option: "disable_3d", Saving: &Saving{Size: Size{Raw: 3_000_000, Brotli: 700_000}}},
		{Option: "module_text_server_adv_enabled", Saving: &Saving{Size: Size{Raw: 1_500_000, Brotli: 400_000},
			With: map[string]bool{"module_text_server_fb_enabled": true}}},
		{Option: "wayland", Saving: &Saving{Together: []string{"x11"}}},
		{Option: "opengl3", Unmeasured: "the only renderer"},
		{Option: "module_new_enabled", Unmeasured: noEntry},
		// The reference build that kept exactly these classes of the group;
		// without one, the saving against a build with the whole group in.
		{Option: "disable_advanced_gui", Group: "advanced_gui", Kept: []string{"FileDialog", "PopupMenu"},
			Saving: &Saving{Size: Size{Raw: 1_000_000, Brotli: 200_000}}},
		{Option: "disable_advanced_gui", Group: "advanced_gui", Kept: []string{"FileDialog", "PopupMenu", "Tree"},
			Saving: &Saving{Size: Size{Raw: 1_500_000, Brotli: 300_000}, EveryClass: true}},
		{Option: "sdl", Unmeasured: noEntry},
		{Option: "disable_3d", Saving: &Saving{Size: Size{Raw: 3_000_000, Brotli: 700_000}}},
	}
	if !reflect.DeepEqual(tips, want) {
		t.Errorf("Annotate = %s\nwant %s", mustMarshal(t, tips), mustMarshal(t, want))
	}
	// An empty table measures nothing, and says so for every tip.
	Savings{}.Annotate(tips)
	for _, tip := range tips {
		if tip.Saving != nil || tip.Unmeasured != noEntry {
			t.Errorf("empty table: %s", mustMarshal(t, tip))
		}
	}
}

func TestSavingsRoundTrip(t *testing.T) {
	table := Savings{About: "x", Godot: "4.8.stable", Emscripten: "6.0.12", Platform: "web", Preset: "safe",
		Variant: "no threads, release", Flags: []string{"lto=full"}, Baseline: Size{Raw: 10, Brotli: 3},
		Options:    map[string]OptionSaving{"disable_3d": {Size: Size{Raw: 4, Brotli: 1}, With: map[string]bool{"a": false}}},
		Unmeasured: map[string]string{"opengl3": "why"}}
	data, err := table.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	back, err := LoadSavings(data)
	if err != nil || !reflect.DeepEqual(back, table) {
		t.Errorf("round trip: %+v, %v\n%s", back, err, data)
	}
}

func mustMarshal(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Each platform has its own table: an analysis for Android quotes what an
// Android engine library loses, never a Web template's figure.
func TestSavingsAreOfThePlatform(t *testing.T) {
	fsys := fstest.MapFS{
		"project.godot": {Data: []byte("config_version=5\n\n[application]\n\nconfig/features=PackedStringArray(\"4.8\")\n")},
		"main.gd":       {Data: []byte("extends Node3D\n")},
	}
	web, err := AnalyzeWith(fsys, "4.8", nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	android, err := AnalyzeWith(fsys, "4.8", nil, Options{Target: Target{Features: AndroidFeatures()}})
	if err != nil {
		t.Fatal(err)
	}
	if web.Savings.Platform != PlatformWeb || web.Savings.Emscripten == "" || web.Savings.NDK != "" {
		t.Errorf("web savings: %q, Emscripten %q, NDK %q", web.Savings.Platform, web.Savings.Emscripten, web.Savings.NDK)
	}
	if android.Savings.Platform != PlatformAndroid || android.Savings.NDK == "" || android.Savings.Emscripten != "" {
		t.Errorf("android savings: %q, Emscripten %q, NDK %q", android.Savings.Platform, android.Savings.Emscripten, android.Savings.NDK)
	}
	if web.Savings.Baseline == android.Savings.Baseline {
		t.Errorf("both tables have the baseline %+v", web.Savings.Baseline)
	}
	saving := func(a Result, option string) *Saving {
		for _, tip := range a.Tips {
			if tip.Option == option {
				if tip.Saving == nil {
					t.Errorf("%s: %s has no saving (%s)", a.Savings.Platform, option, tip.Unmeasured)
				}
				return tip.Saving
			}
		}
		t.Errorf("%s: no tip for %s", a.Savings.Platform, option)
		return nil
	}
	// The project keeps a 3D class, so both get this tip, each with its own
	// table's entry.
	const option = "disable_3d"
	w, a := saving(web, option), saving(android, option)
	if w == nil || a == nil {
		t.FailNow()
	}
	if w.Size != web.Savings.Options[option].Size || a.Size != android.Savings.Options[option].Size || w.Size == a.Size {
		t.Errorf("%s: web %+v, android %+v", option, w.Size, a.Size)
	}
	// Every Android tip has a saving of the Android table or a reason.
	for _, tip := range android.Tips {
		if (tip.Saving == nil) == (tip.Unmeasured == "") {
			t.Errorf("android %s: %+v, %q", tip.Option, tip.Saving, tip.Unmeasured)
		}
	}
}
