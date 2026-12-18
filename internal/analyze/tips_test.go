package analyze

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"testing/fstest"
)

// tipOptions is toyOptions with an option no rule of its own decides, which
// goes with the option it requires, and one that goes with nothing.
var tipOptions = BuildOptions{
	Options: append(slices.Clone(toyOptions.Options),
		BuildOption{ID: "module_freetype_enabled", Requires: []string{"module_text_server_adv_enabled"}}),
	SettingDefaults: toyOptions.SettingDefaults,
}

func TestTips(t *testing.T) {
	// MeshInstance3D is used (main.tscn:3) and keeps Node3D as an ancestor.
	// Button is used and keeps CanvasItem through Control. Area3D is kept
	// only because scripts call a member that returns it.
	reasons := map[string]Why{
		"MeshInstance3D":     {How: "used"},
		"GeometryInstance3D": {How: "ancestor", Of: "MeshInstance3D"},
		"VisualInstance3D":   {How: "ancestor", Of: "GeometryInstance3D"},
		"Node3D":             {How: "ancestor", Of: "VisualInstance3D"},
		"Button":             {How: "used"},
		"BaseButton":         {How: "ancestor", Of: "Button"},
		"Control":            {How: "ancestor", Of: "BaseButton"},
		"CanvasItem":         {How: "ancestor", Of: "Control"},
		"Window":             {How: "always"},
		"CollisionObject3D":  {How: "member", Of: "Node3D", Member: "get_body"},
	}
	sources := map[string]Source{
		"MeshInstance3D": {Path: "main.tscn", Line: 3},
		"Button":         {Path: "ui/menu.tscn", Line: 7},
	}
	link := func(class, how string) Link { return Link{Class: class, How: how} }
	for _, tc := range []struct {
		name      string
		reasons   map[string]Why
		settings  string
		buildDeps map[string]string
		want      []Tip
	}{
		{"classes, the renderer setting, an imported font and a required option",
			reasons, "[rendering]\nrenderer/rendering_method=\"gl_compatibility\"\n",
			map[string]string{"module_msdfgen_enabled": "fonts/title.ttf.import"},
			[]Tip{
				{Option: "disable_3d", KeptBy: []Keeper{{Class: "Node3D", Source: &Source{"main.tscn", 3}, Chain: []Link{
					link("Node3D", "ancestor"), link("VisualInstance3D", "ancestor"),
					link("GeometryInstance3D", "ancestor"), link("MeshInstance3D", "used")}}}},
				{Option: "disable_physics_3d", KeptBy: []Keeper{{Class: "CollisionObject3D", Source: &Source{"main.tscn", 3}, Chain: []Link{
					{"CollisionObject3D", "member", "get_body"}, link("Node3D", "ancestor"), link("VisualInstance3D", "ancestor"),
					link("GeometryInstance3D", "ancestor"), link("MeshInstance3D", "used")}}}},
				// The physics engine setting asks for Jolt only when it is
				// "Jolt Physics"; the default asks for nothing in this table.
				{Option: "opengl3", KeptBy: []Keeper{{Setting: "rendering/renderer/rendering_method", Value: "gl_compatibility"}}},
				{Option: "module_text_server_adv_enabled", KeptBy: []Keeper{{Class: "CanvasItem", Source: &Source{"ui/menu.tscn", 7}, Chain: []Link{
					link("CanvasItem", "ancestor"), link("Control", "ancestor"), link("BaseButton", "ancestor"), link("Button", "used")}}}},
				{Option: "module_msdfgen_enabled", KeptBy: []Keeper{{Import: "fonts/title.ttf.import"}}},
				{Option: "module_freetype_enabled", KeptBy: []Keeper{{Option: "module_text_server_adv_enabled"}}},
			}},
		{"a default setting is marked; Jolt is asked for by its setting",
			map[string]Why{"CanvasItem": {How: "always"}, "CollisionObject3D": {How: "used"}},
			"[physics]\n3d/physics_engine=\"Jolt Physics\"\n[gui]\ntheme/default_font_multichannel_signed_distance_field=true\n", nil,
			[]Tip{
				{Option: "disable_physics_3d", KeptBy: []Keeper{{Class: "CollisionObject3D", Chain: []Link{link("CollisionObject3D", "used")}}}},
				{Option: "module_jolt_physics_enabled", KeptBy: []Keeper{{Setting: "physics/3d/physics_engine", Value: "Jolt Physics"}}},
				// Always kept: no place in the project to point at.
				{Option: "module_text_server_adv_enabled", KeptBy: []Keeper{{Class: "CanvasItem", Chain: []Link{link("CanvasItem", "always")}}}},
				{Option: "module_msdfgen_enabled", KeptBy: []Keeper{{Setting: "gui/theme/default_font_multichannel_signed_distance_field", Value: true}}},
				{Option: "module_freetype_enabled", KeptBy: []Keeper{{Option: "module_text_server_adv_enabled"}}},
			}},
		{"nothing kept: every decided option is off, and so is what requires them",
			map[string]Why{}, "", nil, []Tip{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tipOptions.Tips(tc.reasons, sources, ConfigValues([]byte(tc.settings)), tc.buildDeps, nil)
			if !reflect.DeepEqual(got, tc.want) {
				g, _ := json.MarshalIndent(got, "", " ")
				w, _ := json.MarshalIndent(tc.want, "", " ")
				t.Errorf("got  %s\nwant %s", g, w)
			}
		})
	}
}

func TestTipsMarkDefaultSettings(t *testing.T) {
	// project.godot leaves the physics engine out, so it is DEFAULT, which
	// asks for Godot Physics in the real table.
	options, err := loadBuildOptions("4.8")
	if err != nil {
		t.Fatal(err)
	}
	tips := options.Tips(map[string]Why{"CollisionObject3D": {How: "used"}}, nil, nil, nil, nil)
	i := slices.IndexFunc(tips, func(tip Tip) bool { return tip.Option == "module_godot_physics_3d_enabled" })
	want := Keeper{Setting: "physics/3d/physics_engine", Value: "DEFAULT", Default: true}
	if i < 0 || !slices.ContainsFunc(tips[i].KeptBy, func(k Keeper) bool { return reflect.DeepEqual(k, want) }) {
		t.Errorf("tips = %+v", tips)
	}
}

func TestAnalyzeTips(t *testing.T) {
	project := fstest.MapFS{
		"project.godot": {Data: []byte("config/features=PackedStringArray(\"4.8\")\n")},
		"main.tscn":     {Data: []byte("[gd_scene format=3]\n\n[node name=\"Main\" type=\"Control\"]\n")},
		// Spawned by name from level data: only the keep file names it.
		KeepFile: {Data: []byte("# level props\nSprite2D\n")},
	}
	got, err := Analyze(project, "4.8", nil)
	if err != nil {
		t.Fatal(err)
	}
	tips := map[string][]Keeper{}
	for _, tip := range got.Tips {
		tips[tip.Option] = tip.KeptBy
	}
	k := tips["disable_2d"]
	if len(k) != 1 || k[0].Class != "Node2D" || k[0].Source == nil || *k[0].Source != (Source{KeepFile, 2}) {
		t.Errorf("disable_2d kept by %+v", k)
	}
	k = tips["module_text_server_adv_enabled"]
	if len(k) != 1 || k[0].Class != "CanvasItem" || k[0].Source == nil || *k[0].Source != (Source{"main.tscn", 3}) {
		t.Errorf("module_text_server_adv_enabled kept by %+v", k)
	}
	// Forward+ by default, so RenderingDevice stays for the default
	// rendering method settings.
	for _, k := range tips["rendering_device"] {
		if k.Setting == "" || !k.Default {
			t.Errorf("rendering_device kept by %+v", tips["rendering_device"])
		}
	}
	if _, ok := tips["disable_3d"]; ok {
		t.Errorf("disable_3d has a tip, but the profile turns it off: %+v", got.BuildOptions)
	}
}

func FuzzTips(f *testing.F) {
	f.Add([]byte("[rendering]\nrenderer/rendering_method=\"gl_compatibility\"\n"), uint64(0b1011), true)
	f.Add([]byte("[physics]\n3d/physics_engine=\"Jolt Physics\"\n[xr]\nopenxr/enabled=true\n"), uint64(1<<40|0xff), false)
	f.Add([]byte("[gui]\ntheme/default_font_multichannel_signed_distance_field=true\n"), ^uint64(0), false)
	options, err := loadBuildOptions("4.8")
	if err != nil {
		f.Fatal(err)
	}
	// The classes the table's rules name, and their always-kept parent, to
	// pick from.
	var classes []string
	for _, o := range options.Options {
		classes = append(classes, o.Classes...)
	}
	f.Fuzz(func(t *testing.T, projectGodot []byte, pick uint64, msdfFont bool) {
		reasons := map[string]Why{}
		sources := map[string]Source{}
		for i, c := range classes {
			if pick>>(i%64)&1 == 0 {
				continue
			}
			// Every other class kept through a member of an always-kept one.
			if i%2 == 0 {
				reasons[c] = Why{How: "used"}
				sources[c] = Source{Path: c + ".tscn", Line: i}
			} else {
				reasons[c] = Why{How: "member", Of: "Window", Member: "get_" + c}
				reasons["Window"] = Why{How: "always"}
			}
		}
		buildDeps := map[string]string{}
		if msdfFont {
			buildDeps["module_msdfgen_enabled"] = "font.ttf.import"
		}
		settings := ConfigValues(projectGodot)
		kept := map[string]bool{}
		for c := range reasons {
			kept[c] = true
		}
		set := options.Disabled(kept, settings, buildDeps)
		tips := options.Tips(reasons, sources, settings, buildDeps, nil)
		byOption := map[string]Tip{}
		for _, tip := range tips {
			if _, dup := byOption[tip.Option]; dup {
				t.Fatalf("two tips for %s", tip.Option)
			}
			byOption[tip.Option] = tip
		}
		on := func(o BuildOption) bool {
			if v, ok := set[o.ID]; ok {
				return v != o.DisableValue
			}
			return !o.DisabledByDefault
		}
		for _, o := range options.Options {
			tip, has := byOption[o.ID]
			// A tip exactly for each option the profile keeps that a rule
			// of its own decides, or that goes with an option it requires.
			want := on(o) && (o.decided() || slices.ContainsFunc(o.Requires, func(r string) bool {
				return on(options.Options[slices.IndexFunc(options.Options, func(x BuildOption) bool { return x.ID == r })])
			}))
			if has != want {
				t.Fatalf("%s: tip %v, want one %v (profile %v)", o.ID, has, want, set)
			}
			if !has {
				continue
			}
			if len(tip.KeptBy) == 0 {
				t.Fatalf("%s: a tip with nothing keeping it", o.ID)
			}
			for _, k := range tip.KeptBy {
				switch {
				case k.Class != "":
					if !slices.Contains(o.Classes, k.Class) || !kept[k.Class] || k.Chain[0].Class != k.Class {
						t.Fatalf("%s: kept by class %+v", o.ID, k)
					}
					last := k.Chain[len(k.Chain)-1]
					if last.How != "used" && last.How != "always" || (k.Source != nil) != (last.How == "used") {
						t.Fatalf("%s: chain %+v, source %v", o.ID, k.Chain, k.Source)
					}
				case k.Setting != "":
					if !slices.Contains(o.Settings[k.Setting], k.Value) {
						t.Fatalf("%s: setting %+v doesn't ask for it", o.ID, k)
					}
					if _, written := settings[k.Setting]; written == k.Default {
						t.Fatalf("%s: setting %+v, written %v", o.ID, k, written)
					}
				case k.Import != "":
					if buildDeps[o.ID] != k.Import {
						t.Fatalf("%s: import %+v", o.ID, k)
					}
				case k.Option != "":
					if o.decided() || !slices.Contains(o.Requires, k.Option) {
						t.Fatalf("%s: option %+v", o.ID, k)
					}
				default:
					t.Fatalf("%s: empty keeper", o.ID)
				}
			}
		}
	})
}
