package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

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

// projectPreset returns the project's Web export preset named name, or the
// one its developer exports with if name is empty, or the stock preset if
// the project has none or name is "none".
func projectPreset(dir, name string) (export.WebPreset, error) {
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
