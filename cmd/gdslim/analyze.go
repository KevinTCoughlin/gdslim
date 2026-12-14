package main

import (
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

	"github.com/kevintcoughlin/gdslim/internal/analyze"
)

const analyzeUsage = `usage: gdslim analyze [flags] <project>

Scans a Godot project and writes a build profile (.gdbuild) that disables the
engine classes the project does not use and sets the build options (2D, 3D,
physics, XR, ...) and turns off the engine modules it does not need. Prints a
JSON report on stdout.

Flags:
`

// repeated collects a flag given more than once.
type repeated []string

func (r *repeated) String() string     { return fmt.Sprint(*r) }
func (r *repeated) Set(v string) error { *r = append(*r, v); return nil }

// analyzeReport is the JSON gdslim analyze prints.
type analyzeReport struct {
	GodotVersion    string          `json:"godot_version"`
	Profile         string          `json:"profile"`
	UsedClasses     []string        `json:"used_classes"`
	DisabledClasses []string        `json:"disabled_classes"`
	BuildOptions    map[string]bool `json:"build_options"`
	Modules         modulesReport   `json:"modules"`
}

// modulesReport says which engine modules the profile keeps, and why, and
// which it turns off. Modules a build option or the platform decides are
// left out.
type modulesReport struct {
	Kept     map[string]string `json:"kept"`
	Disabled []string          `json:"disabled"`
}

func newModulesReport(choices map[string]analyze.ModuleChoice) modulesReport {
	r := modulesReport{Kept: map[string]string{}, Disabled: []string{}}
	for _, name := range slices.Sorted(maps.Keys(choices)) {
		c := choices[name]
		switch {
		case c.Keep:
			r.Kept[name] = c.Why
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
	flags.Var(&excludes, "exclude", "a path the export leaves out, as a regular expression over the whole\nslash-separated path from the project root (repeatable), e.g. 'tests/.*'")
	version := flags.String("godot", "", "the Godot version, such as 4.8 (default: from project.godot)")
	out := flags.String("o", "gdslim.gdbuild", "where to write the build profile")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return 2
	}
	excluded, err := analyze.CompileExcludes(excludes)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim analyze: -exclude: %v\n", err)
		return 2
	}
	if err := analyzeProject(flags.Arg(0), *version, excluded, *out, stdout, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim analyze: %v\n", err)
		return 1
	}
	return 0
}

func analyzeProject(dir, version string, excluded []*regexp.Regexp, out string, stdout, stderr io.Writer) error {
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
	result, err := analyze.Analyze(os.DirFS(dir), version, excluded)
	if err != nil {
		return err
	}
	profile, err := analyze.NewBuildProfile(result.DisabledClasses, result.BuildOptions).Marshal()
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, profile, 0o644); err != nil {
		return err
	}
	report, err := json.MarshalIndent(analyzeReport{
		GodotVersion:    result.GodotVersion,
		Profile:         out,
		UsedClasses:     result.UsedClasses,
		DisabledClasses: result.DisabledClasses,
		BuildOptions:    result.BuildOptions,
		Modules:         newModulesReport(result.Modules),
	}, "", "  ")
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "%s\n", report)
	modules := newModulesReport(result.Modules)
	_, _ = fmt.Fprintf(stderr, "Godot %s: %d engine classes used, %d disabled, %d modules disabled, %d build options set; wrote %s\n",
		result.GodotVersion, len(result.UsedClasses), len(result.DisabledClasses), len(modules.Disabled), len(result.BuildOptions), out)
	return nil
}
