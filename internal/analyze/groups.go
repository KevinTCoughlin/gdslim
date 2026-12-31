package analyze

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// ClassGroup is a set of classes the engine itself groups: the ones its
// source registers only without a preprocessor define that an SCons option
// sets, such as ADVANCED_GUI_DISABLED for disable_advanced_gui. The editor's
// build profile has no option for such a group (the options it has are in
// BuildOptions), so a profile gdslim writes disables the group's classes one
// at a time, as any other class, and never sets Option.
type ClassGroup struct {
	// Option is the SCons option that leaves the whole group out.
	Option string `json:"option"`
	// Define is the preprocessor define the option sets.
	Define string `json:"define"`
	// Classes are the classes the engine registers only without Define, sorted.
	Classes []string `json:"classes"`
}

// groupRegistrations is the file whose registrations make the groups.
const groupRegistrations = "scene/register_scene_types.cpp"

var (
	// if env["disable_advanced_gui"]:
	//     env.Append(CPPDEFINES=["ADVANCED_GUI_DISABLED"])
	sconsDefine    = regexp.MustCompile(`(?m)^if env\["(disable_\w+)"\]:\n[ \t]+env\.Append\(CPPDEFINES=\["(\w+)"\]\)`)
	registeredName = regexp.MustCompile(`\bGDREGISTER_\w*CLASS\(\s*([A-Za-z_]\w*)\s*\)`)
	// A preprocessor line: the directive and the identifier after it, if
	// any. Whitespace is what C allows inside a line, and need not be there
	// before what isn't part of a word, such as a comment or a parenthesis.
	directiveLine = regexp.MustCompile(`^#[ \t\v\f]*(\w*)[ \t\v\f]*([A-Za-z_]\w*)?`)
)

// ClassGroups reads a Godot source tree's class groups, by name (the option
// less "disable_"): for each disable_* option of SConstruct that sets a
// define and is not one of the editor's build options, the classes
// scene/register_scene_types.cpp registers inside an #ifndef of that
// define, less the names db doesn't have. An option that guards no
// registration is no group.
func ClassGroups(src fs.FS, options BuildOptions, db ClassDB) (map[string]ClassGroup, error) {
	sconstruct, err := fs.ReadFile(src, "SConstruct")
	if err != nil {
		return nil, err
	}
	registrations, err := fs.ReadFile(src, groupRegistrations)
	if err != nil {
		return nil, err
	}
	groups := map[string]ClassGroup{}
	for _, m := range sconsDefine.FindAllSubmatch(bytes.ReplaceAll(sconstruct, []byte("\r\n"), []byte("\n")), -1) {
		option, define := string(m[1]), string(m[2])
		if slices.ContainsFunc(options.Options, func(o BuildOption) bool { return o.ID == option }) {
			continue
		}
		var classes []string
		for _, name := range guardedRegistrations(registrations, define) {
			if _, ok := db[name]; ok {
				classes = append(classes, name)
			}
		}
		if len(classes) == 0 {
			continue
		}
		slices.Sort(classes)
		groups[strings.TrimPrefix(option, "disable_")] = ClassGroup{Option: option, Define: define, Classes: slices.Compact(classes)}
	}
	return groups, nil
}

// guardedRegistrations returns the classes src registers inside an
// "#ifndef define" block, at any depth, but not in that block's #else
// branch: the ones a build with the define leaves out.
func guardedRegistrations(src []byte, define string) []string {
	var names []string
	// open holds, for each conditional the line is in, whether it is an
	// #ifndef of the define still in its first branch.
	var open []bool
	for line := range strings.Lines(string(src)) {
		line = strings.TrimSpace(line)
		var directive, name string
		if m := directiveLine.FindStringSubmatch(line); m != nil {
			directive, name = m[1], m[2]
		}
		switch {
		case !strings.HasPrefix(line, "#"):
			if slices.Contains(open, true) {
				for _, m := range registeredName.FindAllStringSubmatch(line, -1) {
					names = append(names, m[1])
				}
			}
		case directive == "ifndef":
			open = append(open, name == define)
		case directive == "if" || directive == "ifdef":
			open = append(open, false)
		case directive == "else" || directive == "elif":
			if len(open) > 0 {
				open[len(open)-1] = false
			}
		case directive == "endif":
			if len(open) > 0 {
				open = open[:len(open)-1]
			}
		}
	}
	return names
}

// LoadClassGroups parses a class group table.
func LoadClassGroups(data []byte) (map[string]ClassGroup, error) {
	var groups map[string]ClassGroup
	err := json.Unmarshal(data, &groups)
	return groups, err
}

// MarshalClassGroups encodes a class group table, a class to a line.
func MarshalClassGroups(groups map[string]ClassGroup) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("{")
	for i, name := range slices.Sorted(maps.Keys(groups)) {
		g := groups[name]
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, "\n  %q: {\n    \"option\": %q,\n    \"define\": %q,\n    \"classes\": [", name, g.Option, g.Define)
		for j, class := range g.Classes {
			if j > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, "\n      %q", class)
		}
		b.WriteString("\n    ]\n  }")
	}
	b.WriteString("\n}\n")
	return b.Bytes(), nil
}

// GroupTips explains, in name order, each class group the build keeps part
// of: a Tip with Group, and the group's SCons option as Option, whose KeptBy
// are the group's kept classes that no other class of the group keeps, each
// with its chain. So an OptionButton the project uses is listed, and the
// PopupMenu it depends on is not; a PopupMenu kept by a LineEdit, which is
// no advanced GUI class, is. Kept lists every class of the group the build
// keeps.
//
// A chain that ends at a class the editor always keeps (FileDialog and
// PopupMenu inherit from Window) is in every profile, whatever the project
// uses: classes disabled one at a time never drop the whole group. Only the
// group's option does, and ByProject says whether the project stands in its
// way: whether a class the project names keeps one of the group's.
func GroupTips(groups map[string]ClassGroup, reasons map[string]Why, sources map[string]Source) []Tip {
	tips := []Tip{}
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		g := groups[name]
		tip := Tip{Option: g.Option, Group: name}
		byProject := false
		for _, class := range g.Classes {
			why, ok := reasons[class]
			if !ok {
				continue
			}
			tip.Kept = append(tip.Kept, class)
			if why.Of != "" && slices.Contains(g.Classes, why.Of) {
				continue
			}
			k := keeperOf(class, reasons, sources)
			if k.Chain[len(k.Chain)-1].How != "always" {
				byProject = true
			}
			tip.KeptBy = append(tip.KeptBy, k)
		}
		if len(tip.Kept) > 0 {
			tip.ByProject = &byProject
			tips = append(tips, tip)
		}
	}
	return tips
}
