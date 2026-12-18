package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/kevintcoughlin/gdslim/internal/export"
	"github.com/kevintcoughlin/gdslim/internal/template"
)

// androidTemplates is the folder of gdslim build's output that holds the
// APK templates it makes for an export without Gradle.
const androidTemplates = "templates"

// apkName and aabName are the file each Android export writes in its
// folder: an APK, or an Android App Bundle.
const (
	apkName = "game.apk"
	aabName = "game.aab"
)

// androidFileName is the file an Android export of a format writes.
func androidFileName(format string) string {
	if format == export.FormatAAB {
		return aabName
	}
	return apkName
}

// abiEngines are the engines gdslim built for one ABI.
type abiEngines struct {
	ABI      string
	Template template.Result
	Baseline template.Result
}

// androidReport is what build.json adds for an Android build.
type androidReport struct {
	// ABI is the first of ABIs, the one the report's variant, template
	// and baseline_template are of, and Official, Baseline and Slim below.
	ABI string `json:"abi"`
	// ABIs are all the ABIs exported, arm64-v8a first.
	ABIs []string `json:"abis"`
	// Format is what was exported: "apk", or "aab" for an Android App
	// Bundle, which a store repackages for each device: its size is not
	// what a phone downloads.
	Format string `json:"format"`
	// File is the name of each export's file in its folder.
	File string `json:"file"`
	// Gradle is true when the preset exports with the Gradle build
	// template: gdslim's engines then go into the template's release AAR.
	// Otherwise they go into a copy of the official APK template.
	Gradle bool `json:"gradle"`
	// Package is the application id of the three exports.
	Package string `json:"package"`
	// The engine library and the other native libraries of ABI in each
	// export.
	Official export.APK `json:"official"`
	Baseline export.APK `json:"baseline"`
	Slim     export.APK `json:"slim"`
	// Others are the same for each further ABI, with the engines built
	// for it.
	Others []abiReport `json:"others,omitempty"`
}

// abiReport is one further ABI of an Android build: its engines, and its
// libraries in each export.
type abiReport struct {
	ABI              string          `json:"abi"`
	Template         template.Result `json:"template"`
	BaselineTemplate template.Result `json:"baseline_template"`
	Official         export.APK      `json:"official"`
	Baseline         export.APK      `json:"baseline"`
	Slim             export.APK      `json:"slim"`
}

// androidFormat returns the format an Android export is in: flag
// (-android-format), else the preset's. An AAB needs a Gradle preset, as
// in the editor.
func androidFormat(flag string, p export.WebPreset) (string, error) {
	format := flag
	if format == "" {
		var err error
		if format, err = p.AndroidFormat(); err != nil {
			return "", err
		}
	}
	if format == export.FormatAAB && !p.Gradle() {
		return "", errors.New("an Android App Bundle needs a preset that exports with Gradle (gradle_build/use_gradle_build), as in the editor: " +
			"turn it on in the preset, or pass -android-format apk")
	}
	return format, nil
}

var applicationID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)

// androidFlagError says which flag an Android build cannot take, or "".
func androidFlagError(debug bool, fromCache, pkg, format string) string {
	switch {
	case format != "" && format != export.FormatAPK && format != export.FormatAAB:
		return fmt.Sprintf("-android-format %q: want apk or aab", format)
	case debug:
		return "-debug: gdslim builds the Android release engine only so far"
	case fromCache != "":
		return "-from-cache is for Web builds (gdslim serve's jobs)"
	case pkg != "" && !applicationID.MatchString(pkg):
		return fmt.Sprintf("-android-package %q: want an application id, such as com.example.game.gdslim", pkg)
	}
	return ""
}

// androidOfficial returns the official template an Android build starts
// from: the Gradle build template (android_source.zip) for a Gradle
// preset, else the prebuilt APK template (android_release.apk). given is
// -official-template: the file, or a folder of Godot's export templates.
func androidOfficial(given, version string, gradle bool) (string, error) {
	name := "android_release.apk"
	if gradle {
		name = "android_source.zip"
	}
	if given == "" {
		return export.OfficialTemplate(version, name)
	}
	fi, err := os.Stat(given)
	if err != nil {
		return "", fmt.Errorf("-official-template: %w", err)
	}
	if fi.IsDir() {
		p := filepath.Join(given, name)
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("-official-template %s: no %s, the official Android template this preset exports with", given, name)
		}
		return p, nil
	}
	if filepath.Ext(given) != filepath.Ext(name) {
		return "", fmt.Errorf("-official-template %s: this preset exports with %s; pass that file, or the folder of Godot's export templates", given, name)
	}
	return given, nil
}

// exportAndroid exports the imported copy work three times, as an APK or
// an AAB (format), with the official engine, the baseline and the slim one
// of each ABI (engines, the report's own ABI first), and completes the
// report.
//
// Without Gradle, each export's custom template is the official APK
// template with the engine libraries replaced (export.AndroidTemplate).
// With Gradle, the editor ignores custom templates and builds the copy's
// android/build project, so gdslim installs the official build template
// there itself and replaces the engine libraries in its release AAR before
// the baseline and the slim export.
func (b builder) exportAndroid(ctx context.Context, editor export.Editor, editorLog, work, out, official, godotVersion, format string, engines []abiEngines, preset export.WebPreset, report buildReport) (buildReport, error) {
	var abis []string
	for _, e := range engines {
		abis = append(abis, e.ABI)
	}
	gradle := preset.Gradle()
	set := export.AndroidOptions(abis, format, b.androidPackage)
	if gradle {
		// The build template gdslim installs, in the folder it installs it in.
		set["gradle_build/android_source_template"] = `""`
		set["gradle_build/gradle_build_directory"] = `""`
		_, _ = fmt.Fprintf(b.stderr, "Export: installing the Gradle build template %s in the copy...\n", official)
		if err := export.InstallGradleTemplate(official, work, godotVersion); err != nil {
			return buildReport{}, err
		}
	}
	pkg := b.androidPackage
	if pkg == "" {
		pkg = preset.Option("package/unique_name")
	}
	fileName := androidFileName(format)
	android := &androidReport{ABI: abis[0], ABIs: abis, Format: format, File: fileName, Gradle: gradle, Package: pkg}
	for _, e := range engines[1:] {
		android.Others = append(android.Others, abiReport{ABI: e.ABI, Template: e.Template, BaselineTemplate: e.Baseline})
	}
	report.Android = android

	// The engine of each ABI for an export; nil for the official one.
	baselines, slims := map[string]string{}, map[string]string{}
	for _, e := range engines {
		baselines[e.ABI], slims[e.ABI] = e.Baseline.Template, e.Template.Template
	}
	type one struct {
		name    string
		engines map[string]string
		exclude string
		into    *exportReport
		apk     func(a *abiReport) *export.APK
		first   *export.APK
	}
	exports := []one{
		{"official", nil, report.ExportPreset.ExcludeFilter, &report.Official, func(a *abiReport) *export.APK { return &a.Official }, &android.Official},
		{"baseline", baselines, report.ExportPreset.ExcludeFilter, &report.Baseline, func(a *abiReport) *export.APK { return &a.Baseline }, &android.Baseline},
		{"slim", slims, report.ExcludeFilter, &report.Slim, func(a *abiReport) *export.APK { return &a.Slim }, &android.Slim},
	}
	presets := filepath.Join(work, "export_presets.cfg")
	cfg, err := os.ReadFile(presets)
	if err != nil {
		return buildReport{}, err
	}
	templates := map[string]string{}
	var add []export.Preset
	for _, e := range exports {
		tmpl := ""
		switch {
		case gradle:
			templates[e.name] = official
			if e.engines != nil {
				templates[e.name] = e.engines[abis[0]]
			}
		case e.engines == nil:
			tmpl = official
			templates[e.name] = official
		default:
			tmpl = filepath.Join(out, androidTemplates, e.name, "android_release.apk")
			if err := os.MkdirAll(filepath.Dir(tmpl), 0o755); err != nil {
				return buildReport{}, err
			}
			if err := export.AndroidTemplate(official, e.engines, template.AndroidEngine, tmpl); err != nil {
				return buildReport{}, fmt.Errorf("making the %s APK template from %s: %w", e.name, official, err)
			}
			templates[e.name] = tmpl
		}
		add = append(add, export.Preset{Name: "gdslim " + e.name, Base: preset, Platform: export.AndroidPlatform,
			ExcludeFilter: e.exclude, Template: tmpl, Set: set})
	}
	if err := os.WriteFile(presets, export.AddPresets(cfg, add...), 0o644); err != nil {
		return buildReport{}, err
	}
	brotli, _ := exec.LookPath("brotli")
	for _, e := range exports {
		dir := filepath.Join(out, e.name)
		_, _ = fmt.Fprintf(b.stderr, "Export: %s...\n", dir)
		if gradle && e.engines != nil {
			if err := export.SetGradleEngine(filepath.Join(work, "android", "build"), e.engines, template.AndroidEngine); err != nil {
				return buildReport{}, err
			}
		}
		file := filepath.Join(dir, fileName)
		if err := editor.ExportFile(ctx, work, "gdslim "+e.name, file); err != nil {
			return buildReport{}, fmt.Errorf("%w (see %s; a signed release export needs GODOT_ANDROID_KEYSTORE_RELEASE_PATH, _USER and _PASSWORD, "+
				"and the editor's Android SDK and Java SDK settings)", err, editorLog)
		}
		// The signature file apksigner may write beside the APK is not
		// part of what ships.
		if err := os.Remove(file + ".idsig"); err != nil && !errors.Is(err, os.ErrNotExist) {
			return buildReport{}, err
		}
		sizes, err := export.Measure(ctx, dir, brotli, b.cache)
		if err != nil {
			return buildReport{}, err
		}
		*e.into = exportReport{Dir: dir, Template: templates[e.name], Sizes: sizes}
		if *e.first, err = export.InspectAPK(ctx, file, format, abis[0], template.AndroidEngine, brotli, b.cache); err != nil {
			return buildReport{}, err
		}
		for i := range android.Others {
			o := &android.Others[i]
			if *e.apk(o), err = export.InspectAPK(ctx, file, format, o.ABI, template.AndroidEngine, brotli, b.cache); err != nil {
				return buildReport{}, err
			}
		}
	}
	if err := checkAndroidExports(*android, report.BaselineTemplate, report.Template); err != nil {
		return buildReport{}, err
	}
	baselineEngine, slimEngine := android.Baseline.Engine, android.Slim.Engine
	for _, o := range android.Others {
		baselineEngine, slimEngine = addFile(baselineEngine, o.Baseline.Engine), addFile(slimEngine, o.Slim.Engine)
	}
	report.Sizes = compareAPKSizes(report.Official.Sizes, report.Baseline.Sizes, report.Slim.Sizes, baselineEngine, slimEngine)
	if err := writeJSON(filepath.Join(out, buildFile), report); err != nil {
		return buildReport{}, err
	}
	for line := range strings.Lines(report.Sizes.Summary()) {
		_, _ = fmt.Fprint(b.stderr, line)
	}
	if format == export.FormatAAB {
		_, _ = fmt.Fprintln(b.stderr, "Note: these are the sizes of the Android App Bundles, which a store repackages for each device; a phone downloads less")
	}
	_, _ = fmt.Fprintf(b.stderr, "Wrote %s\n", filepath.Join(out, buildFile))
	return report, nil
}

// addFile adds b's sizes to a's: the engine libraries of two ABIs in one
// export.
func addFile(a, b export.File) export.File {
	a.Raw, a.Gzip, a.Brotli = a.Raw+b.Raw, a.Gzip+b.Gzip, a.Brotli+b.Brotli
	return a
}

// checkAndroidExports refuses exports that are not what the report would
// say they are, for each ABI: an export that lacks a native library the
// official one has (the editor leaves out a GDExtension library it cannot
// find without failing), or, without Gradle, an engine that is not the one
// built. A Gradle export strips the engine again, so there only the size
// is compared: within one percent of the one built.
func checkAndroidExports(a androidReport, baseline, slim template.Result) error {
	type abi struct {
		name                     string
		official, baseline, slim export.APK
		baselineBuilt, slimBuilt template.Result
	}
	all := []abi{{a.ABI, a.Official, a.Baseline, a.Slim, baseline, slim}}
	for _, o := range a.Others {
		all = append(all, abi{o.ABI, o.Official, o.Baseline, o.Slim, o.BaselineTemplate, o.Template})
	}
	what := strings.ToUpper(a.Format)
	if what == "" {
		what = "APK"
	}
	for _, x := range all {
		for _, e := range []struct {
			name string
			apk  export.APK
			tmpl template.Result
		}{{"baseline", x.baseline, x.baselineBuilt}, {"slim", x.slim, x.slimBuilt}} {
			of := ""
			if len(all) > 1 {
				of = " for " + x.name
			}
			if !slices.Equal(e.apk.Libraries, x.official.Libraries) {
				return fmt.Errorf("the %s %s's native libraries%s are %v, but the official %s's are %v", e.name, what, of, e.apk.Libraries, what, x.official.Libraries)
			}
			fi, err := os.Stat(e.tmpl.Template)
			if err != nil {
				return err
			}
			if a.Gradle {
				if d := e.apk.EngineSize - fi.Size(); d > fi.Size()/100 || -d > fi.Size()/100 {
					return fmt.Errorf("the %s %s's engine%s is %d bytes, but the one built is %d: the Gradle export did not take it", e.name, what, of, e.apk.EngineSize, fi.Size())
				}
			} else if e.apk.EngineSHA256 != e.tmpl.SHA256 {
				return fmt.Errorf("the %s %s's engine%s (SHA-256 %s) is not the one built (%s)", e.name, what, of, e.apk.EngineSHA256, e.tmpl.SHA256)
			}
		}
	}
	return nil
}

// compareAPKSizes compares the official, baseline and slim APKs. An APK is
// one file, so what the profile saves is read from the engine library's
// entry in the baseline and the slim APK (its bytes in the APK; for gzip
// and brotli, the library compressed on its own), and Excludes is the rest
// of the difference: the project's files that -exclude leaves out, and
// what little the APK's own compression of everything else differs by.
func compareAPKSizes(official, baseline, slim export.Sizes, baselineEngine, slimEngine export.File) sizeReport {
	o, _ := split(official)
	b, _ := split(baseline)
	s, _ := split(slim)
	z := func(f export.File) size { return size{Raw: f.Raw, Gzip: f.Gzip, Brotli: f.Brotli} }
	profile := z(baselineEngine).minus(z(slimEngine))
	r := sizeReport{Compressed: "brotli", Official: o, Baseline: b, Slim: s,
		Saved:     o.minus(s),
		Toolchain: o.minus(b),
		Profile:   profile,
		Excludes:  b.minus(s).minus(profile),
	}
	if o.Brotli == 0 || b.Brotli == 0 || s.Brotli == 0 {
		r.Compressed = "gzip"
	}
	return r
}
