package export

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
)

// WebPreset is a Web export preset as export_presets.cfg holds it: the
// settings of its [preset.N] section and the options of [preset.N.options],
// each value's text exactly as written, so that every option, including
// ones gdslim knows nothing about, reaches the editor as the developer set
// it.
type WebPreset struct {
	// Name is the preset's name; empty for the stock preset.
	Name string `json:"name,omitempty"`
	// Index is N in [preset.N]; -1 for the stock preset.
	Index    int               `json:"-"`
	Settings map[string]string `json:"-"`
	Options  map[string]string `json:"options"`
}

// StockWebPreset is the preset gdslim exports with when the project has no
// Web preset of its own: every resource, and the 4.8 editor's defaults for
// a new Web preset (no threads, no extensions, VRAM compression for
// desktop).
func StockWebPreset() WebPreset {
	return WebPreset{
		Index: -1,
		Settings: map[string]string{
			"export_filter":  `"all_resources"`,
			"include_filter": `""`,
			"exclude_filter": `""`,
		},
		Options: map[string]string{
			"variant/extensions_support":           "false",
			"variant/thread_support":               "false",
			"vram_texture_compression/for_desktop": "true",
			"vram_texture_compression/for_mobile":  "false",
		},
	}
}

// Stock reports whether p is the stock preset.
func (p WebPreset) Stock() bool { return p.Index < 0 }

// ProjectWebPreset returns the Web preset of an export_presets.cfg that the
// developer exports with. With a name, it is the Web preset of that name.
// Without one, it is the Web preset the editor runs (the one named in
// [runnable_presets], or one marked runnable=true, as older editors wrote),
// or else the first. Like the editor, it reads preset.0, preset.1, ... up to
// the first missing index. ok is false when there is none (an error if a
// name was asked for).
//
// A file Godot cannot parse is an error: the editor then loads none of its
// presets, so no export with any of them, or with one gdslim adds, would
// run.
func ProjectWebPreset(cfg []byte, name string) (p WebPreset, ok bool, err error) {
	return ProjectPreset(cfg, "Web", name)
}

// ProjectPreset is ProjectWebPreset for the presets of another platform, by
// the name export_presets.cfg gives it, such as "Android".
func ProjectPreset(cfg []byte, platformName, name string) (p WebPreset, ok bool, err error) {
	values, err := analyze.ParseConfig(cfg)
	if err != nil {
		return WebPreset{}, false, fmt.Errorf("export_presets.cfg does not parse at %w, so the Godot editor loads none of its export presets: "+
			"fix it, or pass -export-preset none to export with gdslim's stock preset", err)
	}
	runnable, _ := analyze.ConfigString(values["runnable_presets/"+platformName])
	var web []WebPreset
	var legacy = -1
	for i := 0; ; i++ {
		section := "preset." + strconv.Itoa(i)
		settings := sectionValues(values, section)
		if settings == nil {
			break
		}
		if platform, _ := analyze.ConfigString(settings["platform"]); platform != platformName {
			continue
		}
		n, _ := analyze.ConfigString(settings["name"])
		web = append(web, WebPreset{Name: n, Index: i, Settings: settings, Options: sectionValues(values, section+".options")})
		if legacy < 0 && truthy(settings["runnable"]) {
			legacy = len(web) - 1
		}
	}
	find := func(want string) (WebPreset, bool) {
		for _, w := range web {
			if w.Name == want {
				return w, true
			}
		}
		return WebPreset{}, false
	}
	switch {
	case name != "":
		if w, ok := find(name); ok {
			return w.withOptions(), true, nil
		}
		names := make([]string, len(web))
		for i, w := range web {
			names[i] = strconv.Quote(w.Name)
		}
		if len(names) == 0 {
			return WebPreset{}, false, fmt.Errorf("the project has no %s export preset named %q, and no %s preset at all", platformName, name, platformName)
		}
		return WebPreset{}, false, fmt.Errorf("the project has no %s export preset named %q (it has %s)", platformName, name, strings.Join(names, ", "))
	case len(web) == 0:
		return WebPreset{}, false, nil
	}
	if w, ok := find(runnable); ok && runnable != "" {
		return w.withOptions(), true, nil
	}
	if legacy >= 0 {
		return web[legacy].withOptions(), true, nil
	}
	return web[0].withOptions(), true, nil
}

func (p WebPreset) withOptions() WebPreset {
	if p.Options == nil {
		p.Options = map[string]string{}
	}
	return p
}

// sectionValues returns the values of one section, by key, or nil if none
// of its keys has a value. Godot's ConfigFile has no such section either:
// it makes one only to hold a value.
func sectionValues(values map[string]string, section string) map[string]string {
	var out map[string]string
	for k, v := range values {
		if key, ok := strings.CutPrefix(k, section+"/"); ok {
			if out == nil {
				out = map[string]string{}
			}
			out[key] = v
		}
	}
	return out
}

// truthy is how a Variant read from a config value converts to a bool: true,
// a number other than 0 or a non-empty string are true; false, 0, "", null
// and an absent value are false. Any other value (an array, a vector) counts
// as true, so that a setting gdslim cannot read is never taken as off.
func truthy(text string) bool {
	switch text {
	case "", "false", "null", "nil":
		return false
	case "true":
		return true
	}
	if s, ok := analyze.ConfigString(text); ok {
		return s != ""
	}
	if f, err := strconv.ParseFloat(text, 64); err == nil {
		return f != 0
	}
	return true
}

// Setting returns the string value of a [preset.N] setting, such as
// exclude_filter; empty if it is absent or not a string.
func (p WebPreset) Setting(key string) string {
	s, _ := analyze.ConfigString(p.Settings[key])
	return s
}

// Option returns the string value of an option, such as
// html/custom_html_shell; empty if it is absent or not a string.
func (p WebPreset) Option(key string) string {
	s, _ := analyze.ConfigString(p.Options[key])
	return s
}

// Threads reports whether the preset turns on thread support
// (variant/thread_support), which picks the threads template variant. A
// value gdslim cannot read (not a bool, number or string) is an error: the
// template has to match what the editor reads.
func (p WebPreset) Threads() (bool, error) {
	text := p.Options["variant/thread_support"]
	if !scalar(text) {
		return false, fmt.Errorf("the project's Web export preset %q sets thread support (variant/thread_support) to %s, which gdslim cannot read: set it to true or false, or pass -export-preset none to export with gdslim's stock preset",
			p.Name, text)
	}
	return truthy(text), nil
}

// scalar reports whether a config value is one truthy reads exactly: a
// bool, null, a number or a string, or absent.
func scalar(text string) bool {
	switch text {
	case "", "true", "false", "null", "nil":
		return true
	}
	if _, ok := analyze.ConfigString(text); ok {
		return true
	}
	_, err := strconv.ParseFloat(text, 64)
	return err == nil
}

// Check says why gdslim cannot export with the preset: it asks for
// GDExtension support, which needs a dynamically linked (dlink) template,
// or its thread support cannot be read. Thread support itself is a template
// variant gdslim builds (Threads).
func (p WebPreset) Check() error {
	if _, err := p.Threads(); err != nil {
		return err
	}
	if truthy(p.Options["variant/extensions_support"]) {
		return fmt.Errorf("the project's Web export preset %q turns on GDExtension support (variant/extensions_support), which gdslim does not build: "+
			"it needs a dynamically linked (dlink) template, and an extension can call any engine class, which analyzing the project cannot see, "+
			"so no profile is safe for it. Turn it off in the preset if the project loads no GDExtension on the Web, "+
			"or pass -export-preset none to export with gdslim's stock preset", p.Name)
	}
	return nil
}

// Notes says what gdslim changes in the preset when it exports with it.
func (p WebPreset) Notes() []string {
	var notes []string
	if truthy(p.Settings["encrypt_pck"]) || truthy(p.Settings["encrypt_directory"]) {
		notes = append(notes, "encryption is turned off: gdslim's templates are built without an encryption key")
	}
	if p.Option("custom_template/release") != "" || p.Option("custom_template/debug") != "" {
		notes = append(notes, "the preset's custom templates are replaced by the official and the slim one")
	}
	return notes
}

// presetConfig returns the [preset.i] and [preset.i.options] sections that
// export with base's settings and options, under another name, with the
// given template and exclude filter, and encryption off. The template is
// the debug one if debug is set, else the release one; the other is empty.
// The keys of stray, options already at that index, that base doesn't set
// are erased.
//
// platform is the preset's platform ("" is Web), and set are options
// written last, over base's and the templates.
func presetConfig(i int, base WebPreset, platform, name, template string, debug bool, exclude string, set, stray map[string]string) string {
	if base.Settings == nil && base.Options == nil {
		base = StockWebPreset()
	}
	if platform == "" {
		platform = "Web"
	}
	settings := maps.Clone(base.Settings)
	if settings == nil {
		settings = map[string]string{}
	}
	for k, v := range map[string]string{
		"name":              quote(name),
		"platform":          quote(platform),
		"runnable":          "false",
		"export_path":       `""`,
		"exclude_filter":    quote(exclude),
		"encrypt_pck":       "false",
		"encrypt_directory": "false",
	} {
		settings[k] = v
	}
	options := maps.Clone(base.Options)
	if options == nil {
		options = map[string]string{}
	}
	for k := range stray {
		if _, ok := options[k]; !ok {
			options[k] = "null"
		}
	}
	options["custom_template/debug"], options["custom_template/release"] = `""`, quote(template)
	if debug {
		options["custom_template/debug"], options["custom_template/release"] = quote(template), `""`
	}
	maps.Copy(options, set)

	n := strconv.Itoa(i)
	var b strings.Builder
	write := func(section string, values map[string]string, first ...string) {
		b.WriteString("\n[" + section + "]\n\n")
		keys := slices.Sorted(maps.Keys(values))
		for _, k := range first {
			b.WriteString(configKey(k) + "=" + values[k] + "\n")
		}
		for _, k := range keys {
			if !slices.Contains(first, k) {
				b.WriteString(configKey(k) + "=" + values[k] + "\n")
			}
		}
	}
	write("preset."+n, settings, "name", "platform")
	write("preset."+n+".options", options)
	return b.String()
}

// configKey writes a key as Godot's config parser reads it back: bare when
// it can be, else quoted.
func configKey(k string) string {
	safe := func(r rune) bool {
		return r == '_' || r == '/' || r == '.' || r == '-' || '0' <= r && r <= '9' || 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z'
	}
	if k != "" && strings.IndexFunc(k, func(r rune) bool { return !safe(r) }) < 0 {
		return k
	}
	return quote(k)
}
