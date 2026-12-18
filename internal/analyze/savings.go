package analyze

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/kevintcoughlin/gdslim/internal/godotdata"
)

// Savings is a Godot version's table of what leaving a feature out of an
// export template saves: for each build option, a class group's included, the
// difference between a reference template built with everything in (from
// an empty build profile) and one built with only that option off. It is measured once
// per version (go run ./internal/godotdata/gensavings), not per project.
//
// The savings overlap, so they don't add up: disable_3d also leaves out 3D
// physics, 3D navigation and XR, each of which has an entry of its own, and
// features share code that goes only when the last of them does. A project's
// own build keeps less than the reference, so what it saves by dropping a
// feature can differ from the entry either way.
type Savings struct {
	// About says what the file is, for a reader of the JSON.
	About string `json:"about"`
	// Godot, Emscripten, Platform, Preset, Variant and Flags say what was
	// built: the source tree's version, the compiler's, and the template.
	Godot      string `json:"godot"`
	Emscripten string `json:"emscripten"`
	// NDK is the Android NDK's version, of an Android table.
	NDK      string   `json:"ndk,omitempty"`
	Platform string   `json:"platform"`
	Preset   string   `json:"preset"`
	Variant  string   `json:"variant"`
	Flags    []string `json:"flags"`
	// Baseline is the size of the reference template, with everything in.
	Baseline Size `json:"baseline"`
	// Options are the measured build options, by ID: those of BuildOptions,
	// module_<name>_enabled for the modules gdslim decides, and the options
	// of the class groups (ClassGroup.Option).
	Options map[string]OptionSaving `json:"options"`
	// Unmeasured are the options without an entry, each with the reason.
	Unmeasured map[string]string `json:"unmeasured"`
}

// Size is the size of a template's files, as an export ships them: raw,
// and each file compressed with brotli -q 11, in bytes.
type Size struct {
	Raw    int64 `json:"raw"`
	Brotli int64 `json:"brotli"`
}

// OptionSaving is what turning one build option off saves.
type OptionSaving struct {
	Size
	// With are the other options the reference build set, and SCons turned
	// off, with it: the fallback text server comes in for the advanced one,
	// and a module goes with the module it needs.
	With map[string]bool `json:"with,omitempty"`
	// Together are the other options one reference build turned off with
	// this one, for the options of features the platform doesn't build
	// (Vulkan or Wayland in a Web template). The size is what that build
	// saved with all of them off, so the most this one saves alone.
	Together []string `json:"together,omitempty"`
	// Keeping, for a class group's option, are reference builds whose
	// profile had already disabled part of the group class by class, as
	// every profile gdslim writes has.
	Keeping []KeepingSaving `json:"keeping,omitempty"`
}

// KeepingSaving is what a class group's option saves in a build that keeps
// only Kept of the group: the difference between a template whose profile
// disables the group's other classes (and what inherits from them) and one
// built with the option. Kept is sorted. It is what a project whose build
// keeps exactly those classes saves with the option.
type KeepingSaving struct {
	Kept []string `json:"kept"`
	Size
}

// Saving is the measured saving a Tip reports.
type Saving struct {
	Size
	// With and Together are the table entry's (see OptionSaving).
	With     map[string]bool `json:"with,omitempty"`
	Together []string        `json:"together,omitempty"`
	// EveryClass marks a class group's saving as measured against a build
	// with every class of the group in, because no reference build kept
	// exactly the classes this one keeps. The profile already disables the
	// rest, so the option saves this build less.
	EveryClass bool `json:"every_class,omitempty"`
}

// noEntry is Unmeasured for an option or group the table doesn't mention.
const noEntry = "no reference build has measured it"

// LoadSavings parses a savings table.
func LoadSavings(data []byte) (Savings, error) {
	var s Savings
	err := json.Unmarshal(data, &s)
	return s, err
}

// Marshal encodes the table as it is checked in.
func (s Savings) Marshal() ([]byte, error) {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Annotate sets, on each tip, the measured saving for turning the tip's
// option off (Saving), or why the table has none (Unmeasured). A class
// group's tip gets the saving of the reference build that kept exactly the
// classes of the group this build keeps (Tip.Kept), if one did; otherwise
// the saving against a build with the whole group in, marked EveryClass.
func (s Savings) Annotate(tips []Tip) {
	for i := range tips {
		tip := &tips[i]
		tip.Saving, tip.Unmeasured = nil, ""
		o, ok := s.Options[tip.Option]
		if !ok {
			tip.Unmeasured = s.why(tip.Option)
			continue
		}
		tip.Saving = &Saving{Size: o.Size, With: o.With, Together: o.Together, EveryClass: tip.Group != ""}
		for _, k := range o.Keeping {
			if tip.Group != "" && slices.Equal(k.Kept, tip.Kept) {
				tip.Saving = &Saving{Size: k.Size}
				break
			}
		}
	}
}

func (s Savings) why(name string) string {
	if why := s.Unmeasured[name]; why != "" {
		return why
	}
	return noEntry
}

// loadSavings returns the savings table of a Godot version for a platform
// ("" is Web): Web templates, or the Android engine library.
func loadSavings(version, platform string) (Savings, error) {
	read := godotdata.SavingsWeb
	if platform == PlatformAndroid {
		read = godotdata.SavingsAndroid
	}
	data, err := read(version)
	if err != nil {
		return Savings{}, err
	}
	s, err := LoadSavings(data)
	if err != nil {
		return Savings{}, fmt.Errorf("savings table for Godot %s: %w", version, err)
	}
	return s, nil
}

func loadClassGroups(version string) (map[string]ClassGroup, error) {
	data, err := godotdata.ClassGroups(version)
	if err != nil {
		return nil, err
	}
	groups, err := LoadClassGroups(data)
	if err != nil {
		return nil, fmt.Errorf("class group table for Godot %s: %w", version, err)
	}
	return groups, nil
}
