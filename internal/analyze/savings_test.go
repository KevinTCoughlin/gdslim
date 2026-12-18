package analyze

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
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

// The Android table covers what the Web one does: every option measured for
// a Web template is measured for the Android engine library too, the
// keeping builds of an option included, but for vulkan, which the Android
// table says why it has no entry of its own. A tip quotes no saving for an
// option its table lacks.
func TestAndroidSavingsCoverWhatWebMeasures(t *testing.T) {
	web, err := loadSavings("4.8", PlatformWeb)
	if err != nil {
		t.Fatal(err)
	}
	android, err := loadSavings("4.8", PlatformAndroid)
	if err != nil {
		t.Fatal(err)
	}
	for name, w := range web.Options {
		a, ok := android.Options[name]
		if !ok {
			if name != "vulkan" || !strings.Contains(android.Unmeasured[name], "does not compile") {
				t.Errorf("%s: measured for Web, not for Android (%q)", name, android.Unmeasured[name])
			}
			continue
		}
		if len(a.Keeping) != len(w.Keeping) {
			t.Errorf("%s: %d keeping builds for Android, %d for Web", name, len(a.Keeping), len(w.Keeping))
			continue
		}
		for i, k := range a.Keeping {
			// Keeping some of the group's classes saves less than keeping none.
			if !slices.Equal(k.Kept, w.Keeping[i].Kept) || k.Raw <= 0 || k.Raw >= a.Raw || k.Brotli >= a.Brotli {
				t.Errorf("%s keeping %v: %+v of %+v", name, k.Kept, k.Size, a.Size)
			}
		}
	}
	for name, why := range android.Unmeasured {
		if strings.Contains(why, "not measured yet") && !strings.HasPrefix(name, "module_") {
			t.Errorf("%s: %s", name, why)
		}
	}
}
