package analyze

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/kevintcoughlin/gdslim/internal/godotdata"
)

// OptionNeed is one thing a Godot version does not compile without: a build
// that has With's feature needs Option's too. Godot's SConstruct does not
// check it (it turns vulkan off without RenderingDevice, and physics off
// without 3D, but not the other way round), so a profile that breaks one
// fails in the compiler, minutes into a template build.
type OptionNeed struct {
	// Platforms the need holds for (PlatformWeb, PlatformAndroid); empty
	// for every platform.
	Platforms []string `json:"platforms,omitempty"`
	// With is a build option of the editor's table, or module_<name>_enabled
	// for a module the module rules decide.
	With string `json:"with"`
	// Option is the build option, of the editor's table, the build then
	// keeps the feature of.
	Option string `json:"option"`
	// Why, for the report: it follows "the build keeps <With>:".
	Why string `json:"why"`
	// Source is the code that does not compile otherwise: Text is in File
	// of the version's source tree (CheckOptionNeeds).
	Source NeedSource `json:"source"`
}

// NeedSource names the code behind an OptionNeed.
type NeedSource struct {
	File string `json:"file"`
	Text string `json:"text"`
}

// OptionNeeds are a Godot version's needs, in the order they are applied.
type OptionNeeds struct {
	About string       `json:"about"`
	Needs []OptionNeed `json:"needs"`
}

// LoadOptionNeeds parses a needs file. A field it does not know is an
// error: a misspelled one would otherwise drop the need.
func LoadOptionNeeds(data []byte) (OptionNeeds, error) {
	var n OptionNeeds
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	err := dec.Decode(&n)
	return n, err
}

func loadOptionNeeds(version string) (OptionNeeds, error) {
	data, err := godotdata.OptionNeeds(version)
	if err != nil {
		return OptionNeeds{}, err
	}
	needs, err := LoadOptionNeeds(data)
	if err != nil {
		return OptionNeeds{}, fmt.Errorf("option needs for Godot %s: %w", version, err)
	}
	return needs, nil
}

// For returns the needs that hold for a platform ("" is Web).
func (n OptionNeeds) For(platform string) []OptionNeed {
	if platform == "" {
		platform = PlatformWeb
	}
	var out []OptionNeed
	for _, need := range n.Needs {
		if len(need.Platforms) == 0 || slices.Contains(need.Platforms, platform) {
			out = append(out, need)
		}
	}
	return out
}

// moduleOfOption returns the module module_<name>_enabled turns on or off.
func moduleOfOption(option string) (string, bool) {
	name, ok := strings.CutPrefix(option, "module_")
	if !ok {
		return "", false
	}
	return strings.CutSuffix(name, "_enabled")
}

// Unmet returns the needs a build breaks: With's feature is in it and
// Option's is not. off says which of b's options the build goes without
// (BuildOptions.off), and modules which modules it builds (DeriveModules):
// a module left alone because the platform or an option of the profile
// stops SCons from building it is not in the build.
func (b BuildOptions) unmet(needs []OptionNeed, off map[string]bool, modules map[string]ModuleChoice) []OptionNeed {
	has := func(feature string) bool {
		if isOff, ok := off[feature]; ok {
			return !isOff
		}
		module, ok := moduleOfOption(feature)
		return ok && modules[module].Keep
	}
	var out []OptionNeed
	for _, need := range needs {
		if has(need.With) && !has(need.Option) {
			out = append(out, need)
		}
	}
	return out
}

// CheckOptionNeeds checks a needs file against the tables it names things
// of: each With is a build option or a module with a rule, each Option a
// build option, each platform one gdslim builds for, and each has a why and
// a source. With src, a Godot source tree at that version, it also checks
// that each source's text is still in its file: a need whose code is gone
// may have been fixed upstream, and is to be compiled again and dropped.
func CheckOptionNeeds(needs OptionNeeds, options BuildOptions, rules ModuleRules, src fs.FS) error {
	isOption := map[string]bool{}
	for _, o := range options.Options {
		isOption[o.ID] = true
	}
	for i, need := range needs.Needs {
		where := fmt.Sprintf("need %d (%s needs %s)", i, need.With, need.Option)
		if !isOption[need.Option] {
			return fmt.Errorf("%s: %q is not a build option", where, need.Option)
		}
		if !isOption[need.With] {
			module, ok := moduleOfOption(need.With)
			if _, has := rules.Modules[module]; !ok || !has {
				return fmt.Errorf("%s: %q is neither a build option nor a module with a rule", where, need.With)
			}
		}
		for _, p := range need.Platforms {
			if p != PlatformWeb && p != PlatformAndroid {
				return fmt.Errorf("%s: unknown platform %q", where, p)
			}
		}
		if need.Why == "" || need.Source.File == "" || need.Source.Text == "" {
			return fmt.Errorf("%s: needs a why and a source (file and text)", where)
		}
		if src == nil {
			continue
		}
		code, err := fs.ReadFile(src, need.Source.File)
		if err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		if !bytes.Contains(code, []byte(need.Source.Text)) {
			return fmt.Errorf("%s: %s no longer holds %q: compile without the need, and drop it if the engine builds", where, need.Source.File, need.Source.Text)
		}
	}
	return nil
}
