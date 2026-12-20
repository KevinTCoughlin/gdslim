package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
	"github.com/kevintcoughlin/gdslim/internal/export"
	"github.com/kevintcoughlin/gdslim/internal/godotdata"
	"github.com/kevintcoughlin/gdslim/internal/template"
)

const analyzeUsage = `usage: gdslim analyze [flags] <project>

Scans a Godot project and writes a build profile (.gdbuild) that disables the
engine classes the project does not use and sets the build options (2D, 3D,
physics, XR, ...) and turns off the engine modules it does not need. Prints a
JSON report on stdout.

With -platform android, it also reads the native library of each GDExtension
the Android export ships (the one its .gdextension file lists for android,
arm64 and release, and its dependencies) and keeps every engine class named
anywhere in it: native code reaches the engine by class name, and no scan of
scenes and scripts sees which. The report lists them under extensions. A
class the library names only at run time is for gdslim.keep. The library
must be built first.

Some classes are only named in the files the editor writes when it imports
the project. For a project that was never imported, such as a fresh clone,
or one with files the editor would import again first (added, changed or
missing their imported files since the last import, by the editor's own
md5 checks), analyze imports a copy with the Godot editor first if -editor
(or GODOT) names one. Without one it says so, and the report lists those
files under not_imported. Compressed resources, such as imported 3D
scenes, are decompressed and read; one that cannot be read is an error.

Classes a script reaches without naming them are kept too: GDScript needs
the classes in the signature of each engine method or property it calls or
reads, such as World3D for get_world_3d(). For each kept class, analyze
keeps the classes its members use, for the members the project's scripts
name, until nothing new is added; -all-members follows every member
instead. The report lists these classes under reached.

The report's tips say, for each build option the build keeps (3D, 2D
physics, the advanced text server, ...), what in the project keeps it: the
kept classes that ask for it, each with the chain of classes back to one the
project names and the file and line that name it; the project settings that
ask for it (marked default when project.godot leaves them out); the
imported file that asks for it; and, for an option no rule of its own
decides (FreeType, say), the kept option it goes with. Each tip has what a
Web template without the option saves (saving, in bytes, raw and brotli),
or with -platform android what the Android engine library saves
(libgodot_android.so for arm64-v8a, which an APK stores as it is: raw, and
compressed with brotli, a guide to what a download of it weighs),
from a table of reference builds measured once per Godot version, or why
nothing measured it (unmeasured). Savings overlap, so they don't add up,
and your own build can save more or less.

After the options, the tips cover the class groups: classes the engine
leaves out with an SCons option the editor's build profile doesn't have
(the advanced GUI classes, disable_advanced_gui). The profile disables
their classes one at a time and the editor always keeps some of them, so
it never drops a whole group; the tip says what keeps the group, what its
option saves, and how to add the option to the profile by hand.

-tips also prints the tips on stderr, one line for each thing that keeps
an option. It also lists disabled modules and why the profile keeps others.

Old class names Godot 4 still loads (Spatial, OpenSimplexNoise) keep the
class they stand for. Classes the game makes from names it builds at run
time, which no scan can see, go in a gdslim.keep file at the project root:
one class name to a line, or "module <name>" for an engine module, with
'#' comments.

-exclude takes the editor's own export filter syntax, as gdslim build does.
Files the project's Web export preset leaves out (its exclude_filter) are
left out of the scan too.

Flags:
`

// godotVersionUsage is -godot's usage, the same in analyze and build.
const godotVersionUsage = "the Godot version to analyze the project as, such as 4.8, when project.godot\n" +
	"names another or none (default: from project.godot)"

// versionLike matches a Godot version as -godot takes it, such as 4.8.
var versionLike = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*$`)

// checkGodotFlag checks -godot: empty, or a Godot version gdslim has data
// for. gdslim build's -godot named the editor before it took the version,
// so a value that is no version says where the editor goes now.
func checkGodotFlag(v string) error {
	if v == "" || slices.Contains(godotdata.Versions(), v) {
		return nil
	}
	if !versionLike.MatchString(v) {
		return fmt.Errorf("-godot %q: -godot takes the Godot version, such as 4.8; pass the editor with -editor", v)
	}
	return fmt.Errorf("-godot %s: no data for Godot %s (have %s)", v, v, strings.Join(godotdata.Versions(), ", "))
}

// suggestGodotFlag suggests -godot for a project made with another Godot
// version than the editor's, editorVersion (such as 4.8.stable), when
// gdslim has data for the editor's version: the editor upgrades the
// project when it imports the copy. It returns "" or a clause ending ", or ".
func suggestGodotFlag(editorVersion string) string {
	fields := strings.SplitN(editorVersion, ".", 3)
	if len(fields) < 2 {
		return ""
	}
	v := fields[0] + "." + fields[1]
	if !slices.Contains(godotdata.Versions(), v) {
		return ""
	}
	return fmt.Sprintf("pass -godot %s to build it as a %s project (the editor upgrades it when it imports the copy), or ", v, v)
}

// allMembersUsage is -all-members' usage, the same in analyze and build.
const allMembersUsage = "keep the classes every engine method and property of a kept class uses,\nnot only those of the members the project's scripts name"

// repeated collects a flag given more than once.
type repeated []string

func (r *repeated) String() string     { return fmt.Sprint(*r) }
func (r *repeated) Set(v string) error { *r = append(*r, v); return nil }

// analyzeReport is the JSON gdslim analyze prints.
type analyzeReport struct {
	GodotVersion string `json:"godot_version"`
	Profile      string `json:"profile"`
	// ExportPreset is the project's Web export preset whose exclude_filter
	// is part of ExcludeFilter; empty if it has none.
	ExportPreset string `json:"export_preset,omitempty"`
	// ExcludeFilter is every file pattern the scan left out, as the
	// editor's export filter: the preset's and -exclude's.
	ExcludeFilter   string   `json:"exclude_filter"`
	UsedClasses     []string `json:"used_classes"`
	DisabledClasses []string `json:"disabled_classes"`
	// Reached are the classes kept only because scripts may reach them
	// through an engine member, each with the member, as
	// "Node3D.get_world_3d".
	Reached      map[string]string `json:"reached"`
	BuildOptions map[string]bool   `json:"build_options"`
	// Needed are the build options the profile keeps only because the
	// engine does not compile without them, each with what needs it and
	// why. The editor's own rules would turn them off.
	Needed map[string]neededReport `json:"needed,omitempty"`
	// Tips say, for each build option the build keeps, what in the project
	// keeps it, and what a reference build saves without it; then the same
	// for each class group it keeps part of.
	Tips []analyze.Tip `json:"tips"`
	// Savings says which reference builds the tips' savings are from.
	Savings savingsReport `json:"savings"`
	Modules modulesReport `json:"modules"`
	// NotImported are the files the editor would import before an export
	// that were read without that import, so classes named only in what it
	// writes may be missing from the profile.
	NotImported []analyze.Unimported `json:"not_imported"`
	// Extensions are the GDExtensions whose libraries were read for the
	// engine classes they name, which the profile keeps (Android).
	Extensions []analyze.ExtensionUse `json:"extensions,omitempty"`
}

// neededReport is why the profile keeps a build option the engine does not
// compile without.
type neededReport struct {
	With string `json:"with"`
	Why  string `json:"why"`
}

func newNeededReport(needed map[string]analyze.OptionNeed) map[string]neededReport {
	if len(needed) == 0 {
		return nil
	}
	out := map[string]neededReport{}
	for option, need := range needed {
		out[option] = neededReport{With: need.With, Why: need.Why}
	}
	return out
}

// keepsOption says that a profile keeps a build option's feature: a
// disable_ option is one it does not set.
func keepsOption(option string) string {
	if strings.HasPrefix(option, "disable_") {
		return "does not set " + option
	}
	return "keeps " + option
}

// modulesReport says which engine modules the profile keeps, and why, and
// which it turns off. Modules a build option or the platform decides are
// left out.
type modulesReport struct {
	Kept     map[string]string `json:"kept"`
	Disabled []string          `json:"disabled"`
	keepers  map[string]analyze.Keeper
}

func newModulesReport(choices map[string]analyze.ModuleChoice) modulesReport {
	r := modulesReport{Kept: map[string]string{}, Disabled: []string{}, keepers: make(map[string]analyze.Keeper)}
	for _, name := range slices.Sorted(maps.Keys(choices)) {
		c := choices[name]
		switch {
		case c.Keep:
			r.Kept[name] = c.Why
			if c.ClassKeeper != nil {
				r.keepers[name] = *c.ClassKeeper
			}
		case !c.Leave:
			r.Disabled = append(r.Disabled, name)
		}
	}
	return r
}

func runAnalyze(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("analyze", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprint(stderr, analyzeUsage)
		flags.PrintDefaults()
	}
	var excludes repeated
	flags.Var(&excludes, "exclude", excludeUsage)
	presetName := flags.String("export-preset", "", exportPresetUsage)
	version := flags.String("godot", "", godotVersionUsage)
	out := flags.String("o", "gdslim.gdbuild", "where to write the build profile")
	editor := flags.String("editor", os.Getenv("GODOT"), "the Godot editor, at the project's version, to import a never-imported project with, on a copy (env GODOT)")
	var opts analyze.Options
	flags.BoolVar(&opts.AllMembers, "all-members", false, allMembersUsage)
	platform := flags.String("platform", platformWeb, platformUsage+";\nfor android, also reads the GDExtension libraries the export ships\nfor the engine classes they name, and takes the Android preset")
	androidABI := flags.String("android-abi", "", androidABIUsage+":\nthe GDExtension libraries of each are read")
	tips := flags.Bool("tips", false, "also print the report's tips on stderr: what in the project keeps each build option the build keeps,\nand what a template without it saves")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return 2
	}
	extra, err := analyze.ParseExcludes(excludes...)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim analyze: -exclude: %v\n", err)
		return 2
	}
	if err := checkGodotFlag(*version); err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim analyze: %v\n", err)
		return 2
	}
	if *platform != platformWeb && *platform != platformAndroid {
		_, _ = fmt.Fprintf(stderr, "gdslim analyze: -platform %q: want web or android\n", *platform)
		return 2
	}
	if *androidABI != "" && *platform != platformAndroid {
		_, _ = fmt.Fprintln(stderr, "gdslim analyze: -android-abi is for -platform android")
		return 2
	}
	if err := analyzeProject(flags.Arg(0), *version, *editor, *presetName, *platform, *androidABI, extra, opts, *out, *tips, stdout, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim analyze: %v\n", err)
		return 1
	}
	return 0
}

func analyzeProject(dir, version, editor, presetName, platform, androidABI string, extra analyze.Excludes, opts analyze.Options, out string, tips bool, stdout, stderr io.Writer) error {
	projectGodot, err := os.ReadFile(filepath.Join(dir, "project.godot"))
	if err != nil {
		return fmt.Errorf("%s: no project.godot, so not a Godot project", dir)
	}
	if version == "" {
		var ok bool
		if version, ok = analyze.ProjectVersion(projectGodot); !ok {
			return errors.New("cannot read the Godot version from config/features in project.godot; pass -godot")
		}
	}
	preset, err := platformPreset(dir, presetName, platform)
	if err != nil {
		return err
	}
	if platform == platformAndroid {
		abis, err := androidABIs(androidABI, preset)
		if err != nil {
			return err
		}
		opts.Target = analysisTarget(platform, preset, abis)
	}
	excluded := exportExcludes(preset, extra)
	notImported, err := analyze.StaleImports(os.DirFS(dir), version, excluded)
	if err != nil {
		return err
	}
	if len(notImported) > 0 {
		state := "was never imported"
		if analyze.HasImports(os.DirFS(dir)) {
			state = fmt.Sprintf("has %s the editor would import first (%s)", plural(len(notImported), "file"), describeUnimported(notImported))
		}
		if editor == "" {
			_, _ = fmt.Fprintf(stderr, "Note: %s %s, so the files the editor writes on import (such as imported 3D scenes) are not read; pass -editor or set GODOT to import a copy first\n", dir, state)
		} else {
			work, err := os.MkdirTemp("", "gdslim-analyze-")
			if err != nil {
				return err
			}
			defer func() { _ = os.RemoveAll(work) }()
			if err := importCopy(dir, work, editor, version, state, stderr); err != nil {
				return err
			}
			dir = filepath.Join(work, "project")
			if notImported, err = analyze.StaleImports(os.DirFS(dir), version, excluded); err != nil {
				return err
			}
			if len(notImported) > 0 {
				_, _ = fmt.Fprintf(stderr, "Note: after the import, %s still not imported (%s); classes named only in their imported files are not read\n",
					plural(len(notImported), "file is"), describeUnimported(notImported))
			}
		}
	}
	report, profile, err := profileProject(dir, version, preset, excluded, opts, notImported)
	if err != nil {
		return err
	}
	if err := writeAnalysis(&report, profile, out, stderr); err != nil {
		return err
	}
	if tips {
		writeModuleTips(stderr, report.Modules)
		writeTips(stderr, report.Tips, report.Savings)
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "%s\n", data)
	return nil
}

// profileProject analyzes the project in dir as it is, without importing
// it, and returns the report and the build profile. notImported are the
// files the editor would import first, for the report.
func profileProject(dir, version string, preset export.WebPreset, excluded analyze.Excludes, opts analyze.Options, notImported []analyze.Unimported) (analyzeReport, []byte, error) {
	result, err := analyze.AnalyzeWith(os.DirFS(dir), version, excluded, opts)
	if err != nil {
		return analyzeReport{}, nil, err
	}
	if notImported == nil {
		notImported = []analyze.Unimported{}
	}
	profile, err := analyze.NewBuildProfile(result.DisabledClasses, result.BuildOptions).Marshal()
	if err != nil {
		return analyzeReport{}, nil, err
	}
	return analyzeReport{
		GodotVersion:    result.GodotVersion,
		ExportPreset:    preset.Name,
		ExcludeFilter:   excluded.Filter(),
		UsedClasses:     result.UsedClasses,
		DisabledClasses: result.DisabledClasses,
		Reached:         result.Reached,
		BuildOptions:    result.BuildOptions,
		Needed:          newNeededReport(result.Needed),
		Tips:            result.Tips,
		Savings:         newSavingsReport(result.Savings),
		Modules:         newModulesReport(result.Modules),
		NotImported:     notImported,
		Extensions:      result.Extensions,
	}, profile, nil
}

// writeAnalysis writes the build profile to out, records where in the
// report, and sums it up on stderr.
func writeAnalysis(report *analyzeReport, profile []byte, out string, stderr io.Writer) error {
	if err := os.WriteFile(out, profile, 0o644); err != nil {
		return err
	}
	report.Profile = out
	for _, option := range slices.Sorted(maps.Keys(report.Needed)) {
		need := report.Needed[option]
		_, _ = fmt.Fprintf(stderr, "Note: the profile %s, because the build keeps %s: %s\n", keepsOption(option), need.With, need.Why)
	}
	_, _ = fmt.Fprintf(stderr, "Godot %s: %d engine classes used, %d reached through members, %d disabled, %d modules disabled, %d build options set; wrote %s\n",
		report.GodotVersion, len(report.UsedClasses), len(report.Reached), len(report.DisabledClasses), len(report.Modules.Disabled), len(report.BuildOptions), out)
	return nil
}

// savingsNote says how to read the tips' savings.
const savingsNote = "Each saving is what a reference template built with only that option off is smaller by than one with " +
	"everything in. Savings overlap, so they don't add up, and a project's own build, which keeps less, can save more or less."

// savingsReport says where the tips' savings are from: the reference
// builds of analyze.Savings.
type savingsReport struct {
	Godot      string `json:"godot"`
	Emscripten string `json:"emscripten"`
	NDK        string `json:"ndk,omitempty"`
	Platform   string `json:"platform"`
	// Unit says what the sizes are of.
	Unit     string       `json:"unit,omitempty"`
	Preset   string       `json:"preset"`
	Variant  string       `json:"variant"`
	Baseline analyze.Size `json:"baseline"`
	Note     string       `json:"note"`
}

func newSavingsReport(s analyze.Savings) savingsReport {
	r := savingsReport{Godot: s.Godot, Emscripten: s.Emscripten, NDK: s.NDK, Platform: s.Platform, Preset: s.Preset,
		Variant: s.Variant, Baseline: s.Baseline, Note: savingsNote}
	if s.Godot != "" {
		r.Unit = savingsUnit(s.Platform)
	}
	return r
}

func writeModuleTips(w io.Writer, modules modulesReport) {
	if len(modules.Disabled) == 0 && len(modules.Kept) == 0 {
		return
	}
	_, _ = fmt.Fprintln(w, "Modules (savings not measured):")
	if len(modules.Disabled) > 0 {
		_, _ = fmt.Fprintf(w, "  disabled: %s\n", strings.Join(modules.Disabled, ", "))
	}
	for _, name := range slices.Sorted(maps.Keys(modules.Kept)) {
		why := modules.Kept[name]
		if k, ok := modules.keepers[name]; ok {
			why = describeKeeper(k)
		}
		_, _ = fmt.Fprintf(w, "  keeps %s: %s\n", name, why)
	}
}

// writeTips prints tips for people: each option the build keeps with what
// a reference build saves without it, then a line for each thing in the
// project that keeps it, and last where the savings are from.
func writeTips(w io.Writer, tips []analyze.Tip, from savingsReport) {
	if len(tips) == 0 {
		_, _ = fmt.Fprintln(w, "Tips: the project keeps no build option the profile could turn off")
		return
	}
	_, _ = fmt.Fprintln(w, "Tips: what in the project keeps each build option the build keeps, and what a template without it saves")
	for _, tip := range tips {
		name := tip.Option
		if tip.Group != "" {
			name += fmt.Sprintf(" (class group %s: keeps %s)", tip.Group, strings.Join(tip.Kept, ", "))
		}
		_, _ = fmt.Fprintf(w, "%s: %s\n", name, describeSaving(tip))
		var always []string
		for _, k := range tip.KeptBy {
			if tip.Group != "" && len(k.Chain) == 1 && k.Chain[0].How == "always" {
				always = append(always, k.Class)
				continue
			}
			_, _ = fmt.Fprintf(w, "  %s\n", describeKeeper(k))
		}
		if len(always) > 0 {
			_, _ = fmt.Fprintf(w, "  the editor always keeps %s\n", strings.Join(always, ", "))
		}
		if tip.ByProject != nil {
			_, _ = fmt.Fprintf(w, "  %s\n", describeGroupAction(tip))
		}
	}
	if from.Godot == "" {
		_, _ = fmt.Fprintln(w, "Savings: no reference builds have been measured for this platform and Godot version")
		return
	}
	unit := ""
	if from.Platform != "web" {
		unit = "; sizes are of " + savingsUnit(from.Platform)
	}
	_, _ = fmt.Fprintf(w, "Savings: measured on Godot %s %s templates (%s preset, %s) of %s raw, %s brotli with everything in%s. %s\n",
		from.Godot, platformName(from.Platform), from.Preset, from.Variant, megabytes(from.Baseline.Raw), megabytes(from.Baseline.Brotli),
		unit, savingsNote)
}

func platformName(p string) string {
	switch p {
	case "web":
		return "Web"
	case "android":
		return "Android"
	}
	return p
}

// savingsUnit says what a savings table's sizes are of.
func savingsUnit(p string) string {
	if p == "android" {
		return "the engine library, libgodot_android.so, which an APK stores as it is (raw), each also compressed with brotli -q 11"
	}
	return "every file of the template, raw, and each compressed with brotli -q 11"
}

// describeSaving says what a template without the tip's option saves, or
// that no reference build measured it, and why.
func describeSaving(tip analyze.Tip) string {
	s := tip.Saving
	switch {
	case s == nil:
		return "no measured saving (" + tip.Unmeasured + ")"
	case s.Raw == 0 && s.Brotli == 0:
		return "saves nothing: the template is the same without it"
	case len(s.Together) > 0:
		return fmt.Sprintf("saves at most %s raw, %s brotli: that is what a template without it and %s saves",
			savedBytes(s.Raw), savedBytes(s.Brotli), plural(len(s.Together), "other option"))
	case s.Raw <= 0:
		return fmt.Sprintf("saves nothing (measured %+d bytes raw, %+d brotli)", s.Raw, s.Brotli)
	}
	out := fmt.Sprintf("saves %s raw, %s brotli", savedBytes(s.Raw), savedBytes(s.Brotli))
	if s.EveryClass {
		return "saves at most " + strings.TrimPrefix(out, "saves ") + ": measured against a build with every class of the group, and the profile already disables the rest"
	}
	if len(s.With) > 0 {
		var with []string
		for _, o := range slices.Sorted(maps.Keys(s.With)) {
			state := "off"
			if s.With[o] != strings.HasPrefix(o, "disable_") {
				state = "on"
			}
			with = append(with, o+" "+state)
		}
		out += ", measured with " + strings.Join(with, ", ")
	}
	return out
}

// savedBytes is megabytes, or kilobytes for what would round to 0.0x MB.
func savedBytes(n int64) string {
	if n < 99_500 && n > -99_500 {
		return fmt.Sprintf("%.1f kB", float64(n)/1e3)
	}
	return megabytes(n)
}

// describeGroupAction says how a class group's option gets into a build:
// no profile gdslim writes sets it.
func describeGroupAction(tip analyze.Tip) string {
	set := fmt.Sprintf("add %q: true to the profile's disabled_build_options and build with -profile", tip.Option)
	if *tip.ByProject {
		return "gdslim never sets this option, and the classes the editor always keeps stay in every profile: to drop the group, do without the classes above, then " + set
	}
	return "nothing the project names keeps it, but gdslim never sets this option: to drop the group, " + set
}

// describeKeeper says in a line what keeps an option, from the project
// outwards: "level.tscn:3 uses MeshInstance3D, which inherits from Node3D".
func describeKeeper(k analyze.Keeper) string {
	switch {
	case k.Class != "":
		if len(k.Chain) == 0 {
			return "the build keeps " + k.Class
		}
		last := k.Chain[len(k.Chain)-1]
		var b strings.Builder
		switch {
		case last.How == "always":
			b.WriteString("the editor always keeps " + last.Class)
		case k.Source != nil && k.Source.Line > 0:
			fmt.Fprintf(&b, "%s:%d uses %s", k.Source.Path, k.Source.Line, last.Class)
		case k.Source != nil:
			fmt.Fprintf(&b, "%s uses %s", k.Source.Path, last.Class)
		default:
			b.WriteString("the project uses " + last.Class)
		}
		for i := len(k.Chain) - 2; i >= 0; i-- {
			l := k.Chain[i]
			switch l.How {
			case "ancestor":
				b.WriteString(", which inherits from " + l.Class)
			case "dependency":
				b.WriteString(", which depends on " + l.Class)
			case "member":
				fmt.Fprintf(&b, ", whose %s uses %s", l.Member, l.Class)
			default:
				fmt.Fprintf(&b, ", which keeps %s", l.Class)
			}
		}
		return b.String()
	case k.Setting != "":
		value, err := json.Marshal(k.Value)
		if err != nil {
			value = []byte(fmt.Sprint(k.Value))
		}
		if k.Default {
			return fmt.Sprintf("%s is %s by default (project.godot leaves it out)", k.Setting, value)
		}
		return fmt.Sprintf("project.godot sets %s to %s", k.Setting, value)
	case k.Import != "":
		return k.Import + " asks for it"
	case k.Needs != "":
		return fmt.Sprintf("the build keeps %s: %s", k.Option, k.Needs)
	case k.Option != "":
		return "it goes with " + k.Option + ", which the build keeps"
	}
	return "unknown"
}

// plural counts n things: "1 file", "2 files"; "1 file is", "2 files are".
func plural(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	if noun, ok := strings.CutSuffix(thing, " is"); ok {
		return fmt.Sprintf("%d %ss are", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

// describeUnimported names the first few files and why each needs an import.
func describeUnimported(files []analyze.Unimported) string {
	var parts []string
	for _, f := range files[:min(3, len(files))] {
		parts = append(parts, f.Path+": "+f.Why)
	}
	if len(files) > 3 {
		parts = append(parts, fmt.Sprintf("%d more", len(files)-3))
	}
	return strings.Join(parts, "; ")
}

// importCopy copies the project to work/project and imports it with the
// editor, which must be at the project's Godot version.
// state says why, such as "was never imported".
func importCopy(dir, work, editorPath, version, state string, stderr io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	ctx, stop := interruptible(ctx)
	defer stop()
	log, err := os.Create(filepath.Join(work, "godot.log"))
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	editor := export.Editor{Path: editorPath, Log: log}
	editorVersion, err := editor.Version(ctx)
	if err != nil {
		return fmt.Errorf("cannot run the Godot editor %s to import the project, which %s: pass -editor with a Godot %s editor, or -editor \"\" to analyze the project as it is",
			editorPath, state, version)
	}
	if !template.EditorMatches(editorVersion, version) {
		return fmt.Errorf("the editor %s is %s, but the project is for Godot %s: pass -editor with a %s editor", editorPath,
			strings.TrimSpace(editorVersion), version, version)
	}
	project := filepath.Join(work, "project")
	unread, err := export.CopyProject(dir, project, export.CopyOptions{})
	if err != nil {
		return fmt.Errorf("copying the project: %w", err)
	}
	noteLeftOut(stderr, unread)
	_, _ = fmt.Fprintf(stderr, "%s %s: importing a copy with %s...\n", dir, state, editorPath)
	start := time.Now()
	if err := editor.Import(ctx, project); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(project, ".godot", "imported")); err != nil {
		data, _ := os.ReadFile(log.Name())
		return fmt.Errorf("the editor imported nothing: %s", lastLines(string(data), 5))
	}
	_, _ = fmt.Fprintf(stderr, "Imported in %.0f s\n", time.Since(start).Seconds())
	return nil
}

// lastLines returns the last n lines of text.
func lastLines(text string, n int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// noteLeftOut says which files the project's copy leaves out.
func noteLeftOut(stderr io.Writer, unread *analyze.Unread) {
	if unread == nil || len(unread.Files) == 0 {
		return
	}
	var folders []string
	for _, f := range unread.Folders[:min(4, len(unread.Folders))] {
		folders = append(folders, fmt.Sprintf("%s (%.1f MB)", f.Path, float64(f.Bytes)/1e6))
	}
	if n := len(unread.Folders) - len(folders); n > 0 {
		folders = append(folders, fmt.Sprintf("%d more", n))
	}
	_, _ = fmt.Fprintf(stderr, "Copy: left out %s (%.1f MB) the editor does not read, in %s\n",
		plural(len(unread.Files), "file"), float64(unread.Bytes)/1e6, strings.Join(folders, ", "))
}
