package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/template"
)

const templateUsage = `usage: gdslim template [flags]

Builds the Web export template for a build profile (-profile) and the
baseline (the same toolchain and flags, no profile), or takes them from the
cache, as gdslim build does, but without a project. Prints both as JSON.
Without -profile, only the baseline. With -platform android, they are the
Android release engine library (libgodot_android.so) of one ABI, arm64-v8a
unless -android-abi names another, built with the NDK the source tree
names, from -android-sdk.

gdslim serve runs it, outside a job's sandbox, when the job's build needs a
template the cache doesn't have: a sandboxed build only takes templates
from the cache (gdslim build -from-cache), so a job never writes to it.

With -identify, it builds nothing and prints only the toolchain's identity:
the Godot and Emscripten versions, and the rest of what keys the cache (the
source tree's commit and local changes, its custom.py, the environment
SCons and the compiler read). gdslim build -from-cache reads it.

Flags:
`

// templateReport is what gdslim template prints.
type templateReport struct {
	Toolchain template.Identity `json:"toolchain"`
	Template  *template.Result  `json:"template,omitempty"`
	Baseline  *template.Result  `json:"baseline,omitempty"`
}

func runTemplate(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("template", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprint(stderr, templateUsage)
		flags.PrintDefaults()
	}
	profile := flags.String("profile", "", "the build profile, as gdslim analyze or build wrote it\n(default: only the baseline)")
	presetName := flags.String("preset", "safe", "safe or smallest, as for gdslim build")
	threads := flags.Bool("threads", false, "build the threaded variant (threads=yes)")
	debug := flags.Bool("debug", false, "build the debug variant (target=template_debug)")
	identify := flags.Bool("identify", false, "print only the toolchain's identity, and build nothing")
	logPath := flags.String("log", "", "where the tools' output goes (default: standard error)")
	tc := template.Toolchain{}
	flags.StringVar(&tc.GodotSrc, "godot-src", os.Getenv("GODOT_SRC"), "the Godot source tree (env GODOT_SRC)")
	flags.StringVar(&tc.Emsdk, "emsdk", os.Getenv("EMSDK"), "the emsdk folder; empty if emcc is on PATH (env EMSDK)")
	flags.StringVar(&tc.AndroidSDK, "android-sdk", envOr("ANDROID_HOME", os.Getenv("ANDROID_SDK_ROOT")), "android: the Android SDK folder (env ANDROID_HOME)")
	platform := flags.String("platform", platformWeb, platformUsage+": for android, the release engine\nlibrary of -android-abi")
	abi := flags.String("android-abi", template.AndroidABI, "android: the ABI to build the engine for: "+strings.Join(template.AndroidABIs(), ", "))
	flags.StringVar(&tc.SCons, "scons", envOr("SCONS", "scons"), "the scons command (env SCONS)")
	flags.IntVar(&tc.Jobs, "j", 0, "compile jobs at once (default: one per CPU)")
	cache := flags.String("cache", envOr("GDSLIM_CACHE", defaultCache()), "where templates are kept (env GDSLIM_CACHE)")
	timeout := flags.Duration("timeout", time.Hour, "the longest the builds may take, waiting for another\nbuild in the same source tree included")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return 2
	}
	preset, ok := template.Presets[*presetName]
	if !ok {
		_, _ = fmt.Fprintf(stderr, "gdslim template: -preset %q: want one of %s\n", *presetName, strings.Join(template.PresetNames(), ", "))
		return 2
	}
	variant := template.Variant{Threads: *threads, Debug: *debug}
	switch *platform {
	case platformWeb:
	case platformAndroid:
		if *threads || *debug {
			_, _ = fmt.Fprintln(stderr, "gdslim template: -threads and -debug are Web variants: gdslim builds the Android release engine only so far")
			return 2
		}
		if template.AndroidArch(*abi) == "" {
			_, _ = fmt.Fprintf(stderr, "gdslim template: -android-abi %q: want one of %s\n", *abi, strings.Join(template.AndroidABIs(), ", "))
			return 2
		}
		tc.Platform, variant = template.Android, template.AndroidVariantFor(*abi)
	default:
		_, _ = fmt.Fprintf(stderr, "gdslim template: -platform %q: want web or android\n", *platform)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	ctx, stop := interruptible(ctx)
	defer stop()
	tc.Progress, tc.Log = stderr, stderr
	if *logPath != "" {
		f, err := os.Create(*logPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "gdslim template: %v\n", err)
			return 1
		}
		defer func() { _ = f.Close() }()
		tc.Log = f
	}
	report, err := buildTemplates(ctx, tc, *cache, *profile, preset, variant, *identify, stderr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim template: %v\n", err)
		return 1
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim template: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "%s\n", data)
	return 0
}

func buildTemplates(ctx context.Context, tc template.Toolchain, cache, profilePath string, preset template.Preset, v template.Variant, identify bool, stderr io.Writer) (templateReport, error) {
	var report templateReport
	var err error
	if report.Toolchain, err = tc.Identify(ctx); err != nil {
		return report, err
	}
	if identify {
		return report, nil
	}
	b := builder{stderr: stderr}
	if profilePath != "" {
		profile, err := os.ReadFile(profilePath)
		if err != nil {
			return report, err
		}
		compiler := "Emscripten " + report.Toolchain.Emscripten
		if v.IsAndroid() {
			compiler = "NDK " + report.Toolchain.NDK
		}
		_, _ = fmt.Fprintf(stderr, "Template: Godot %s, %s, preset %s, %s...\n", report.Toolchain.Godot, compiler, preset.Name, v)
		r, err := template.Build(ctx, tc, cache, profile, preset, v)
		if err != nil {
			return report, err
		}
		b.templateDone("Template", r)
		report.Template = &r
	}
	_, _ = fmt.Fprintln(stderr, "Baseline: the same toolchain and flags, no profile...")
	r, err := template.BuildBaseline(ctx, tc, cache, preset, v)
	if err != nil {
		return report, fmt.Errorf("baseline template: %w", err)
	}
	b.templateDone("Baseline", r)
	report.Baseline = &r
	return report, nil
}
