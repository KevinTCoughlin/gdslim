package analyze

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/kevintcoughlin/gdslim/internal/godotdata"
)

func TestPlainImport(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{"[remap]\nimporter=\"texture\"\n[params]\ncompress/mode=0\n", true},
		{"[remap]\nimporter=\"texture\"\n[params]\ncompress/mode=1\n", true},
		{"[remap]\nimporter=\"texture\"\n[params]\ncompress/mode=3\n", true},
		{"[remap]\nimporter=\"texture\"\n[params]\ncompress/mode=2\n", false}, // VRAM compressed
		{"[remap]\nimporter=\"texture\"\n[params]\ncompress/mode=4\n", false}, // Basis Universal
		{"[remap]\nimporter=\"texture\"\n", false},                            // mode unknown
		{"[remap]\nimporter=\"csv_translation\"\n", true},
		{"[remap]\nimporter=\"font_data_dynamic\"\n", true},
		{"[remap]\nimporter=\"wav\"\n", true},
		{"[remap]\nimporter=\"scene\"\n", false},
		{"[remap]\nimporter=\"font_data_bmfont\"\n", false},
		{"", false},
	}
	for _, tc := range tests {
		if got := plainImport(ConfigValues([]byte(tc.text))); got != tc.want {
			t.Errorf("plainImport(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestProjectModuleFacts(t *testing.T) {
	project := moduleFS(map[string]string{
		"project.godot": "[application]\nconfig/icon=\"res://art/icon.svg\"\nboot_splash/image=\"uid://splash\"\n",
		"art/icon.svg":  "<svg/>",
		// Imported as a texture: not raw, though the project icon is.
		"art/icon.svg.import": "[remap]\nimporter=\"texture\"\n[params]\ncompress/mode=0\n",
		"art/Splash.PNG":      "png",
		"art/Splash.PNG.import": "[remap]\nimporter=\"texture\"\nuid=\"uid://splash\"\n" +
			"[params]\ncompress/mode=2\n",
		"art/photo.jpg":             "jpg",
		"art/photo.jpg.import":      "[remap]\nimporter=\"image\"\ntype=\"Image\"\n",
		"art/kept.bmp":              "bmp",
		"art/kept.bmp.import":       "[remap]\nimporter=\"keep\"\n",
		"art/loose.tga":             "tga",
		"net/lobby.gd":              "extends Node\n@rpc(\"any_peer\")\nfunc join():\n\tmultiplayer.get_unique_id()\n",
		"tests/net_test.gd":         "func test(): rpc_id(1, \"x\")",
		"tests/deep.exr":            "exr",
		"tests/scene.glb.import":    "[remap]\nimporter=\"scene\"\n",
		"ui/main.tscn":              "[node name=\"Main\" type=\"Control\"]\n",
		".godot/imported/x.ctex":    "RSRC",
		"addons/x/.gdignore":        "",
		"addons/x/model.gd":         "rpc_config",
		"translations/t.csv.import": "[remap]\nimporter=\"csv_translation\"\n",
	})
	excluded, err := ParseExcludes(`tests/*`)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := ProjectModuleFacts(project, excluded)
	if err != nil {
		t.Fatal(err)
	}
	// The first .import in path order that isn't plain: art/Splash.PNG's.
	if facts.Import != "art/Splash.PNG.import" {
		t.Errorf("Import = %q", facts.Import)
	}
	wantRaw := map[string][]string{
		".svg":   {"art/icon.svg"},   // the project icon
		".png":   {"art/Splash.PNG"}, // the boot splash, by uid
		".jpg":   {"art/photo.jpg"},  // imported as an Image
		".bmp":   {"art/kept.bmp"},   // kept as it is
		".tga":   {"art/loose.tga"},  // no .import
		".godot": {"project.godot"},  // no .import either: harmless
		".gd":    {"net/lobby.gd"},
		".tscn":  {"ui/main.tscn"},
	}
	if !maps.EqualFunc(facts.RawFiles, wantRaw, slices.Equal) {
		t.Errorf("RawFiles = %v\nwant %v", facts.RawFiles, wantRaw)
	}
	for w, want := range map[string]string{"rpc": "net/lobby.gd", "multiplayer": "net/lobby.gd", "Control": "ui/main.tscn"} {
		if got := facts.Words[w]; got != want {
			t.Errorf("Words[%q] = %q, want %q", w, got, want)
		}
	}
	for _, w := range []string{"rpc_id", "rpc_config"} { // only in excluded or ignored folders
		if p, ok := facts.Words[w]; ok {
			t.Errorf("Words[%q] = %q, want none", w, p)
		}
	}
	if facts.Files[".png"] != "art/Splash.PNG" || facts.Files[".exr"] != "" {
		t.Errorf("Files = %v", facts.Files)
	}
}

func TestProjectModuleFactsUnresolvedUID(t *testing.T) {
	project := moduleFS(map[string]string{
		"project.godot": "[application]\nconfig/icon=\"uid://gone\"\n",
	})
	facts, err := ProjectModuleFacts(project, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.RawFiles[unresolvedRaw]) != 1 {
		t.Errorf("RawFiles = %v, want the unresolved icon", facts.RawFiles)
	}
}

func TestProjectModuleFactsUppercaseImport(t *testing.T) {
	project := moduleFS(map[string]string{
		"project.godot":         "[application]\nboot_splash/image=\"uid://splash\"\n",
		"art/logo.png":          "png",
		"art/logo.png.IMPORT":   "[remap]\nimporter=\"texture\"\n[params]\ncompress/mode=0\n",
		"art/splash.tga":        "tga",
		"art/splash.tga.Import": "[remap]\nimporter=\"texture\"\nuid=\"uid://splash\"\n[params]\ncompress/mode=2\n",
	})
	facts, err := ProjectModuleFacts(project, nil)
	if err != nil {
		t.Fatal(err)
	}
	if facts.Import != "art/splash.tga.Import" {
		t.Errorf("Import = %q, want art/splash.tga.Import", facts.Import)
	}
	wantRaw := map[string][]string{
		".godot": {"project.godot"},
		".tga":   {"art/splash.tga"},
	}
	if !maps.EqualFunc(facts.RawFiles, wantRaw, slices.Equal) {
		t.Errorf("RawFiles = %v\nwant %v", facts.RawFiles, wantRaw)
	}
}

// testModules is a small module table with every kind of rule.
var testModules = map[string]Module{
	"script":   {Classes: []string{"Script2"}, Uses: []string{"rpc", "lsp"}},
	"rpc":      {Classes: []string{"RPCNode"}},
	"lsp":      {Classes: []string{"LSP"}},
	"crypto":   {},
	"audio":    {Classes: []string{"AudioX"}, Requires: []string{"codec"}},
	"codec":    {},
	"jpeg":     {},
	"vector":   {Uses: []string{"jpeg"}},
	"decoders": {},
	"mesh3d":   {Classes: []string{"Mesh3D"}},
	"physics":  {Uses: []string{"crypto"}},
	"desktop":  {},
	"mystery":  {},
}

var testRules = ModuleRules{
	Leave: map[string]string{"physics": "a build option decides it", "desktop": "not in Web templates"},
	Modules: map[string]ModuleRule{
		"script": {IgnoreUses: map[string]string{"lsp": "editor only"}},
		"rpc":    {Words: []string{"rpc"}},
		"lsp":    {},
		"crypto": {Classes: []string{"HTTPClient"}},
		"audio":  {Files: []string{".ogg"}},
		"codec":  {},
		"jpeg": {RawFiles: []string{".jpg"}, RawContains: &struct {
			Files []string `json:"files"`
			Text  []string `json:"text"`
		}{Files: []string{".svg"}, Text: []string{"image/jp"}}},
		"vector":   {Always: "fonts need it", IgnoreUses: map[string]string{"jpeg": "its own rule checks"}},
		"decoders": {Imports: true},
		"mesh3d":   {Always: "may be used at run time", BuiltUnless: "disable_3d"},
	},
}

func TestDeriveModules(t *testing.T) {
	none := ModuleFacts{}
	tests := []struct {
		name    string
		kept    []string
		options map[string]bool
		facts   ModuleFacts
		files   map[string]string
		keep    map[string]string // module -> why, for the modules kept
	}{
		{name: "nothing used", options: map[string]bool{"disable_3d": true}, facts: none,
			keep: map[string]string{
				"vector":  "fonts need it",
				"crypto":  "module physics uses it", // a module left alone keeps its dependencies
				"mystery": "gdslim has no rule for it",
			}},
		{name: "own class, and its requirements and uses", kept: []string{"Script2", "AudioX"}, facts: none,
			keep: map[string]string{
				"script": "class Script2 is kept", "rpc": "module script uses it",
				"audio": "class AudioX is kept", "codec": "module audio requires it",
				"vector": "fonts need it", "mesh3d": "may be used at run time",
				"crypto": "module physics uses it", "mystery": "gdslim has no rule for it",
			}},
		{name: "rule classes, files, words, imports", kept: []string{"HTTPClient"},
			options: map[string]bool{"disable_3d": true},
			facts:   ModuleFacts{Files: map[string]string{".ogg": "music/a.ogg"}, Words: map[string]string{"rpc": "net.gd"}, Import: "a.glb.import"},
			keep: map[string]string{
				"crypto": "class HTTPClient is kept", "audio": "the project has music/a.ogg",
				"codec": "module audio requires it", "rpc": `net.gd says "rpc"`,
				"decoders": "a.glb.import may hold VRAM-compressed images",
				"vector":   "fonts need it", "mystery": "gdslim has no rule for it",
			}},
		{name: "raw file", options: map[string]bool{"disable_3d": true},
			facts: ModuleFacts{RawFiles: map[string][]string{".jpg": {"a.jpg", "b.jpg"}}},
			keep: map[string]string{
				"jpeg": "the game loads a.jpg as it is", "vector": "fonts need it",
				"crypto": "module physics uses it", "mystery": "gdslim has no rule for it",
			}},
		{name: "raw file that holds a text", options: map[string]bool{"disable_3d": true},
			facts: ModuleFacts{RawFiles: map[string][]string{".svg": {"icon.svg", "logo.svg"}}},
			files: map[string]string{"icon.svg": "<svg/>", "logo.svg": `<image href="data:IMAGE/JPEG;base64,"/>`},
			keep: map[string]string{
				"jpeg": `the game loads logo.svg as it is, and it holds "image/jp"`, "vector": "fonts need it",
				"crypto": "module physics uses it", "mystery": "gdslim has no rule for it",
			}},
		{name: "raw file without that text", options: map[string]bool{"disable_3d": true},
			facts: ModuleFacts{RawFiles: map[string][]string{".svg": {"icon.svg"}}},
			files: map[string]string{"icon.svg": "<svg/>"},
			keep: map[string]string{
				"vector": "fonts need it", "crypto": "module physics uses it", "mystery": "gdslim has no rule for it",
			}},
		{name: "unresolved icon keeps every raw-file rule", options: map[string]bool{"disable_3d": true},
			facts: ModuleFacts{RawFiles: map[string][]string{unresolvedRaw: {unresolvedRaw}}},
			keep: map[string]string{
				"jpeg": "the project icon or boot splash is a uid gdslim cannot resolve", "vector": "fonts need it",
				"crypto": "module physics uses it", "mystery": "gdslim has no rule for it",
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kept := map[string]bool{}
			for _, c := range tc.kept {
				kept[c] = true
			}
			choices := DeriveModules(testModules, testRules, tc.options, kept, tc.facts, moduleFS(tc.files))
			got := map[string]string{}
			for name, c := range choices {
				if c.Keep {
					got[name] = c.Why
				}
			}
			if !maps.Equal(got, tc.keep) {
				t.Errorf("kept =\n%v\nwant\n%v", got, tc.keep)
			}
			// Left alone: the Leave modules, and mesh3d when 3D is off.
			for name, c := range choices {
				left := testRules.Leave[name] != "" || name == "mesh3d" && tc.options["disable_3d"]
				if c.Leave != left || c.Leave && c.Keep {
					t.Errorf("%s: %+v, want left alone %v", name, c, left)
				}
			}
			off := DisabledModules(choices)
			for name, c := range choices {
				_, isOff := off["module_"+name+"_enabled"]
				if isOff == (c.Keep || c.Leave) {
					t.Errorf("%s: %+v, but DisabledModules has it %v", name, c, isOff)
				}
			}
			for opt, v := range off {
				if v || !strings.HasPrefix(opt, "module_") {
					t.Errorf("DisabledModules: %s=%v", opt, v)
				}
			}
		})
	}
}

// A kept module's requirements are kept even when their own rule wouldn't,
// through chains, and a dependency cycle ends.
func TestDeriveModulesClosure(t *testing.T) {
	table := map[string]Module{
		"a": {Classes: []string{"A"}, Requires: []string{"b"}},
		"b": {Uses: []string{"c"}},
		"c": {Requires: []string{"a"}},
		"d": {},
	}
	rules := ModuleRules{Modules: map[string]ModuleRule{"a": {}, "b": {}, "c": {}, "d": {}}}
	choices := DeriveModules(table, rules, nil, map[string]bool{"A": true}, ModuleFacts{}, fstest.MapFS{})
	want := map[string]ModuleChoice{
		"a": {Keep: true, Why: "class A is kept", class: "A"},
		"b": {Keep: true, Why: "module a requires it"},
		"c": {Keep: true, Why: "module b uses it"},
		"d": {},
	}
	if !maps.Equal(choices, want) {
		t.Errorf("DeriveModules = %v\nwant %v", choices, want)
	}
}

// magic-square on Godot 4.8, with the embedded module table and rules: a UI
// game with GDScript, an SVG icon, plain imports and no networking, audio or
// raw images. It keeps GDScript, SVG and WebP, and leaves the text servers,
// physics, navigation and the 3D and XR modules to the build options.
func TestModulesForMagicSquare(t *testing.T) {
	db, deps := loadGodot(t, "4.8")
	used := map[string]struct{}{}
	for name := range strings.FieldsSeq(string(readFile(t, "testdata/magic-square-used.txt"))) {
		used[name] = struct{}{}
	}
	options, err := loadBuildOptions("4.8")
	if err != nil {
		t.Fatal(err)
	}
	kept := KeptClasses(used, db, deps, Reach{})
	buildOptions := options.Disabled(kept, ConfigValues([]byte(magicSquareRendering)), nil)
	table, rules, err := loadModules("4.8", "")
	if err != nil {
		t.Fatal(err)
	}
	project := moduleFS(map[string]string{
		"project.godot":             "[application]\nconfig/icon=\"res://icon.svg\"\n",
		"icon.svg":                  "<svg/>",
		"icon.svg.import":           "[remap]\nimporter=\"texture\"\n[params]\ncompress/mode=0\n",
		"game.gd":                   "extends Control\nfunc _ready():\n\tpass\n",
		"translations/t.csv":        "keys,en\n",
		"translations/t.csv.import": "[remap]\nimporter=\"csv_translation\"\n",
	})
	facts, err := ProjectModuleFacts(project, nil)
	if err != nil {
		t.Fatal(err)
	}
	choices := DeriveModules(table, rules, buildOptions, kept, facts, project)
	var keep, off []string
	for _, name := range slices.Sorted(maps.Keys(choices)) {
		switch c := choices[name]; {
		case c.Keep:
			keep = append(keep, name)
		case !c.Leave:
			off = append(off, name)
		}
	}
	if want := []string{"gdscript", "svg", "webp"}; !slices.Equal(keep, want) {
		t.Errorf("kept %q, want %q", keep, want)
	}
	wantOff := []string{"astcenc", "basis_universal", "bcdec", "bmp", "dds", "enet", "etcpak", "hdr",
		"interactive_music", "jpg", "jsonrpc", "ktx", "mbedtls", "mp3", "multiplayer", "noise", "ogg", "tga",
		"theora", "tinyexr", "upnp", "visual_shader", "vorbis", "webrtc", "websocket", "zip"}
	if !slices.Equal(off, wantOff) {
		t.Errorf("disabled %q\nwant %q", off, wantOff)
	}
}

// The rules files use only the fields ModuleRules has: a misspelled
// condition would otherwise be dropped, and its module disabled.
func TestModuleRulesFilesAreStrict(t *testing.T) {
	for _, v := range godotdata.Versions() {
		data, err := godotdata.ModuleRules(v)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		var r ModuleRules
		if err := dec.Decode(&r); err != nil {
			t.Errorf("Godot %s module rules: %v", v, err)
		}
	}
}

// TestDeriveModulesPlatform: a module the platform's templates don't build
// is left alone, whatever its rule; one they do build follows its rule.
func TestDeriveModulesPlatform(t *testing.T) {
	table := map[string]Module{"camera": {}, "rays": {}, "webp": {}, "editoronly": {}}
	rules := ModuleRules{Modules: map[string]ModuleRule{
		"camera": {Classes: []string{"CameraServer"}},
		"rays":   {Always: "3D uses it", UnusedWith: "disable_3d"},
		"webp":   {Always: "textures"},
	}}
	choose := func(platform string, built []string, options map[string]bool, kept ...string) map[string]ModuleChoice {
		r := rules
		r.Platform, r.Built = platform, map[string]bool{}
		for _, m := range built {
			r.Built[m] = true
		}
		k := map[string]bool{}
		for _, c := range kept {
			k[c] = true
		}
		return DeriveModules(table, r, options, k, ModuleFacts{}, fstest.MapFS{})
	}
	web := choose(PlatformWeb, []string{"webp"}, map[string]bool{"disable_3d": true})
	for _, name := range []string{"camera", "rays", "editoronly"} {
		if c := web[name]; !c.Leave || c.Keep || c.Why != "not in Web templates" {
			t.Errorf("web: %s = %+v, want left alone", name, c)
		}
	}
	if len(DisabledModules(web)) != 0 {
		t.Errorf("web disables %v", DisabledModules(web))
	}
	android := choose(PlatformAndroid, []string{"webp", "camera", "rays"}, map[string]bool{"disable_3d": true})
	if c := android["editoronly"]; !c.Leave || c.Why != "not in Android templates" {
		t.Errorf("android: editoronly = %+v", c)
	}
	if off, want := DisabledModules(android), map[string]bool{"module_camera_enabled": false, "module_rays_enabled": false}; !maps.Equal(off, want) {
		t.Errorf("android, 2D, no camera class: disables %v, want %v", off, want)
	}
	// 3D on keeps rays; a kept camera class keeps camera.
	android = choose(PlatformAndroid, []string{"webp", "camera", "rays"}, nil, "CameraServer")
	if !android["rays"].Keep || !android["camera"].Keep || len(DisabledModules(android)) != 0 {
		t.Errorf("android, 3D, camera class kept: %v", android)
	}
}

// TestPlatformModulesRealData: on the real 4.8 tables, the modules Web
// templates don't build are the ones the rules once listed by hand, a 2D
// project's Web profile is what it was, and its Android profile also turns
// off the camera and raycast modules, which only Android templates build.
func TestPlatformModulesRealData(t *testing.T) {
	table, web, err := loadModules("4.8", PlatformWeb)
	if err != nil {
		t.Fatal(err)
	}
	var notWeb []string
	for name := range table {
		if why := web.notBuilt(name); why != "" {
			notWeb = append(notWeb, name)
			if _, ruled := web.Modules[name]; !ruled && web.Leave[name] == "" && why != "not in Web templates" {
				t.Errorf("%s: %q", name, why)
			}
		}
	}
	slices.Sort(notWeb)
	// text_server_fb is off by default: the smallest preset turns it on.
	wantNotWeb := []string{"betsy", "camera", "cvtt", "glslang", "lightmapper_rd", "mono", "objectdb_profiler", "openxr",
		"raycast", "text_server_fb", "texture_streaming", "visionos_xr", "xatlas_unwrap"}
	if !slices.Equal(notWeb, wantNotWeb) {
		t.Errorf("not in Web templates: %q\nwant %q", notWeb, wantNotWeb)
	}
	_, android, err := loadModules("4.8", PlatformAndroid)
	if err != nil {
		t.Fatal(err)
	}
	options := map[string]bool{"disable_3d": true, "disable_xr": true}
	kept := map[string]bool{"Node2D": true, "GDScript": true}
	off := func(rules ModuleRules, kept map[string]bool, options map[string]bool) []string {
		return slices.Sorted(maps.Keys(DisabledModules(DeriveModules(table, rules, options, kept, ModuleFacts{}, fstest.MapFS{}))))
	}
	webOff, androidOff := off(web, kept, options), off(android, kept, options)
	var only []string
	for _, o := range androidOff {
		if !slices.Contains(webOff, o) {
			only = append(only, o)
		}
	}
	if want := []string{"module_camera_enabled", "module_raycast_enabled"}; !slices.Equal(only, want) {
		t.Errorf("Android alone disables %q, want %q", only, want)
	}
	for _, o := range webOff {
		if !slices.Contains(androidOff, o) {
			t.Errorf("Web disables %s, Android doesn't", o)
		}
	}
	// A 3D project keeps raycast; one that names CameraFeed keeps camera.
	if got := off(android, map[string]bool{"Node3D": true, "CameraFeed": true}, nil); slices.Contains(got, "module_raycast_enabled") || slices.Contains(got, "module_camera_enabled") {
		t.Errorf("a 3D project with a camera feed disables %q", got)
	}
	if _, _, err := loadModules("4.8", "ios"); err == nil {
		t.Error("no error for a platform without a table")
	}
}

func TestMarshalPlatformModules(t *testing.T) {
	data, err := MarshalPlatformModules(map[string][]string{"web": {"webp", "gdscript"}, "android": {"camera"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n \"android\": [\"camera\"],\n \"web\": [\"gdscript\", \"webp\"]\n}\n"; string(data) != want {
		t.Errorf("got %q, want %q", data, want)
	}
	back, err := LoadPlatformModules(data)
	if err != nil || !slices.Equal(back["web"], []string{"gdscript", "webp"}) {
		t.Errorf("read back %v, %v", back, err)
	}
}

// OS, MultiplayerAPI and MultiplayerPeer all have get_unique_id, and a script
// reaches the last two only through a name that keeps the module by itself.
func TestModulesForGetUniqueID(t *testing.T) {
	table, rules, err := loadModules("4.8", PlatformWeb)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		script string
		keep   bool
	}{
		{"the device's ID", "print(OS.get_unique_id())", false},
		{"the node's API", "print(multiplayer.get_unique_id())", true},
		{"the tree's API", "print(get_tree().get_multiplayer().get_unique_id())", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			project := moduleFS(map[string]string{"main.gd": "func _ready():\n\t" + tc.script + "\n"})
			facts, err := ProjectModuleFacts(project, nil)
			if err != nil {
				t.Fatal(err)
			}
			choice := DeriveModules(table, rules, nil, nil, facts, project)["multiplayer"]
			if choice.Keep != tc.keep {
				t.Errorf("multiplayer: Keep = %v (%s), want %v", choice.Keep, choice.Why, tc.keep)
			}
		})
	}
}
