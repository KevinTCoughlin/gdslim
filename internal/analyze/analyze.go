package analyze

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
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
	// BuildOptions are the build options the profile sets, with their values:
	// the editor's, then module_<name>_enabled=false for each module the
	// project doesn't need.
	BuildOptions map[string]bool
	// Modules is what the profile does with each engine module, and why.
	Modules map[string]ModuleChoice
	// ModuleKeepers trace class-based module decisions to their sources.
	ModuleKeepers map[string]Keeper
	// Reached are the classes kept only because a kept class's member uses
	// them, and scripts may call or read it: each with the member that
	// reached it, or reached a class that keeps it, as "Node3D.get_world_3d".
	Reached map[string]string
	// Tips say what in the project keeps each build option the build keeps,
	// then each class group it keeps part of, each with the measured saving
	// for dropping it (see Savings).
	Tips []Tip
	// Extensions are the GDExtensions whose libraries were read for the
	// engine classes they name (Options.Target), which are kept.
	Extensions []ExtensionUse
	// Savings is the table the tips' savings are from: Web templates. It is
	// empty for any other target (Options.Target), and no tip has a saving.
	Savings Savings
	// Needed are the build options the profile keeps only because the
	// engine does not compile without them (OptionNeed), by option: the
	// editor's rules alone would turn each off.
	Needed map[string]OptionNeed
}

// Options change how Analyze keeps classes.
type Options struct {
	// AllMembers keeps the classes every member of every kept class uses,
	// not only the members the project's scripts name.
	AllMembers bool
	// Target says which native libraries the project loads; see
	// ProjectExtensions. The zero value reads none.
	Target Target
}

// Analyze scans a project and computes its build profile with the given Godot
// version's data. excluded are the paths the export leaves out (see
// CompileExcludes).
func Analyze(project fs.FS, version string, excluded Excludes) (Result, error) {
	return AnalyzeWith(project, version, excluded, Options{})
}

// AnalyzeWith is Analyze with options.
//
// Besides the classes the project names, the profile keeps the ones scripts
// reach through engine members (see MemberClasses): for each kept class, the
// classes its members' signatures use, for members the scripts name (any
// identifier in a script, see ScriptWords), or every member with
// opts.AllMembers, until nothing new is added.
func AnalyzeWith(project fs.FS, version string, excluded Excludes, opts Options) (Result, error) {
	db, deps, err := loadVersion(version)
	if err != nil {
		return Result{}, err
	}
	options, err := loadBuildOptions(version)
	if err != nil {
		return Result{}, err
	}
	projectGodot, err := fs.ReadFile(project, "project.godot")
	if err != nil {
		return Result{}, err
	}
	compat, err := loadCompat(version)
	if err != nil {
		return Result{}, err
	}
	isClass := func(name string) bool { _, ok := db[name]; return ok }
	sources, err := ClassSources(project, Classes{Is: isClass, Compat: compat}, excluded)
	if err != nil {
		return Result{}, err
	}
	used := make(map[string]struct{}, len(sources))
	for name := range sources {
		used[name] = struct{}{}
	}
	table, rules, err := loadModules(version, opts.Target.Platform())
	if err != nil {
		return Result{}, err
	}
	keepList, err := readKeepList(project, isClass, compat, table)
	if err != nil {
		return Result{}, err
	}
	for _, c := range keepList.Classes {
		names := []string{c.Name}
		if now, ok := compat[c.Name]; ok {
			names = append(names, now)
		}
		for _, name := range names {
			used[name] = struct{}{}
			if _, ok := sources[name]; !ok {
				sources[name] = Source{Path: KeepFile, Line: c.Line}
			}
		}
	}
	extensions, err := ProjectExtensions(project, excluded, opts.Target, isClass, slices.Sorted(maps.Keys(db)))
	if err != nil {
		return Result{}, err
	}
	for _, e := range extensions {
		for _, name := range e.Classes {
			used[name] = struct{}{}
			if _, ok := sources[name]; !ok {
				sources[name] = Source{Path: e.Libraries[0]}
			}
		}
	}
	buildDeps, err := BuildDependencies(project, excluded)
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
	members, err := loadMemberClasses(version)
	if err != nil {
		return Result{}, err
	}
	reach := Reach{Members: members}
	if !opts.AllMembers {
		words, err := ScriptWords(project, excluded)
		if err != nil {
			return Result{}, err
		}
		reach.Named = func(m string) bool { return words[m] }
	}
	reasons := KeepReasons(used, db, deps, reach)
	keep := map[string]bool{}
	for name := range reasons {
		keep[name] = true
	}
	facts, err := ProjectModuleFacts(project, excluded)
	if err != nil {
		return Result{}, err
	}
	settings := ConfigValues(projectGodot)
	groups, err := loadClassGroups(version)
	if err != nil {
		return Result{}, err
	}
	savings, err := loadSavings(version, opts.Target.Platform())
	if err != nil {
		return Result{}, err
	}
	facts.Keep = map[string]string{}
	for _, m := range keepList.Modules {
		where := fmt.Sprintf("%s:%d", KeepFile, m.Line)
		if why := rules.LeftAlone(m.Name); why != "" {
			return Result{}, fmt.Errorf("%s: gdslim leaves module %s alone (%s); keep a class that needs it instead", where, m.Name, why)
		}
		facts.Keep[m.Name] = "listed in " + where
	}
	allNeeds, err := loadOptionNeeds(version)
	if err != nil {
		return Result{}, err
	}
	needs := allNeeds.For(opts.Target.Platform())
	// The editor's rules decide the options and gdslim's the modules; then
	// whatever the engine does not compile without comes back, and both are
	// decided again with it kept, until nothing is missing. Each round keeps
	// at least one more needed option, so there are at most len(needs)+1.
	needed := map[string]OptionNeed{}
	var buildOptions map[string]bool
	var modules map[string]ModuleChoice
	for range len(needs) + 1 {
		off := options.off(keep, settings, buildDeps, needed)
		buildOptions = options.values(off)
		modules = DeriveModules(table, rules, buildOptions, keep, facts, project)
		unmet := options.unmet(needs, off, modules)
		if len(unmet) == 0 {
			break
		}
		for _, need := range unmet {
			if _, ok := needed[need.Option]; !ok {
				needed[need.Option] = need
			}
		}
	}
	for _, m := range keepList.Modules {
		if o := rules.Modules[m.Name].BuiltUnless; o != "" && buildOptions[o] {
			return Result{}, fmt.Errorf("%s:%d: module %s is not built with %s, which the profile sets; keep a class that needs it instead", KeepFile, m.Line, m.Name, o)
		}
	}
	moduleKeepers := map[string]Keeper{}
	for name, m := range modules {
		if m.class != "" {
			moduleKeepers[name] = keeperOf(m.class, reasons, sources)
		}
	}
	tips := append(options.Tips(reasons, sources, settings, buildDeps, needed), GroupTips(groups, reasons, sources)...)
	savings.Annotate(tips)
	maps.Copy(buildOptions, DisabledModules(modules))
	return Result{
		GodotVersion:    version,
		UsedClasses:     names,
		DisabledClasses: disabledClasses(keep, db),
		BuildOptions:    buildOptions,
		Modules:         modules,
		ModuleKeepers:   moduleKeepers,
		Reached:         reached(reasons, KeepReasons(used, db, deps, Reach{})),
		Tips:            tips,
		Extensions:      extensions,
		Savings:         savings,
		Needed:          needed,
	}, nil
}

// reached returns the classes reasons keeps and without (the same walk
// without members) doesn't: each with the nearest member in the chain of
// reasons that leads to it. A class kept as the ancestor or dependency of a
// reached one is reached by the same member.
func reached(reasons, without map[string]Why) map[string]string {
	out := map[string]string{}
	for name := range reasons {
		if _, ok := without[name]; ok {
			continue
		}
		at := name
		for steps := 0; steps <= len(reasons); steps++ {
			why := reasons[at]
			if why.How == "member" {
				out[name] = why.Of + "." + why.Member
				break
			}
			if why.Of == "" {
				break
			}
			at = why.Of
		}
	}
	return out
}

// readKeepList reads the project's keep file (KeepFile), if it has one.
func readKeepList(project fs.FS, isClass func(string) bool, compat map[string]string, modules map[string]Module) (KeepList, error) {
	text, err := fs.ReadFile(project, KeepFile)
	if errors.Is(err, fs.ErrNotExist) {
		return KeepList{}, nil
	}
	if err != nil {
		return KeepList{}, err
	}
	return ParseKeepList(text,
		func(name string) bool { _, old := compat[name]; return old || isClass(name) },
		func(name string) bool { _, ok := modules[name]; return ok })
}

func loadCompat(version string) (map[string]string, error) {
	data, err := godotdata.CompatClasses(version)
	if err != nil {
		return nil, err
	}
	var compat map[string]string
	if err := json.Unmarshal(data, &compat); err != nil {
		return nil, fmt.Errorf("compatibility classes for Godot %s: %w", version, err)
	}
	return compat, nil
}

func loadMemberClasses(version string) (MemberClasses, error) {
	data, err := godotdata.MemberClasses(version)
	if err != nil {
		return nil, err
	}
	table, err := LoadMemberClasses(data)
	if err != nil {
		return nil, fmt.Errorf("member class table for Godot %s: %w", version, err)
	}
	return table, nil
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
