package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/export"
	"github.com/kevintcoughlin/gdslim/internal/template"
)

const buildUsage = `usage: gdslim build [flags] <project>

Builds a custom Web export template from the project's build profile (see
gdslim analyze), or takes it from the cache, then exports the project twice
with the headless editor: with the official template and every file
(official/), and with the custom template and the export filter (slim/).
Writes build.json in the output folder and prints it; run gdslim verify on
that folder next.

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
	Platform      string          `json:"platform"`
	Preset        string          `json:"preset"`
	Godot         string          `json:"godot"`
	Emscripten    string          `json:"emscripten"`
	Profile       string          `json:"profile"`
	ExcludeFilter string          `json:"exclude_filter"`
	Template      template.Result `json:"template"`
	Official      exportReport    `json:"official"`
	Slim          exportReport    `json:"slim"`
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
	profile := flags.String("profile", "gdslim.gdbuild", "the build profile gdslim analyze wrote")
	exclude := flags.String("exclude-filter", "", "files the slim export leaves out, as the editor's export filter:\ncomma-separated globs such as 'tests/*, addons/gut/*'")
	out := flags.String("o", "gdslim-web", "the output folder")
	godot := flags.String("godot", envOr("GODOT", "godot"), "the Godot editor (env GODOT)")
	official := flags.String("official-template", "", "the official web_nothreads_release.zip\n(default: the one installed for the editor's version)")
	tc := template.Toolchain{}
	flags.StringVar(&tc.GodotSrc, "godot-src", os.Getenv("GODOT_SRC"), "the Godot source tree at the editor's version (env GODOT_SRC)")
	flags.StringVar(&tc.Emsdk, "emsdk", os.Getenv("EMSDK"), "the emsdk folder; empty if emcc is on PATH (env EMSDK)")
	flags.StringVar(&tc.SCons, "scons", envOr("SCONS", "scons"), "the scons command (env SCONS)")
	flags.IntVar(&tc.Jobs, "j", 0, "compile jobs at once (default: one per CPU)")
	cache := flags.String("cache", envOr("GDSLIM_CACHE", defaultCache()), "where templates are kept (env GDSLIM_CACHE)")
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
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	ctx, stop := interruptible(ctx)
	defer stop()
	tc.Progress = stderr
	b := builder{tc: tc, godot: *godot, cache: *cache, official: *official, stderr: stderr}
	report, err := b.run(ctx, flags.Arg(0), *profile, preset, *exclude, *out)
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
	stderr   io.Writer
}

func (b builder) run(ctx context.Context, project, profilePath string, preset template.Preset, exclude, out string) (buildReport, error) {
	if _, err := os.Stat(filepath.Join(project, "project.godot")); err != nil {
		return buildReport{}, fmt.Errorf("%s: no project.godot, so not a Godot project", project)
	}
	profile, err := os.ReadFile(profilePath)
	if err != nil {
		return buildReport{}, fmt.Errorf("%v: write a build profile with gdslim analyze first, or pass -profile", err)
	}
	if out, err = filepath.Abs(out); err != nil {
		return buildReport{}, err
	}
	logs := filepath.Join(out, "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		return buildReport{}, err
	}
	// A report left from an earlier build must not outlive this one: if
	// this build fails, gdslim verify would judge the earlier one.
	for _, f := range []string{buildFile, verifyFile} {
		if err := os.Remove(filepath.Join(out, f)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return buildReport{}, err
		}
	}

	// Check every tool before the long compile.
	godotVersion, emscripten, err := b.tc.Versions(ctx)
	if err != nil {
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
	official := b.official
	if official == "" {
		if official, err = export.OfficialTemplate(godotVersion, template.TemplateName); err != nil {
			return buildReport{}, err
		}
	} else if _, err := os.Stat(official); err != nil {
		return buildReport{}, fmt.Errorf("-official-template: %w", err)
	}

	sconsLog, err := os.Create(filepath.Join(logs, "scons.log"))
	if err != nil {
		return buildReport{}, err
	}
	defer func() { _ = sconsLog.Close() }()
	b.tc.Log = sconsLog
	_, _ = fmt.Fprintf(b.stderr, "Template: Godot %s, Emscripten %s, preset %s...\n", godotVersion, emscripten, preset.Name)
	tmpl, err := template.Build(ctx, b.tc, b.cache, profile, preset)
	if err != nil {
		return buildReport{}, fmt.Errorf("%w (see %s)", err, sconsLog.Name())
	}
	if tmpl.Cached {
		_, _ = fmt.Fprintf(b.stderr, "Template: from the cache, %s\n", tmpl.Template)
	} else {
		_, _ = fmt.Fprintf(b.stderr, "Template: built in %.0f s, %s\n", tmpl.Seconds, tmpl.Template)
	}

	// Export a copy, so the project's own presets and files stay untouched.
	work := filepath.Join(out, "project")
	for _, d := range []string{work, filepath.Join(out, "official"), filepath.Join(out, "slim")} {
		if err := os.RemoveAll(d); err != nil {
			return buildReport{}, err
		}
	}
	// Not the output folder itself, when it is inside the project.
	if err := export.CopyProject(project, work, out); err != nil {
		return buildReport{}, fmt.Errorf("copying the project: %w", err)
	}
	presets := filepath.Join(work, "export_presets.cfg")
	cfg, err := os.ReadFile(presets)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return buildReport{}, err
	}
	const officialName, slimName = "gdslim official", "gdslim slim"
	cfg = export.AddPresets(cfg,
		export.Preset{Name: officialName, Template: official},
		export.Preset{Name: slimName, ExcludeFilter: exclude, Template: tmpl.Template})
	if err := os.WriteFile(presets, cfg, 0o644); err != nil {
		return buildReport{}, err
	}
	_, _ = fmt.Fprintln(b.stderr, "Export: importing...")
	if err := editor.Import(ctx, work); err != nil {
		return buildReport{}, err
	}
	brotli, _ := exec.LookPath("brotli")
	report := buildReport{
		Platform: "web", Preset: preset.Name, Godot: godotVersion, Emscripten: emscripten,
		Profile: profilePath, ExcludeFilter: exclude, Template: tmpl,
	}
	for _, e := range []struct {
		preset   string
		template string
		into     *exportReport
	}{{officialName, official, &report.Official}, {slimName, tmpl.Template, &report.Slim}} {
		dir := filepath.Join(out, strings.TrimPrefix(e.preset, "gdslim "))
		_, _ = fmt.Fprintf(b.stderr, "Export: %s...\n", dir)
		if err := editor.Export(ctx, work, e.preset, dir); err != nil {
			return buildReport{}, fmt.Errorf("%w (see %s)", err, editorLog.Name())
		}
		sizes, err := export.Measure(ctx, dir, brotli, b.cache)
		if err != nil {
			return buildReport{}, err
		}
		*e.into = exportReport{Dir: dir, Template: e.template, Sizes: sizes}
	}
	if err := writeJSON(filepath.Join(out, buildFile), report); err != nil {
		return buildReport{}, err
	}
	o, s := report.Official.Sizes.Total, report.Slim.Sizes.Total
	_, _ = fmt.Fprintf(b.stderr, "Official %s, slim %s (%s); wrote %s\n",
		mb(o), mb(s), saved(o, s), filepath.Join(out, buildFile))
	return report, nil
}

func mb(f export.File) string {
	s := fmt.Sprintf("%.2f MB raw, %.2f MB gzip", float64(f.Raw)/1e6, float64(f.Gzip)/1e6)
	if f.Brotli > 0 {
		s += fmt.Sprintf(", %.2f MB brotli", float64(f.Brotli)/1e6)
	}
	return s
}

func saved(o, s export.File) string {
	before, after, how := o.Gzip, s.Gzip, "gzip"
	if o.Brotli > 0 && s.Brotli > 0 {
		before, after, how = o.Brotli, s.Brotli, "brotli"
	}
	if before == 0 {
		return "nothing to compare"
	}
	return fmt.Sprintf("%.0f %% smaller with %s", 100*(1-float64(after)/float64(before)), how)
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
