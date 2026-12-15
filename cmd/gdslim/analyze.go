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
	"github.com/kevintcoughlin/gdslim/internal/template"
)

const analyzeUsage = `usage: gdslim analyze [flags] <project>

Scans a Godot project and writes a build profile (.gdbuild) that disables the
engine classes the project does not use and sets the build options (2D, 3D,
physics, XR, ...) and turns off the engine modules it does not need. Prints a
JSON report on stdout.

Some classes are only named in the files the editor writes when it imports
the project. For a project that was never imported, such as a fresh clone,
or one with files the editor would import again first (added, changed or
missing their imported files since the last import, by the editor's own
md5 checks), analyze imports a copy with the Godot editor first if -editor
(or GODOT) names one. Without one it says so, and the report lists those
files under not_imported. Compressed resources, such as imported 3D
scenes, are decompressed and read; one that cannot be read is an error.

Old class names Godot 4 still loads (Spatial, OpenSimplexNoise) keep the
class they stand for. Classes the game makes from names it builds at run
time, which no scan can see, go in a gdslim.keep file at the project root:
one class name to a line, or "module <name>" for an engine module, with
'#' comments.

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
	// NotImported are the files the editor would import before an export
	// that were read without that import, so classes named only in what it
	// writes may be missing from the profile.
	NotImported []analyze.Unimported `json:"not_imported"`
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
	editor := flags.String("editor", os.Getenv("GODOT"), "the Godot editor, at the project's version, to import a never-imported project with, on a copy (env GODOT)")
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
	if err := analyzeProject(flags.Arg(0), *version, *editor, excluded, *out, stdout, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim analyze: %v\n", err)
		return 1
	}
	return 0
}

func analyzeProject(dir, version, editor string, excluded []*regexp.Regexp, out string, stdout, stderr io.Writer) error {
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
	result, err := analyze.Analyze(os.DirFS(dir), version, excluded)
	if err != nil {
		return err
	}
	if notImported == nil {
		notImported = []analyze.Unimported{}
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
		NotImported:     notImported,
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
	if err := export.CopyProject(dir, project); err != nil {
		return fmt.Errorf("copying the project: %w", err)
	}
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
