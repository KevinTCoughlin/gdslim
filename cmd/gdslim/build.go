package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
	"github.com/kevintcoughlin/gdslim/internal/export"
	"github.com/kevintcoughlin/gdslim/internal/template"
)

const buildUsage = `usage: gdslim build [flags] <project>

Analyzes the project as gdslim analyze does (on a copy, imported first),
writes the build profile and the analysis next to the build (gdslim.gdbuild,
analyze.json), builds a custom Web export template from the profile or takes
it from the cache, then exports the project three times with the headless
editor: with the official template (official/), with the baseline template
(baseline/), and with the custom template and -exclude (slim/). With
-profile, it builds from that profile instead of analyzing. Writes
build.json in the output folder and prints it; run gdslim verify on that
folder next.

The baseline template is built from the same source tree, with the same
Emscripten and the same SCons flags as the custom one, but with no build
profile: every class and module is in, as in the official template. It is
built once per toolchain and cached. The baseline export uses the same
files as the official one, so of what the slim build saves, build.json's
sizes attribute the official-to-baseline part to the toolchain and flags,
and the baseline-to-slim part to the profile (engine files) and to -exclude
(the .pck).

The editor (-editor) and the source tree must be at the project's Godot
version, from config/features in project.godot. -godot overrides it, as in
gdslim analyze: a project saved by Godot 4.7 builds with a 4.8 editor and
-godot 4.8 (the editor upgrades the copy when it imports it); build.json
records both versions.

Both exports use the project's own Web export preset (its HTML shell, head
include, canvas resize policy, PWA, VRAM compression and exclude filter),
with encryption off; without one, gdslim's stock preset. The template
variant follows the preset: with thread support on (variant/thread_support),
all three templates are threaded (SCons threads=yes, the official
web_release.zip), else not (threads=no, web_nothreads_release.zip). A
threaded export needs a cross-origin isolated page, which gdslim verify
serves it with. -debug exports all three with debug templates
(target=template_debug, web_debug.zip or web_nothreads_debug.zip) and
--export-debug. Each variant is its own cache entry; build.json's variant
says which was built. A preset with GDExtension support is refused: it
needs a dynamically linked (dlink) template, and analyzing the project
cannot see which engine classes an extension calls.

The template build needs a Godot source tree at the editor's version, SCons
and Emscripten (the version Godot's CI uses, 6.0.12 for 4.8):

  git clone --depth 1 --branch 4.8-stable https://github.com/godotengine/godot.git
  git clone https://github.com/emscripten-core/emsdk.git
  emsdk/emsdk install 6.0.12 && emsdk/emsdk activate 6.0.12
  pip install scons

Flags:
`

// buildReport is build.json.
type buildReport struct {
	Platform string `json:"platform"`
	Preset   string `json:"preset"`
	// Variant is the template variant all three exports use: threads
	// (from the preset's thread support) and debug (-debug).
	Variant    template.Variant `json:"variant"`
	Godot      string           `json:"godot"`
	Emscripten string           `json:"emscripten"`
	// ProjectGodot is the Godot version project.godot names in
	// config/features; empty if it names none.
	ProjectGodot string `json:"project_godot,omitempty"`
	// GodotOverride is -godot: the Godot version the project was analyzed
	// as, and the editor checked against, instead of ProjectGodot.
	GodotOverride string `json:"godot_override,omitempty"`
	Profile       string `json:"profile"`
	// Analysis is the analyze report, when build analyzed the project
	// itself (no -profile).
	Analysis string `json:"analysis,omitempty"`
	// ExportPreset is the preset both exports used.
	ExportPreset presetReport `json:"export_preset"`
	// ExcludeFilter is what the slim export leaves out: the preset's
	// exclude filter and -exclude.
	ExcludeFilter string          `json:"exclude_filter"`
	Template      template.Result `json:"template"`
	// BaselineTemplate is the template built with the same toolchain and
	// flags as Template, but no profile.
	BaselineTemplate template.Result `json:"baseline_template"`
	// Official is exported with the official template: what you ship today.
	Official exportReport `json:"official"`
	// Baseline is exported with the baseline template and the official
	// export's files.
	Baseline exportReport `json:"baseline"`
	Slim     exportReport `json:"slim"`
	// Sizes compares the three exports' totals and says where the
	// difference comes from.
	Sizes sizeReport `json:"sizes"`
}

// presetReport says which export preset both exports used.
type presetReport struct {
	// Name is the project's Web export preset; empty for the stock one.
	Name string `json:"name,omitempty"`
	// Stock is true when the project has no Web preset (or -export-preset
	// none), so gdslim's stock preset was used.
	Stock bool `json:"stock"`
	// ExcludeFilter is the preset's own, which the official export uses.
	ExcludeFilter string `json:"exclude_filter"`
	// Options are the preset's options as written, the templates aside.
	Options map[string]string `json:"options"`
	// Notes say what gdslim changed, such as turning encryption off.
	Notes []string `json:"notes,omitempty"`
}

type exportReport struct {
	Dir      string       `json:"dir"`
	Template string       `json:"template"`
	Sizes    export.Sizes `json:"sizes"`
}

// buildFile is where gdslim build writes its report in the output folder.
const buildFile = "build.json"

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func defaultCache() string {
	if dir, err := os.UserCacheDir(); err == nil {
		return filepath.Join(dir, "gdslim")
	}
	return ".gdslim-cache"
}

func runBuild(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("build", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprint(stderr, buildUsage)
		flags.PrintDefaults()
	}
	platform := flags.String("platform", "web", "the platform to export for (only web so far)")
	presetName := flags.String("preset", "safe", "safe (nothing a player can see changes) or smallest (also the simpler text server)")
	profile := flags.String("profile", "", "a build profile gdslim analyze wrote\n(default: analyze the project, as gdslim analyze does)")
	var excludes repeated
	flags.Var(&excludes, "exclude", excludeUsage+";\nthe slim export and the analysis leave them out, the official export doesn't")
	exportPreset := flags.String("export-preset", "", exportPresetUsage)
	out := flags.String("o", "gdslim-web", "the output folder")
	version := flags.String("godot", "", godotVersionUsage)
	godot := flags.String("editor", envOr("GODOT", "godot"), "the Godot editor (env GODOT)")
	debug := flags.Bool("debug", false, "export with debug templates (official, baseline and slim) and --export-debug")
	official := flags.String("official-template", "", "the official template of the variant, such as web_nothreads_release.zip,\nor web_release.zip for a preset with thread support, or web_nothreads_debug.zip with -debug;\nor a folder of Godot's export templates, to take the variant's from\n(default: the one installed for the editor's version)")
	tc := template.Toolchain{}
	flags.StringVar(&tc.GodotSrc, "godot-src", os.Getenv("GODOT_SRC"), "the Godot source tree at the editor's version (env GODOT_SRC)")
	flags.StringVar(&tc.Emsdk, "emsdk", os.Getenv("EMSDK"), "the emsdk folder; empty if emcc is on PATH (env EMSDK)")
	flags.StringVar(&tc.SCons, "scons", envOr("SCONS", "scons"), "the scons command (env SCONS)")
	flags.IntVar(&tc.Jobs, "j", 0, "compile jobs at once (default: one per CPU)")
	cache := flags.String("cache", envOr("GDSLIM_CACHE", defaultCache()), "where templates are kept (env GDSLIM_CACHE)")
	var opts analyze.Options
	flags.BoolVar(&opts.AllMembers, "all-members", false, allMembersUsage+"\n(when build analyzes the project)")
	fromCache := flags.String("from-cache", "", "take both templates from the cache only, never build them: the toolchain's\nidentity that keys them, as gdslim template -identify printed it, is read\nfrom this file, and the toolchain itself is not needed. A template the cache\ndoesn't have makes build write "+template.RequestName+" and exit 4\n(gdslim serve's sandboxed jobs)")
	timeout := flags.Duration("timeout", time.Hour, "the longest the whole build may take, waiting for\nanother build in the same source tree included")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return 2
	}
	if *platform != "web" {
		_, _ = fmt.Fprintf(stderr, "gdslim build: -platform %q: only web is supported so far\n", *platform)
		return 2
	}
	preset, ok := template.Presets[*presetName]
	if !ok {
		_, _ = fmt.Fprintf(stderr, "gdslim build: -preset %q: want one of %s\n", *presetName, strings.Join(template.PresetNames(), ", "))
		return 2
	}
	extra, err := analyze.ParseExcludes(excludes...)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim build: -exclude: %v\n", err)
		return 2
	}
	if *version != "" && !versionLike.MatchString(*version) {
		// -godot named the editor before it took the version, as -editor
		// does now: scripts that pass it so still work, for now.
		editorSet := false
		flags.Visit(func(f *flag.Flag) { editorSet = editorSet || f.Name == "editor" })
		if editorSet {
			_, _ = fmt.Fprintf(stderr, "gdslim build: -godot %q: -godot takes the Godot version, such as 4.8; the editor is -editor\n", *version)
			return 2
		}
		_, _ = fmt.Fprintf(stderr, "Note: -godot takes the Godot version now, such as 4.8; pass the editor with -editor (taking %s as the editor)\n", *version)
		*godot, *version = *version, ""
	}
	if err := checkGodotFlag(*version); err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim build: %v\n", err)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	ctx, stop := interruptible(ctx)
	defer stop()
	tc.Progress = stderr
	b := builder{tc: tc, godot: *godot, cache: *cache, official: *official, debug: *debug, analyzeOpts: opts, stderr: stderr}
	if *fromCache != "" {
		data, err := os.ReadFile(*fromCache)
		if err == nil {
			b.identity = new(template.Identity)
			err = json.Unmarshal(data, b.identity)
		}
		if err == nil && (b.identity.Godot == "" || b.identity.Emscripten == "") {
			err = errors.New("no Godot or Emscripten version in it")
		}
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "gdslim build: -from-cache %s: %v\n", *fromCache, err)
			return 2
		}
	}
	report, err := b.run(ctx, flags.Arg(0), *version, *profile, *exportPreset, preset, extra, *out)
	if errors.Is(err, errNeedTemplates) {
		_, _ = fmt.Fprintf(stderr, "gdslim build: %v\n", err)
		return exitNeedTemplates
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim build: %v\n", err)
		return 1
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim build: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "%s\n", data)
	return 0
}

type builder struct {
	tc       template.Toolchain
	godot    string
	cache    string
	official string
	// debug builds and exports the debug templates.
	debug bool
	// analyzeOpts is how build analyzes the project, without -profile.
	analyzeOpts analyze.Options
	// identity, for -from-cache, is the toolchain's: templates come from
	// the cache only.
	identity *template.Identity
	stderr   io.Writer
}

// exitNeedTemplates is gdslim build's exit status when -from-cache finds
// a template missing from the cache.
const exitNeedTemplates = 4

// errNeedTemplates is build's error when -from-cache finds a template
// missing.
var errNeedTemplates = errors.New("a template is not in the cache")

func (b builder) run(ctx context.Context, project, override, profilePath, presetName string, preset template.Preset, extra analyze.Excludes, out string) (buildReport, error) {
	projectGodot, err := os.ReadFile(filepath.Join(project, "project.godot"))
	if err != nil {
		return buildReport{}, fmt.Errorf("%s: no project.godot, so not a Godot project", project)
	}
	webPreset, err := projectPreset(project, presetName)
	if err != nil {
		return buildReport{}, err
	}
	if err := webPreset.Check(); err != nil {
		return buildReport{}, err
	}
	threads, err := webPreset.Threads()
	if err != nil {
		return buildReport{}, err
	}
	variant := template.Variant{Threads: threads, Debug: b.debug}
	if webPreset.Stock() {
		_, _ = fmt.Fprintln(b.stderr, "Export: the project has no Web export preset; exporting with gdslim's stock preset")
	} else {
		_, _ = fmt.Fprintf(b.stderr, "Export: with the project's Web export preset %q\n", webPreset.Name)
	}
	excluded := exportExcludes(webPreset, extra)
	var profile []byte
	if profilePath != "" {
		if profile, err = os.ReadFile(profilePath); err != nil {
			return buildReport{}, fmt.Errorf("%v: pass the profile gdslim analyze wrote, or leave out -profile to analyze the project", err)
		}
	}
	// The version the project is analyzed as and the editor is checked
	// against: -godot, else project.godot's. With -profile and no -godot,
	// the profile already says what to build, so neither is needed.
	projectVersion, _ := analyze.ProjectVersion(projectGodot)
	version := override
	if version == "" && profilePath == "" {
		if version = projectVersion; version == "" {
			return buildReport{}, errors.New("cannot read the Godot version from config/features in project.godot; pass -godot")
		}
	}
	if override != "" && override != projectVersion {
		names := "names no Godot version"
		if projectVersion != "" {
			names = "names Godot " + projectVersion
		}
		_, _ = fmt.Fprintf(b.stderr, "Note: project.godot %s; building it as a Godot %s project (-godot)\n", names, override)
	}
	if out, err = filepath.Abs(out); err != nil {
		return buildReport{}, err
	}
	if err := checkOutput(project, out); err != nil {
		return buildReport{}, err
	}
	logs := filepath.Join(out, "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		return buildReport{}, err
	}
	// A report left from an earlier build must not outlive this one: if
	// this build fails, gdslim verify would judge the earlier one.
	for _, f := range []string{buildFile, verifyFile, analysisFile, template.RequestName} {
		if err := os.Remove(filepath.Join(out, f)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return buildReport{}, err
		}
	}

	// Check every tool before the long compile.
	var godotVersion, emscripten string
	if b.identity != nil {
		godotVersion, emscripten = b.identity.Godot, b.identity.Emscripten
	} else if godotVersion, emscripten, err = b.tc.Versions(ctx); err != nil {
		return buildReport{}, err
	}
	editorLog, err := os.Create(filepath.Join(logs, "godot.log"))
	if err != nil {
		return buildReport{}, err
	}
	defer func() { _ = editorLog.Close() }()
	editor := export.Editor{Path: b.godot, Log: editorLog}
	editorVersion, err := editor.Version(ctx)
	if err != nil {
		return buildReport{}, err
	}
	if !template.EditorMatches(editorVersion, godotVersion) {
		return buildReport{}, fmt.Errorf("the editor %s is %s, but the source tree %s is %s: use the same version for both",
			b.godot, strings.TrimSpace(editorVersion), b.tc.GodotSrc, godotVersion)
	}
	if version != "" && !template.EditorMatches(editorVersion, version) {
		if override != "" {
			return buildReport{}, fmt.Errorf("the editor %s is %s, but -godot is %s: pass the editor's version, or a %s editor and source tree",
				b.godot, strings.TrimSpace(editorVersion), override, override)
		}
		return buildReport{}, fmt.Errorf("the editor %s is %s, but project.godot names Godot %s: %suse a %s editor and source tree",
			b.godot, strings.TrimSpace(editorVersion), version, suggestGodotFlag(godotVersion), version)
	}
	official := b.official
	if official == "" {
		if official, err = export.OfficialTemplate(godotVersion, variant.TemplateName()); err != nil {
			return buildReport{}, err
		}
	} else if fi, err := os.Stat(official); err != nil {
		return buildReport{}, fmt.Errorf("-official-template: %w", err)
	} else if fi.IsDir() {
		// A folder of Godot's export templates: the variant's file in it.
		folder := official
		official = filepath.Join(folder, variant.TemplateName())
		if _, err := os.Stat(official); err != nil {
			return buildReport{}, fmt.Errorf("-official-template %s: no %s, the official template of this build's variant (%s)", folder, variant.TemplateName(), variant)
		}
	} else if err := checkOfficialName(official, variant); err != nil {
		return buildReport{}, err
	}

	// Export a copy, so the project's own presets and files stay untouched.
	// It is imported before anything else: the analysis reads what the
	// import writes, as gdslim analyze does on its own copy.
	work := filepath.Join(out, "project")
	for _, d := range []string{work, filepath.Join(out, "official"), filepath.Join(out, "baseline"), filepath.Join(out, "slim")} {
		if err := os.RemoveAll(d); err != nil {
			return buildReport{}, err
		}
	}
	// Not the output folder itself, when it is inside the project.
	if err := export.CopyProject(project, work, out); err != nil {
		return buildReport{}, fmt.Errorf("copying the project: %w", err)
	}
	_, _ = fmt.Fprintln(b.stderr, "Export: importing a copy...")
	if err := editor.Import(ctx, work); err != nil {
		return buildReport{}, err
	}
	report := buildReport{
		Platform: "web", Preset: preset.Name, Variant: variant, Godot: godotVersion, Emscripten: emscripten,
		Profile: profilePath, ProjectGodot: projectVersion, GodotOverride: override, ExcludeFilter: excluded.Filter(),
		ExportPreset: presetReport{
			Name: webPreset.Name, Stock: webPreset.Stock(), ExcludeFilter: webPreset.Setting("exclude_filter"),
			Options: maps.Clone(webPreset.Options), Notes: webPreset.Notes(),
		},
	}
	delete(report.ExportPreset.Options, "custom_template/debug")
	delete(report.ExportPreset.Options, "custom_template/release")
	if profilePath == "" {
		if profile, err = b.analyze(work, version, webPreset, excluded, out); err != nil {
			return buildReport{}, err
		}
		report.Profile = filepath.Join(out, profileFile)
		report.Analysis = filepath.Join(out, analysisFile)
	}

	tmpl, base, err := b.templates(ctx, logs, profile, preset, variant, godotVersion, emscripten, out)
	if err != nil {
		return buildReport{}, err
	}
	report.Template, report.BaselineTemplate = tmpl, base

	presets := filepath.Join(work, "export_presets.cfg")
	cfg, err := os.ReadFile(presets)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return buildReport{}, err
	}
	if _, err := analyze.ParseConfig(cfg); err != nil {
		// Only with -export-preset none: the project's preset is refused
		// above. The editor would load none of the presets added to a file
		// it cannot parse, so the copy gets gdslim's alone.
		_, _ = fmt.Fprintf(b.stderr, "Note: export_presets.cfg does not parse at %v, so the editor loads none of its presets; the copy exports with gdslim's alone\n", err)
		cfg = nil
	}
	const officialName, baselineName, slimName = "gdslim official", "gdslim baseline", "gdslim slim"
	cfg = export.AddPresets(cfg,
		export.Preset{Name: officialName, Base: webPreset, ExcludeFilter: report.ExportPreset.ExcludeFilter, Template: official, Debug: variant.Debug},
		export.Preset{Name: baselineName, Base: webPreset, ExcludeFilter: report.ExportPreset.ExcludeFilter, Template: base.Template, Debug: variant.Debug},
		export.Preset{Name: slimName, Base: webPreset, ExcludeFilter: report.ExcludeFilter, Template: tmpl.Template, Debug: variant.Debug})
	if err := os.WriteFile(presets, cfg, 0o644); err != nil {
		return buildReport{}, err
	}
	brotli, _ := exec.LookPath("brotli")
	for _, e := range []struct {
		preset   string
		template string
		into     *exportReport
	}{{officialName, official, &report.Official}, {baselineName, base.Template, &report.Baseline}, {slimName, tmpl.Template, &report.Slim}} {
		dir := filepath.Join(out, strings.TrimPrefix(e.preset, "gdslim "))
		_, _ = fmt.Fprintf(b.stderr, "Export: %s...\n", dir)
		if err := editor.Export(ctx, work, e.preset, dir, variant.Debug); err != nil {
			return buildReport{}, fmt.Errorf("%w (see %s)", err, editorLog.Name())
		}
		sizes, err := export.Measure(ctx, dir, brotli, b.cache)
		if err != nil {
			return buildReport{}, err
		}
		*e.into = exportReport{Dir: dir, Template: e.template, Sizes: sizes}
	}
	report.Sizes = compareSizes(report.Official.Sizes, report.Baseline.Sizes, report.Slim.Sizes)
	if err := writeJSON(filepath.Join(out, buildFile), report); err != nil {
		return buildReport{}, err
	}
	for line := range strings.Lines(report.Sizes.Summary()) {
		_, _ = fmt.Fprint(b.stderr, line)
	}
	_, _ = fmt.Fprintf(b.stderr, "Wrote %s\n", filepath.Join(out, buildFile))
	return report, nil
}

// outputFolders are the folders gdslim build replaces or writes into in
// its output folder.
var outputFolders = []string{"project", "official", "baseline", "slim", "logs"}

// checkOutput refuses an output folder that would remove or overwrite the
// project: the project folder itself, or a folder holding the project in
// one of the folders build replaces, such as -o .. for a project folder
// named project or slim.
func checkOutput(project, out string) error {
	abs, err := filepath.Abs(project)
	if err != nil {
		return err
	}
	real := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	abs, outReal := real(abs), real(out)
	within := func(p, dir string) bool {
		rel, err := filepath.Rel(dir, p)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	if abs == outReal || abs == out {
		return fmt.Errorf("-o %s is the project folder: build replaces folders in its output folder (%s), so pass another, such as %s",
			out, strings.Join(outputFolders, ", "), filepath.Join(out, "gdslim-web"))
	}
	for _, d := range outputFolders {
		for _, o := range []string{out, outReal} {
			if within(abs, filepath.Join(o, d)) {
				return fmt.Errorf("-o %s holds the project in %s, which build replaces: pass another output folder", out, filepath.Join(out, d))
			}
		}
	}
	return nil
}

// templates builds the profile's template and the baseline, or takes them
// from the cache; with -from-cache, only takes them, and writes a
// template.Request in out for those the cache lacks.
func (b builder) templates(ctx context.Context, logs string, profile []byte, preset template.Preset, variant template.Variant, godotVersion, emscripten, out string) (tmpl, base template.Result, err error) {
	_, _ = fmt.Fprintf(b.stderr, "Template: Godot %s, Emscripten %s, preset %s, %s...\n", godotVersion, emscripten, preset.Name, variant)
	if b.identity != nil {
		req := template.Request{Godot: godotVersion, Preset: preset.Name, Variant: variant}
		if tmpl, err = template.Lookup(b.cache, *b.identity, profile, preset, variant); errors.Is(err, fs.ErrNotExist) {
			req.Profile, req.Missing = string(profile), append(req.Missing, "template")
		} else if err != nil {
			return tmpl, base, err
		} else {
			b.templateDone("Template", tmpl)
		}
		if base, err = template.Lookup(b.cache, *b.identity, nil, preset, variant); errors.Is(err, fs.ErrNotExist) {
			req.Missing = append(req.Missing, "baseline")
		} else if err != nil {
			return tmpl, base, fmt.Errorf("baseline template: %w", err)
		} else {
			b.templateDone("Baseline", base)
		}
		if len(req.Missing) > 0 {
			if err := writeJSON(filepath.Join(out, template.RequestName), req); err != nil {
				return tmpl, base, err
			}
			_, _ = fmt.Fprintf(b.stderr, "Template: the cache has no %s; asked for in %s\n", strings.Join(req.Missing, " or "), filepath.Join(out, template.RequestName))
			return tmpl, base, errNeedTemplates
		}
		return tmpl, base, nil
	}
	sconsLog, err := os.Create(filepath.Join(logs, "scons.log"))
	if err != nil {
		return tmpl, base, err
	}
	defer func() { _ = sconsLog.Close() }()
	b.tc.Log = sconsLog
	if tmpl, err = template.Build(ctx, b.tc, b.cache, profile, preset, variant); err != nil {
		return tmpl, base, fmt.Errorf("%w (see %s)", err, sconsLog.Name())
	}
	b.templateDone("Template", tmpl)
	_, _ = fmt.Fprintln(b.stderr, "Baseline: the same toolchain and flags, no profile...")
	if base, err = template.BuildBaseline(ctx, b.tc, b.cache, preset, variant); err != nil {
		return tmpl, base, fmt.Errorf("baseline template: %w (see %s)", err, sconsLog.Name())
	}
	b.templateDone("Baseline", base)
	return tmpl, base, nil
}

// checkOfficialName refuses an -official-template named as one of Godot's
// other Web templates, such as web_nothreads_release.zip for a threaded
// build: its variant would not match the baseline's and the slim one's. A
// file named otherwise is taken as given.
func checkOfficialName(path string, v template.Variant) error {
	name := filepath.Base(path)
	if name == v.TemplateName() {
		return nil
	}
	for _, other := range []template.Variant{{}, {Threads: true}, {Debug: true}, {Threads: true, Debug: true}} {
		if name == other.TemplateName() {
			return fmt.Errorf("-official-template %s is the %s template, but this build is %s: pass %s", path, other, v, v.TemplateName())
		}
	}
	if strings.HasPrefix(name, "web_dlink_") {
		return fmt.Errorf("-official-template %s is a GDExtension (dlink) template, which gdslim does not build: pass %s", path, v.TemplateName())
	}
	return nil
}

// templateDone says where a template came from.
func (b builder) templateDone(what string, r template.Result) {
	if r.Cached {
		_, _ = fmt.Fprintf(b.stderr, "%s: from the cache, %s\n", what, r.Template)
	} else {
		_, _ = fmt.Fprintf(b.stderr, "%s: built in %.0f s, %s\n", what, r.Seconds, r.Template)
	}
}

// profileFile and analysisFile are where gdslim build writes the profile
// and the analysis when it analyzes the project itself.
const (
	profileFile  = "gdslim.gdbuild"
	analysisFile = "analyze.json"
)

// analyze analyzes the imported copy work, as gdslim analyze does once it
// has imported its own copy, and writes the profile and the report to out.
func (b builder) analyze(work, version string, preset export.WebPreset, excluded analyze.Excludes, out string) ([]byte, error) {
	notImported, err := analyze.StaleImports(os.DirFS(work), version, excluded)
	if err != nil {
		return nil, err
	}
	if len(notImported) > 0 {
		_, _ = fmt.Fprintf(b.stderr, "Note: after the import, %s still not imported (%s); classes named only in their imported files are not read\n",
			plural(len(notImported), "file is"), describeUnimported(notImported))
	}
	report, profile, err := profileProject(work, version, preset, excluded, b.analyzeOpts, notImported)
	if err != nil {
		return nil, err
	}
	if err := writeAnalysis(&report, profile, filepath.Join(out, profileFile), b.stderr); err != nil {
		return nil, err
	}
	return profile, writeJSON(filepath.Join(out, analysisFile), report)
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
