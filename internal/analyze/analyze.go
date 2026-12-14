package analyze

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"github.com/kevintcoughlin/gdslim/internal/godotdata"
)

// ProjectVersion returns the Godot version a project.godot was saved by: the
// first entry of config/features, such as "4.8" in
// config/features=PackedStringArray("4.8", "Forward Plus").
func ProjectVersion(projectGodot []byte) (string, bool) {
	for _, line := range strings.Split(decodeLossy(projectGodot), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "config/features=PackedStringArray(")
		if !ok {
			continue
		}
		rest, ok = strings.CutPrefix(strings.TrimLeft(rest, " "), `"`)
		if !ok {
			return "", false
		}
		version, _, ok := strings.Cut(rest, `"`)
		if !ok || version == "" {
			return "", false
		}
		return version, true
	}
	return "", false
}

// Result is what Analyze found in a project.
type Result struct {
	GodotVersion string
	// UsedClasses are the engine classes the project names, sorted.
	UsedClasses []string
	// DisabledClasses are the classes the build profile disables, sorted.
	DisabledClasses []string
}

// Analyze scans a project and computes its build profile with the given Godot
// version's data. excluded are the paths the export leaves out (see
// CompileExcludes).
func Analyze(project fs.FS, version string, excluded []*regexp.Regexp) (Result, error) {
	db, deps, err := loadVersion(version)
	if err != nil {
		return Result{}, err
	}
	used, err := UsedClasses(project, func(name string) bool { _, ok := db[name]; return ok }, excluded)
	if err != nil {
		return Result{}, err
	}
	var names []string
	for name := range used {
		if _, ok := db[name]; ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return Result{GodotVersion: version, UsedClasses: names, DisabledClasses: DisabledClasses(used, db, deps)}, nil
}

func loadVersion(version string) (ClassDB, map[string][]string, error) {
	classes, err := godotdata.ClassDB(version)
	if err != nil {
		return nil, nil, err
	}
	db, err := LoadClassDB(classes)
	if err != nil {
		return nil, nil, fmt.Errorf("class tree for Godot %s: %w", version, err)
	}
	table, err := godotdata.ClassDependencies(version)
	if err != nil {
		return nil, nil, err
	}
	var deps map[string][]string
	if err := json.Unmarshal(table, &deps); err != nil {
		return nil, nil, fmt.Errorf("dependency table for Godot %s: %w", version, err)
	}
	return db, deps, nil
}
