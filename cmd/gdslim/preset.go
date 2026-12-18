package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
	"github.com/kevintcoughlin/gdslim/internal/export"
)

// excludeUsage documents -exclude, which analyze and build share.
const excludeUsage = "files the export leaves out, in the editor's export filter syntax (repeatable):\n" +
	"comma-separated globs over the path from the project root, where * matches\n" +
	"any text, slashes included, and ? one character, ignoring case, such as\n" +
	"'tests/*, addons/gut/*, *.md'. Added to the project's Web export preset's\n" +
	"own exclude filter"

// exportPresetUsage documents -export-preset, which analyze and build share.
const exportPresetUsage = "the project's Web export preset to export with and take the exclude filter of\n" +
	"(default: the one the editor runs, or the first); none: gdslim's stock\n" +
	"preset, with every file"

// noPreset is the -export-preset value that asks for the stock preset.
const noPreset = "none"

// The platforms -platform takes.
const (
	platformWeb     = "web"
	platformAndroid = "android"
)

// platformUsage documents -platform, which analyze and build share.
const platformUsage = "the platform to export for: web or android"

// platformPreset returns the project's export preset for the platform
// named name, or the one its developer exports with if name is empty. For
// Web, a project without one, or the name "none", gets the stock preset.
// Android has no stock preset: an export needs the project's own
// application id.
func platformPreset(dir, name, platform string) (export.WebPreset, error) {
	if platform == platformAndroid {
		if name == noPreset {
			return export.WebPreset{}, errors.New("-export-preset none: gdslim has no stock Android preset; " + export.ErrNoAndroidPreset.Error())
		}
		cfg, err := os.ReadFile(filepath.Join(dir, "export_presets.cfg"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return export.WebPreset{}, err
		}
		p, ok, err := export.ProjectPreset(cfg, export.AndroidPlatform, name)
		if err != nil {
			return export.WebPreset{}, err
		}
		if !ok {
			return export.WebPreset{}, export.ErrNoAndroidPreset
		}
		return p, nil
	}
	if name == noPreset {
		return export.StockWebPreset(), nil
	}
	cfg, err := os.ReadFile(filepath.Join(dir, "export_presets.cfg"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return export.WebPreset{}, err
	}
	p, ok, err := export.ProjectWebPreset(cfg, name)
	if err != nil {
		return export.WebPreset{}, err
	}
	if !ok {
		return export.StockWebPreset(), nil
	}
	return p, nil
}

// exportExcludes are the files an export with the preset leaves out: the
// preset's own exclude filter and extra (-exclude), each pattern once.
func exportExcludes(p export.WebPreset, extra analyze.Excludes) analyze.Excludes {
	out := analyze.SplitFilter(p.Setting("exclude_filter"))
	for _, e := range extra {
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out
}

// analysisTarget says which native libraries the analysis reads for a
// platform and preset: for Android, the GDExtension libraries a release
// arm64 export with the preset's custom features loads; for Web, none.
func analysisTarget(platform string, p export.WebPreset) analyze.Target {
	if platform != platformAndroid {
		return analyze.Target{}
	}
	var custom []string
	for _, f := range strings.Split(p.Setting("custom_features"), ",") {
		if f = strings.TrimSpace(f); f != "" {
			custom = append(custom, f)
		}
	}
	return analyze.Target{Features: analyze.AndroidFeatures(custom...)}
}
