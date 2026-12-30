package analyze

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/kevintcoughlin/gdslim/internal/godotdata"
)

// BuildOption is one SCons option a build profile can set, with the editor's
// rules for when a project needs it (EditorBuildProfile, in Godot's
// editor/settings/editor_build_profile.cpp).
type BuildOption struct {
	ID string `json:"id"`
	// DisableValue turns the feature off: true for disable_3d, false for
	// module_jolt_physics_enabled.
	DisableValue      bool `json:"disable_value"`
	DisabledByDefault bool `json:"disabled_by_default"`
	// ExplicitUse options are off unless a setting or an imported file asks
	// for them.
	ExplicitUse bool `json:"explicit_use"`
	// Requires: the option is off when every option listed is off.
	Requires []string `json:"requires"`
	// Classes: the option stays when any of these classes is kept.
	Classes []string `json:"classes"`
	// Settings: the option stays when a project setting has one of the values.
	Settings map[string][]any `json:"settings"`
}

// BuildOptions is a Godot version's build option table, in the editor's
// order: an option's Requires come before it.
type BuildOptions struct {
	Options []BuildOption `json:"options"`
	// SettingDefaults are the values of settings project.godot leaves out.
	SettingDefaults map[string]any `json:"setting_defaults"`
}

// LoadBuildOptions parses a build option table.
func LoadBuildOptions(data []byte) (BuildOptions, error) {
	var b BuildOptions
	err := json.Unmarshal(data, &b)
	return b, err
}

const (
	textServerAdvanced = "module_text_server_adv_enabled"
	textServerFallback = "module_text_server_fb_enabled"
)

// Disabled returns the build options a profile sets, with the values to
// write, by the editor's rules (EditorBuildProfileManager::_detect_from_project).
// Each option, in order:
//
//  1. is off if it requires options and they are all off;
//  2. otherwise stays if one of its classes is kept, a project setting has one
//     of its values, or an imported file asks for it (buildDeps);
//  3. otherwise is off if it has classes or settings to check or is
//     explicit-use, and keeps its default if it has none.
//
// The fallback text server comes in when the advanced one goes. Only options
// that differ from their defaults are returned. settings are project.godot's
// values (ConfigValues); a setting it leaves out has its default. buildDeps
// are from BuildDependencies.
//
// The editor reads settings with its own platform's overrides: on macOS
// rendering/rendering_device/driver reads driver.macos if the project sets
// it. This reads each name as written, so the answer is the same everywhere.
func (b BuildOptions) Disabled(kept map[string]bool, settings map[string]string, buildDeps map[string]string) map[string]bool {
	return b.values(b.off(kept, settings, buildDeps, nil))
}

// values returns what a profile sets for off (see Disabled).
func (b BuildOptions) values(off map[string]bool) map[string]bool {
	values := map[string]bool{}
	for _, o := range b.Options {
		if off[o.ID] != o.DisabledByDefault {
			values[o.ID] = o.DisableValue == off[o.ID]
		}
	}
	return values
}

// off says, for each option, whether the build goes without its feature, by
// Disabled's rules. An option in needed stays whatever they say: the
// engine does not compile without it (OptionNeed).
func (b BuildOptions) off(kept map[string]bool, settings map[string]string, buildDeps map[string]string, needed map[string]OptionNeed) map[string]bool {
	off := map[string]bool{}
	for _, o := range b.Options {
		off[o.ID] = o.DisabledByDefault
	}
	for _, o := range b.Options {
		if _, ok := needed[o.ID]; ok {
			off[o.ID] = false
			continue
		}
		if len(o.Requires) > 0 && !slices.ContainsFunc(o.Requires, func(r string) bool { return !off[r] }) {
			off[o.ID] = true
			continue
		}
		if slices.ContainsFunc(o.Classes, func(c string) bool { return kept[c] }) ||
			len(b.wantingSettings(o, settings)) > 0 || buildDeps[o.ID] != "" {
			continue
		}
		if o.decided() {
			off[o.ID] = true
		}
	}
	if off[textServerAdvanced] {
		off[textServerFallback] = false
	}
	return off
}

// decided reports whether a rule of o's own decides it: it has classes or
// settings to check, or is explicit-use. An option without one keeps its
// default, unless the options it requires are all off.
func (o BuildOption) decided() bool {
	return len(o.Classes) > 0 || len(o.Settings) > 0 || o.ExplicitUse
}

// wantingSettings returns the settings that ask for o's feature, sorted by
// name, each with its value; Default marks a value project.godot leaves out.
func (b BuildOptions) wantingSettings(o BuildOption, settings map[string]string) []Keeper {
	var found []Keeper
	for _, name := range slices.Sorted(maps.Keys(o.Settings)) {
		text, set := settings[name]
		value := b.SettingDefaults[name]
		if set {
			value = settingValue(text)
		}
		if slices.Contains(o.Settings[name], value) {
			found = append(found, Keeper{Setting: name, Value: value, Default: !set})
		}
	}
	return found
}

func loadBuildOptions(version string) (BuildOptions, error) {
	table, err := godotdata.BuildOptions(version)
	if err != nil {
		return BuildOptions{}, err
	}
	options, err := LoadBuildOptions(table)
	if err != nil {
		return BuildOptions{}, fmt.Errorf("build option table for Godot %s: %w", version, err)
	}
	return options, nil
}

// BuildDependencies returns the build options the project's imported files
// ask for, as Godot's importers' get_build_dependencies do, each with the
// first .import file in path order that asks. In Godot 4.8 only fonts do: one
// imported as a multichannel signed distance field needs
// module_msdfgen_enabled. It reads the .import files the editor would (see
// walkProject), skipping excluded sources.
func BuildDependencies(project fs.FS, excluded Excludes) (map[string]string, error) {
	deps := map[string]string{}
	err := walkProject(project, projectDataDir(project), excluded, func(p string) error {
		if strings.ToLower(suffix(p)) != ".import" {
			return nil
		}
		text, err := fs.ReadFile(project, p)
		if err != nil {
			return err
		}
		v := ConfigValues(text)
		if settingValue(v["remap/importer"]) == "font_data_dynamic" &&
			settingValue(v["params/multichannel_signed_distance_field"]) == true {
			if deps["module_msdfgen_enabled"] == "" {
				deps["module_msdfgen_enabled"] = p
			}
		}
		return nil
	})
	return deps, err
}
