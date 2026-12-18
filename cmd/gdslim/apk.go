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

// apkName is the file each Android export writes in its folder.
const apkName = "game.apk"

// androidReport is what build.json adds for an Android build.
type androidReport struct {
	ABI string `json:"abi"`
	// Gradle is true when the preset exports with the Gradle build
	// template: gdslim's engines then go into the template's release AAR.
	// Otherwise they go into a copy of the official APK template.
	Gradle bool `json:"gradle"`
	// Package is the application id of the three APKs.
	Package string `json:"package"`
	// The engine library and the other native libraries of each APK.
	Official export.APK `json:"official"`
	Baseline export.APK `json:"baseline"`
	Slim     export.APK `json:"slim"`
}

var applicationID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)

// androidFlagError says which flag an Android build cannot take, or "".
func androidFlagError(debug bool, fromCache, pkg string) string {
	switch {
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

// exportAndroid exports the imported copy work three times as an APK, with
// the official engine, the baseline and the slim one, and completes the
// report.
//
// Without Gradle, each export's custom template is the official APK
// template with the engine library replaced (export.AndroidTemplate). With
// Gradle, the editor ignores custom templates and builds the copy's
// android/build project, so gdslim installs the official build template
// there itself and replaces the engine library in its release AAR before
// the baseline and the slim export.
func (b builder) exportAndroid(ctx context.Context, editor export.Editor, editorLog, work, out, official, godotVersion string, preset export.WebPreset, report buildReport) (buildReport, error) {
	abi := report.Variant.Arch
	gradle := preset.Gradle()
	set := export.AndroidOptions(abi, b.androidPackage)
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
	android := &androidReport{ABI: abi, Gradle: gradle, Package: pkg}
	report.Android = android

	type one struct {
		name, engine, exclude string
		into                  *exportReport
		apk                   *export.APK
	}
	exports := []one{
		{"official", "", report.ExportPreset.ExcludeFilter, &report.Official, &android.Official},
		{"baseline", report.BaselineTemplate.Template, report.ExportPreset.ExcludeFilter, &report.Baseline, &android.Baseline},
		{"slim", report.Template.Template, report.ExcludeFilter, &report.Slim, &android.Slim},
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
			if e.engine != "" {
				templates[e.name] = e.engine
			}
		case e.engine == "":
			tmpl = official
			templates[e.name] = official
		default:
			tmpl = filepath.Join(out, androidTemplates, e.name, "android_release.apk")
			if err := os.MkdirAll(filepath.Dir(tmpl), 0o755); err != nil {
				return buildReport{}, err
			}
			if err := export.AndroidTemplate(official, e.engine, abi, template.AndroidEngine, tmpl); err != nil {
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
		if gradle && e.engine != "" {
			if err := export.SetGradleEngine(filepath.Join(work, "android", "build"), e.engine, abi, template.AndroidEngine); err != nil {
				return buildReport{}, err
			}
		}
		apk := filepath.Join(dir, apkName)
		if err := editor.ExportFile(ctx, work, "gdslim "+e.name, apk); err != nil {
			return buildReport{}, fmt.Errorf("%w (see %s; a signed release export needs GODOT_ANDROID_KEYSTORE_RELEASE_PATH, _USER and _PASSWORD, "+
				"and the editor's Android SDK and Java SDK settings)", err, editorLog)
		}
		// The signature file apksigner may write beside the APK is not
		// part of what ships.
		if err := os.Remove(apk + ".idsig"); err != nil && !errors.Is(err, os.ErrNotExist) {
			return buildReport{}, err
		}
		sizes, err := export.Measure(ctx, dir, brotli, b.cache)
		if err != nil {
			return buildReport{}, err
		}
		*e.into = exportReport{Dir: dir, Template: templates[e.name], Sizes: sizes}
		if *e.apk, err = export.InspectAPK(ctx, apk, abi, template.AndroidEngine, brotli, b.cache); err != nil {
			return buildReport{}, err
		}
	}
	if err := checkAndroidExports(*android, report.BaselineTemplate, report.Template); err != nil {
		return buildReport{}, err
	}
	report.Sizes = compareAPKSizes(report.Official.Sizes, report.Baseline.Sizes, report.Slim.Sizes, android.Baseline.Engine, android.Slim.Engine)
	if err := writeJSON(filepath.Join(out, buildFile), report); err != nil {
		return buildReport{}, err
	}
	for line := range strings.Lines(report.Sizes.Summary()) {
		_, _ = fmt.Fprint(b.stderr, line)
	}
	_, _ = fmt.Fprintf(b.stderr, "Wrote %s\n", filepath.Join(out, buildFile))
	return report, nil
}

// checkAndroidExports refuses exports that are not what the report would
// say they are: an APK that lacks a native library the official one has
// (the editor leaves out a GDExtension library it cannot find without
// failing), or, without Gradle, an engine that is not the one built. A
// Gradle export strips the engine again, so there only the size is
// compared: within one percent of the one built.
func checkAndroidExports(a androidReport, baseline, slim template.Result) error {
	for _, e := range []struct {
		name string
		apk  export.APK
		tmpl template.Result
	}{{"baseline", a.Baseline, baseline}, {"slim", a.Slim, slim}} {
		if !slices.Equal(e.apk.Libraries, a.Official.Libraries) {
			return fmt.Errorf("the %s APK's native libraries are %v, but the official APK's are %v", e.name, e.apk.Libraries, a.Official.Libraries)
		}
		fi, err := os.Stat(e.tmpl.Template)
		if err != nil {
			return err
		}
		if a.Gradle {
			if d := e.apk.EngineSize - fi.Size(); d > fi.Size()/100 || -d > fi.Size()/100 {
				return fmt.Errorf("the %s APK's engine is %d bytes, but the one built is %d: the Gradle export did not take it", e.name, e.apk.EngineSize, fi.Size())
			}
		} else if e.apk.EngineSHA256 != e.tmpl.SHA256 {
			return fmt.Errorf("the %s APK's engine (SHA-256 %s) is not the one built (%s)", e.name, e.apk.EngineSHA256, e.tmpl.SHA256)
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
