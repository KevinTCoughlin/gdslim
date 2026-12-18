package godotdata

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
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
		checkCompatAndImports(t, v, db)
		checkGroupsAndSavings(t, v, db)
	}
}

// checkGroupsAndSavings checks a version's class groups (classes in the
// class tree, options outside the build option table) and its savings tables
// table: every entry is for a build option, a group's option or a module;
// every build option and group option has an entry or a reason it has
// none, never both; and no entry saves more than the baseline holds.
func checkGroupsAndSavings(t *testing.T, v string, db map[string]struct {
	Parent string `json:"parent"`
	Core   bool   `json:"core"`
}) {
	known := map[string]string{}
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
	for _, o := range options.Options {
		known[o.ID] = "option"
	}
	data, err := ClassGroups(v)
	if err != nil {
		t.Fatal(err)
	}
	var groups map[string]classGroup
	if err := json.Unmarshal(data, &groups); err != nil {
		t.Fatalf("Godot %s class groups: %v", v, err)
	}
	for name, g := range groups {
		if g.Option != "disable_"+name || g.Define == "" || len(g.Classes) == 0 || !slices.IsSorted(g.Classes) || known[g.Option] != "" {
			t.Errorf("Godot %s: class group %s: %+v", v, name, g)
		}
		for _, c := range g.Classes {
			if _, ok := db[c]; !ok {
				t.Errorf("Godot %s: class group %s has %q, not in the class tree", v, name, c)
			}
		}
		known[g.Option] = "option"
	}
	if data, err = Modules(v); err != nil {
		t.Fatal(err)
	}
	var modules map[string]struct{}
	if err := json.Unmarshal(data, &modules); err != nil {
		t.Fatal(err)
	}
	for name := range modules {
		if id := "module_" + name + "_enabled"; known[id] == "" {
			known[id] = "module"
		}
	}
	for platform, read := range map[string]func(string) ([]byte, error){"web": SavingsWeb, "android": SavingsAndroid} {
		data, err := read(v)
		if err != nil {
			t.Fatal(err)
		}
		checkSavings(t, v, platform, data, known, groups)
	}
}

// checkCompatAndImports checks a version's compatibility classes (each new
// name is in the class tree, no old name maps to itself) and import
// extensions (lowercase, sorted, no dot).
func checkCompatAndImports(t *testing.T, v string, db map[string]struct {
	Parent string `json:"parent"`
	Core   bool   `json:"core"`
}) {
	data, err := CompatClasses(v)
	if err != nil {
		t.Fatal(err)
	}
	var compat map[string]string
	if err := json.Unmarshal(data, &compat); err != nil || compat["OpenSimplexNoise"] != "FastNoiseLite" {
		t.Errorf("Godot %s compatibility classes: %v, OpenSimplexNoise -> %q", v, err, compat["OpenSimplexNoise"])
	}
	for old, now := range compat {
		if _, ok := db[now]; !ok || old == now {
			t.Errorf("Godot %s: compatibility class %s -> %s, not in the class tree or itself", v, old, now)
		}
	}
	if data, err = ImportExtensions(v); err != nil {
		t.Fatal(err)
	}
	var exts []string
	if err := json.Unmarshal(data, &exts); err != nil || !slices.IsSorted(exts) || !slices.Contains(exts, "png") || slices.Contains(exts, "tscn") {
		t.Errorf("Godot %s import extensions: %v, %q", v, err, exts)
	}
	for _, e := range exts {
		if e == "" || strings.ToLower(e) != e || strings.Contains(e, ".") {
			t.Errorf("Godot %s: import extension %q", v, e)
		}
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
			UnusedWith  string            `json:"unused_with"`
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
	// The platform table: every platform gdslim builds for, each module a
	// module of the tree. A module some platform builds has a rule or is
	// left to a build option, and never both; one no platform builds
	// needs neither.
	platformData, err := PlatformModules(v)
	if err != nil {
		t.Fatal(err)
	}
	var platforms map[string][]string
	if err := json.Unmarshal(platformData, &platforms); err != nil {
		t.Fatalf("Godot %s platform modules: %v", v, err)
	}
	built := map[string]bool{}
	for _, platform := range []string{"web", "android"} {
		if len(platforms[platform]) == 0 {
			t.Errorf("Godot %s: no modules for %s templates", v, platform)
		}
	}
	for platform, modules := range platforms {
		if !slices.IsSorted(modules) {
			t.Errorf("Godot %s: the modules of %s are not sorted", v, platform)
		}
		for _, m := range modules {
			if _, ok := table[m]; !ok {
				t.Errorf("Godot %s: %s templates build %q, not a module", v, platform, m)
			}
			built[m] = true
		}
	}
	for name := range table {
		_, left := rules.Leave[name]
		_, ruled := rules.Modules[name]
		if left && ruled || built[name] && !left && !ruled {
			t.Errorf("Godot %s: module %s (built by some platform: %v) is in leave %v and in modules %v; want exactly one if built, at most one if not", v, name, built[name], left, ruled)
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
		if r.UnusedWith != "" && !slices.ContainsFunc(options.Options, func(o struct {
			ID string `json:"id"`
		}) bool {
			return o.ID == r.UnusedWith
		}) {
			t.Errorf("Godot %s: rule for %s: unused_with %q is not a build option", v, name, r.UnusedWith)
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

// checkSavings checks one platform's savings table of a version: it is of
// that platform and names the toolchain that built it, every entry is an
// option or module, and every build option has an entry or a reason.
func checkSavings(t *testing.T, v, platform string, data []byte, known map[string]string, groups map[string]classGroup) {
	t.Helper()
	var savings struct {
		Godot      string `json:"godot"`
		Emscripten string `json:"emscripten"`
		NDK        string `json:"ndk"`
		Platform   string `json:"platform"`
		Baseline   struct {
			Raw    int64 `json:"raw"`
			Brotli int64 `json:"brotli"`
		} `json:"baseline"`
		Options map[string]struct {
			Raw      int64           `json:"raw"`
			Brotli   int64           `json:"brotli"`
			With     map[string]bool `json:"with"`
			Together []string        `json:"together"`
			Keeping  []struct {
				Kept   []string `json:"kept"`
				Raw    int64    `json:"raw"`
				Brotli int64    `json:"brotli"`
			} `json:"keeping"`
		} `json:"options"`
		Unmeasured map[string]string `json:"unmeasured"`
	}
	if err := json.Unmarshal(data, &savings); err != nil {
		t.Fatalf("Godot %s %s savings: %v", v, platform, err)
	}
	if !strings.HasPrefix(savings.Godot, v+".") || savings.Platform != platform || (savings.Emscripten != "") != (platform == "web") || (savings.NDK != "") != (platform == "android") || savings.Baseline.Raw <= savings.Baseline.Brotli || savings.Baseline.Brotli <= 0 {
		t.Errorf("Godot %s %s savings: for Godot %q, platform %q, Emscripten %q, NDK %q, baseline %+v", v, platform, savings.Godot, savings.Platform, savings.Emscripten, savings.NDK, savings.Baseline)
	}
	for id, o := range savings.Options {
		if known[id] == "" {
			t.Errorf("Godot %s %s savings: %q is no build option, class group option or module", v, platform, id)
		}
		// Compressed sizes move by a few kB with any change, so a small
		// entry's brotli saving can pass its raw one.
		if o.Raw >= savings.Baseline.Raw || o.Brotli >= savings.Baseline.Brotli || (o.Raw > 100_000 && o.Brotli > o.Raw) {
			t.Errorf("Godot %s %s savings: %s saves %d raw, %d brotli of a baseline of %+v", v, platform, id, o.Raw, o.Brotli, savings.Baseline)
		}
		for _, other := range append(slices.Collect(maps.Keys(o.With)), o.Together...) {
			if known[other] == "" {
				t.Errorf("Godot %s %s savings: %s names %q, no option or module", v, platform, id, other)
			}
		}
		if why, ok := savings.Unmeasured[id]; ok {
			t.Errorf("Godot %s %s savings: %s is measured and unmeasured (%s)", v, platform, id, why)
		}
		// A build that keeps part of a class group saves no more with the
		// group's option than one that keeps all of it.
		for _, k := range o.Keeping {
			var group []string
			for _, g := range groups {
				if g.Option == id {
					group = g.Classes
				}
			}
			if len(k.Kept) == 0 || !slices.IsSorted(k.Kept) || k.Raw <= 0 || k.Raw > o.Raw || k.Brotli > o.Brotli ||
				slices.ContainsFunc(k.Kept, func(c string) bool { return !slices.Contains(group, c) }) {
				t.Errorf("Godot %s %s savings: %s keeping %v saves %d raw, %d brotli of %d, %d", v, platform, id, k.Kept, k.Raw, k.Brotli, o.Raw, o.Brotli)
			}
		}
	}
	for id, why := range savings.Unmeasured {
		if known[id] == "" || why == "" {
			t.Errorf("Godot %s %s savings: unmeasured %q (%q) is no option or module, or has no reason", v, platform, id, why)
		}
	}
	// A tip names a build option or a group's: each has an entry or a reason.
	for id, kind := range known {
		_, measured := savings.Options[id]
		if _, un := savings.Unmeasured[id]; kind == "option" && !measured && !un {
			t.Errorf("Godot %s %s savings: %s has no entry and no reason", v, platform, id)
		}
	}
}

// classGroup is a class group as class_groups.json holds it.
type classGroup struct {
	Option  string   `json:"option"`
	Define  string   `json:"define"`
	Classes []string `json:"classes"`
}
