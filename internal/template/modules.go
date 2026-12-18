package template

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// enabledModulesHeader is the header SCons writes for a build, relative to
// the source tree: one MODULE_<NAME>_ENABLED define per module it builds.
const enabledModulesHeader = "modules/modules_enabled.gen.h"

var moduleEnabled = regexp.MustCompile(`(?m)^[ \t]*#define[ \t]+MODULE_([A-Z0-9_]+)_ENABLED\b`)

// EnabledModules reads the modules a build has from its
// modules_enabled.gen.h, by their folder names (lowercase), sorted.
func EnabledModules(header []byte) []string {
	var out []string
	for _, m := range moduleEnabled.FindAllSubmatch(header, -1) {
		if name := strings.ToLower(string(m[1])); !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// BuiltModules asks SCons which modules a preset's template of the variant
// builds, with no build profile: it has SCons write
// modules/modules_enabled.gen.h for those flags, which runs every module's
// can_build for the platform and the architecture, and compiles nothing.
// The next build in the tree writes the header again for its own flags.
func (t Toolchain) BuiltModules(ctx context.Context, p Preset, v Variant) ([]string, error) {
	if err := v.Check(); err != nil {
		return nil, err
	}
	if _, _, err := t.Versions(ctx); err != nil {
		return nil, err
	}
	unlock, err := lockTree(ctx, t.GodotSrc, t.progress(), "listing the modules of "+v.String())
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := waitForStraySCons(ctx, t.GodotSrc, t.progress()); err != nil {
		return nil, err
	}
	header := filepath.Join(t.GodotSrc, filepath.FromSlash(enabledModulesHeader))
	if err := os.Remove(header); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	cmd := t.command(ctx, t.scons(), append(Flags(p, v), enabledModulesHeader)...)
	cmd.Dir = t.GodotSrc
	cmd.Stdout, cmd.Stderr = t.Log, t.Log
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("scons %s failed in %s: %w", enabledModulesHeader, t.GodotSrc, err)
	}
	data, err := os.ReadFile(header)
	if err != nil {
		return nil, fmt.Errorf("scons succeeded but wrote no %s: %w", enabledModulesHeader, err)
	}
	modules := EnabledModules(data)
	if len(modules) == 0 {
		return nil, fmt.Errorf("%s enables no module", header)
	}
	return modules, nil
}
