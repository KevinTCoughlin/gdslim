package export

import (
	"bytes"
	"errors"
	"maps"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
)

// presetsCfg is an export_presets.cfg as the 4.8 editor writes one, with a
// desktop preset and two Web presets, the second the runnable one.
const presetsCfg = `[runnable_presets]

Web="Web"

[preset.0]

name="Linux"
platform="Linux"
runnable=true
export_filter="all_resources"
include_filter=""
exclude_filter=""
export_path="builds/linux/game.x86_64"

[preset.0.options]

custom_template/release=""
binary_format/embed_pck=true

[preset.1]

name="Web (staging)"
platform="Web"
export_filter="all_resources"
include_filter=""
exclude_filter="*.md"
export_path="builds/staging/index.html"

[preset.1.options]

html/canvas_resize_policy=1

[preset.2]

name="Web"
platform="Web"
runnable=false
dedicated_server=false
custom_features="kiosk"
export_filter="all_resources"
include_filter="data/*.json"
exclude_filter="tests/*, *.md"
export_path="builds/web/index.html"
encryption_include_filters=""
encryption_exclude_filters=""
seed=0
encrypt_pck=true
encrypt_directory=false
script_export_mode=2

[preset.2.options]

custom_template/debug=""
custom_template/release="/home/dev/templates/web_release.zip"
variant/extensions_support=false
variant/thread_support=false
vram_texture_compression/for_desktop=true
vram_texture_compression/for_mobile=true
html/export_icon=true
html/custom_html_shell="res://web/shell.html"
html/head_include="<script>
  window.ready = \"yes\"; // ; is no comment in a string
</script>"
html/canvas_resize_policy=0
html/focus_canvas_on_start=false
html/experimental_virtual_keyboard=false
progressive_web_app/enabled=true
progressive_web_app/ensure_cross_origin_isolation_headers=true
progressive_web_app/offline_page=""
progressive_web_app/display=1
progressive_web_app/orientation=0
progressive_web_app/icon_144x144=""
progressive_web_app/icon_180x180=""
progressive_web_app/icon_512x512=""
progressive_web_app/background_color=Color(0.1, 0.2, 0.3, 1)
"custom/odd key"=PackedStringArray("a", "b")

[preset.4]

name="Web (after a gap)"
platform="Web"
`

func TestProjectWebPreset(t *testing.T) {
	tests := []struct {
		name, cfg, ask string
		want           string // the preset's name; "" for none
		err            string
	}{
		{"the runnable one", presetsCfg, "", "Web", ""},
		{"by name", presetsCfg, "Web (staging)", "Web (staging)", ""},
		{"not Web", presetsCfg, "Linux", "", `no Web export preset named "Linux" (it has "Web (staging)", "Web")`},
		{"past a gap", presetsCfg, "Web (after a gap)", "", "no Web export preset named"},
		{"none", "[preset.0]\nname=\"Linux\"\nplatform=\"Linux\"\n", "", "", ""},
		{"none by name", "", "Web", "", "and no Web preset at all"},
		{"the first", "[preset.0]\nname=\"A\"\nplatform=\"Web\"\n[preset.1]\nname=\"B\"\nplatform=\"Web\"\n", "", "A", ""},
		{"legacy runnable", "[preset.0]\nname=\"A\"\nplatform=\"Web\"\n[preset.1]\nname=\"B\"\nplatform=\"Web\"\nrunnable=true\n", "", "B", ""},
		{"runnable gone", "[runnable_presets]\nWeb=\"Old\"\n[preset.0]\nname=\"A\"\nplatform=\"Web\"\n", "", "A", ""},
		{"an empty section is no preset", "[preset.0]\n[preset.1]\nname=\"A\"\nplatform=\"Web\"\n", "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, ok, err := ProjectWebPreset([]byte(tt.cfg), tt.ask)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil || ok != (tt.want != "") || p.Name != tt.want {
				t.Fatalf("ProjectWebPreset = %q, %v, %v; want %q", p.Name, ok, err, tt.want)
			}
		})
	}

	p, _, _ := ProjectWebPreset([]byte(presetsCfg), "")
	if p.Index != 2 || p.Setting("exclude_filter") != "tests/*, *.md" || p.Option("html/custom_html_shell") != "res://web/shell.html" ||
		p.Options["progressive_web_app/background_color"] != "Color(0.1, 0.2, 0.3, 1)" ||
		p.Options["custom/odd key"] != `PackedStringArray("a", "b")` ||
		p.Option("html/head_include") != "<script>\n  window.ready = \"yes\"; // ; is no comment in a string\n</script>" {
		t.Errorf("preset = %+v", p)
	}
	if err := p.Check(); err != nil {
		t.Error(err)
	}
	if notes := p.Notes(); len(notes) != 2 || !strings.Contains(notes[0], "encryption") || !strings.Contains(notes[1], "custom templates") {
		t.Errorf("notes = %q", notes)
	}
	if s := StockWebPreset(); !s.Stock() || p.Stock() || s.Check() != nil || len(s.Notes()) != 0 {
		t.Error("the stock preset")
	}
}

func TestWebPresetCheck(t *testing.T) {
	for _, tt := range []struct {
		options map[string]string
		threads bool
		err     string
	}{
		{map[string]string{"variant/thread_support": "false", "variant/extensions_support": "false"}, false, ""},
		{map[string]string{"variant/thread_support": "0"}, false, ""},
		{map[string]string{"variant/thread_support": "null"}, false, ""},
		{map[string]string{}, false, ""},
		// Thread support is a variant gdslim builds, not a refusal.
		{map[string]string{"variant/thread_support": "true"}, true, ""},
		{map[string]string{"variant/thread_support": "1"}, true, ""},
		{map[string]string{"variant/thread_support": `"yes"`}, true, ""},
		// Unreadable: the template could not match what the editor reads.
		{map[string]string{"variant/thread_support": "Vector2(0, 0)"}, false, "cannot read"},
		{map[string]string{"variant/thread_support": "[true]"}, false, "cannot read"},
		{map[string]string{"variant/extensions_support": "true"}, false, "GDExtension"},
		{map[string]string{"variant/extensions_support": "true", "variant/thread_support": "true"}, true, "dlink"},
	} {
		p := WebPreset{Name: "Web", Options: tt.options}
		err := p.Check()
		if (tt.err == "") != (err == nil) || err != nil && (!strings.Contains(err.Error(), tt.err) || !strings.Contains(err.Error(), "-export-preset none")) {
			t.Errorf("%v: Check = %v, want %q", tt.options, err, tt.err)
		}
		threads, err := p.Threads()
		if threads != tt.threads || (err != nil) != (tt.err == "cannot read") {
			t.Errorf("%v: Threads = %v, %v; want %v", tt.options, threads, err, tt.threads)
		}
	}
}

// Both gdslim presets carry every setting and option of the project's
// preset, as written, but the name, templates, exclude filter, encryption
// and export path.
func TestAddPresetsCarriesTheProjectPreset(t *testing.T) {
	base, _, _ := ProjectWebPreset([]byte(presetsCfg), "")
	out := AddPresets([]byte(presetsCfg),
		Preset{Name: "gdslim official", Base: base, ExcludeFilter: "tests/*, *.md", Template: "/t/official.zip"},
		Preset{Name: "gdslim slim", Base: base, ExcludeFilter: "tests/*, *.md, addons/gut/*", Template: "/t/slim.zip"})
	if !bytes.HasPrefix(out, []byte(presetsCfg)) {
		t.Fatal("the original presets changed")
	}
	// preset.3 is free, but the editor stops there: both go after it, at 3
	// and 5.
	for name, index := range map[string]int{"gdslim official": 3, "gdslim slim": 5} {
		got, ok, err := ProjectWebPreset(out, name)
		if !ok || err != nil || got.Index != index {
			t.Fatalf("%s: %+v, %v, %v", name, got, ok, err)
		}
		checkCarried(t, base, got, name)
	}
	slim, _, _ := ProjectWebPreset(out, "gdslim slim")
	if slim.Setting("exclude_filter") != "tests/*, *.md, addons/gut/*" || slim.Option("custom_template/release") != "/t/slim.zip" {
		t.Errorf("slim = %+v", slim)
	}
	// The project's runnable preset is still the one the editor runs.
	if again, _, _ := ProjectWebPreset(out, ""); again.Name != "Web" {
		t.Errorf("the runnable preset is now %q", again.Name)
	}
}

// checkCarried checks got exports as base does, but for what gdslim sets.
func checkCarried(t *testing.T, base, got WebPreset, name string) {
	t.Helper()
	settings, options := maps.Clone(got.Settings), maps.Clone(got.Options)
	for k, v := range map[string]string{"runnable": "false", "export_path": `""`, "encrypt_pck": "false", "encrypt_directory": "false", "platform": `"Web"`} {
		if settings[k] != v {
			t.Errorf("%s: %s = %s, want %s", name, k, settings[k], v)
		}
	}
	if options["custom_template/debug"] != `""` {
		t.Errorf("%s: a debug template %s", name, options["custom_template/debug"])
	}
	for _, k := range []string{"name", "runnable", "export_path", "encrypt_pck", "encrypt_directory", "exclude_filter", "platform"} {
		delete(settings, k)
	}
	delete(options, "custom_template/debug")
	delete(options, "custom_template/release")
	want, wantOptions := maps.Clone(base.Settings), maps.Clone(base.Options)
	for _, k := range []string{"name", "runnable", "export_path", "encrypt_pck", "encrypt_directory", "exclude_filter", "platform"} {
		delete(want, k)
	}
	delete(wantOptions, "custom_template/debug")
	delete(wantOptions, "custom_template/release")
	if !maps.Equal(settings, want) {
		t.Errorf("%s: settings %q, want %q", name, settings, want)
	}
	if !maps.Equal(options, wantOptions) {
		t.Errorf("%s: options %q, want %q", name, options, wantOptions)
	}
}

func TestAddPresetsErasesStrayOptions(t *testing.T) {
	cfg := "[preset.0.options]\n\nvariant/thread_support=true\nhtml/canvas_resize_policy=0\n"
	out := AddPresets([]byte(cfg), Preset{Name: "gdslim slim"})
	got, ok, _ := ProjectWebPreset(out, "gdslim slim")
	if !ok || got.Index != 0 {
		t.Fatalf("%s", out)
	}
	if _, ok := got.Options["html/canvas_resize_policy"]; ok || got.Options["variant/thread_support"] != "false" {
		t.Errorf("stray options merged: %v\n%s", got.Options, out)
	}
}

func TestStockPresetIsTheEditorsDefault(t *testing.T) {
	// A project Web preset with nothing set exports as the stock one does.
	bare, _, _ := ProjectWebPreset([]byte("[preset.0]\nname=\"W\"\nplatform=\"Web\"\nexport_filter=\"all_resources\"\n"), "")
	stock := AddPresets(nil, Preset{Name: "x", Template: "/t.zip"})
	again, _, _ := ProjectWebPreset(stock, "x")
	if again.Setting("export_filter") != "all_resources" || again.Options["variant/thread_support"] != "false" ||
		again.Options["vram_texture_compression/for_desktop"] != "true" || bare.Check() != nil {
		t.Errorf("stock preset %+v", again)
	}
}

// The editor loads no preset at all from an export_presets.cfg it cannot
// parse, such as one with a merge conflict, so exporting with the project's
// preset, or one gdslim adds, would fail only after the template build.
func TestProjectWebPresetRefusesAFileGodotCannotParse(t *testing.T) {
	cfg := presetsCfg + "\n<<<<<<< HEAD\nx=1\n=======\nx=2\n>>>>>>> other\n"
	for _, name := range []string{"", "Web"} {
		if _, ok, err := ProjectWebPreset([]byte(cfg), name); ok || err == nil || !strings.Contains(err.Error(), "-export-preset none") {
			t.Errorf("%q: %v, %v", name, ok, err)
		}
	}
}

// AddPresets writes any name, exclude filter and template path so that the
// editor reads each back exactly, and adds nothing else: no value can end a
// string early and start a key or a section of its own.
func FuzzAddPresetsValues(f *testing.F) {
	f.Add("gdslim slim", "tests/*, *.md", "/t/slim.zip", false)
	f.Add("a\"b", "x\"\n[preset.9]\nplatform=\"Web\"\n", `C:\t\s.zip"`, true)
	f.Add("\\", "\\\"", "\\u0041;x", false)
	f.Add("é中😀", "\r\n=;[]{}", "\x01\x7f", true)
	f.Add("0", "0000000\xc4", "\xab0", true) // valid only together
	f.Fuzz(func(t *testing.T, name, exclude, template string, debug bool) {
		for _, v := range []string{name, exclude, template} {
			if strings.ContainsRune(v, 0) || !utf8.ValidString(v) {
				return // never given: ParseExcludes refuses both
			}
		}
		base, _, _ := ProjectWebPreset([]byte(presetsCfg), "")
		out := AddPresets([]byte(presetsCfg), Preset{Name: name, Base: base, ExcludeFilter: exclude, Template: template, Debug: debug})
		values, err := analyze.ParseConfig(out)
		if err != nil {
			t.Fatalf("%v in\n%s", err, out)
		}
		before := analyze.ConfigValues([]byte(presetsCfg))
		for k, v := range before {
			if values[k] != v {
				t.Fatalf("%s changed: %q, was %q", k, values[k], v)
			}
		}
		var added []string
		for k := range values {
			if _, ok := before[k]; !ok && !strings.HasPrefix(k, "preset.3/") && !strings.HasPrefix(k, "preset.3.options/") {
				added = append(added, k)
			}
		}
		if len(added) > 0 {
			t.Fatalf("added outside preset.3: %q\n%s", added, out)
		}
		got := WebPreset{Index: 3, Settings: sectionValuesOf(values, "preset.3"), Options: sectionValuesOf(values, "preset.3.options")}
		which := "custom_template/release"
		if debug {
			which = "custom_template/debug"
		}
		if n, _ := analyze.ConfigString(got.Settings["name"]); n != name || got.Setting("exclude_filter") != exclude || got.Option(which) != template {
			t.Fatalf("read back %q, %q, %q from\n%s", got.Settings["name"], got.Settings["exclude_filter"], got.Options[which], out)
		}
		if !debug {
			checkCarried(t, base, got, name)
		}
	})
}

func sectionValuesOf(values map[string]string, section string) map[string]string {
	out := map[string]string{}
	for k, v := range values {
		if key, ok := strings.CutPrefix(k, section+"/"); ok {
			out[key] = v
		}
	}
	return out
}

func FuzzWebPreset(f *testing.F) {
	f.Add([]byte(presetsCfg), "")
	f.Add([]byte(presetsCfg), "Web (staging)")
	f.Add([]byte("[preset.0]\nname=\"A\"\nplatform=\"Web\"\n[preset.0.options]\n\"k=\\\"v\"=[1, {\"a\": \"]\"}]\n"), "A")
	f.Add([]byte("[preset.1]\nname=\"A\"\nplatform=\"Web\"\n[preset.0.options]\nx=1\n"), "")
	f.Add([]byte("[preset.0]\n"), "")
	f.Fuzz(func(t *testing.T, cfg []byte, name string) {
		base, ok, err := ProjectWebPreset(cfg, name)
		_, parseErr := analyze.ParseConfig(cfg)
		if (parseErr != nil) != (err != nil && errors.As(err, new(*analyze.ConfigError))) {
			t.Fatalf("ParseConfig: %v, ProjectWebPreset: %v", parseErr, err)
		}
		if err != nil || !ok {
			if name == "" && err != nil && parseErr == nil {
				t.Fatalf("no name asked for, but %v", err)
			}
			base = WebPreset{}
		}
		if ok {
			_ = base.Check()
			_ = base.Notes()
		}
		out := AddPresets(cfg,
			Preset{Name: "gdslim fuzz official", Base: base, ExcludeFilter: "a/*", Template: "/o.zip"},
			Preset{Name: "gdslim fuzz slim", Base: base, ExcludeFilter: "a/*, b\"/*", Template: `C:\s.zip`})
		if !bytes.HasPrefix(out, cfg) {
			t.Fatal("the original changed")
		}
		// Where Godot's parser stops in the original (an open string), it
		// never reaches what follows either: skip those.
		if analyze.ConfigValues(append(bytes.Clone(cfg), "\n[gdslim_check]\nk=1\n"...))["gdslim_check/k"] != "1" {
			return
		}
		if bytes.Contains(cfg, []byte("gdslim fuzz")) {
			return
		}
		if !ok {
			base = StockWebPreset()
		}
		for _, n := range []string{"gdslim fuzz official", "gdslim fuzz slim"} {
			got, found, err := ProjectWebPreset(out, n)
			if !found || err != nil {
				t.Fatalf("%s not found (%v) in\n%q", n, err, out)
			}
			checkCarried(t, base, got, n)
		}
		slim, _, _ := ProjectWebPreset(out, "gdslim fuzz slim")
		if slim.Setting("exclude_filter") != "a/*, b\"/*" || slim.Option("custom_template/release") != `C:\s.zip` {
			t.Fatalf("slim = %+v", slim)
		}
	})
}
