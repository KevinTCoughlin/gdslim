package analyze

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/kevintcoughlin/gdslim/internal/godotdata"
)

// PlatformWeb and PlatformAndroid name the platforms whose templates gdslim
// builds, as the platform module table does.
const (
	PlatformWeb     = "web"
	PlatformAndroid = "android"
)

// ModuleRules say which engine modules a project needs, for one Godot
// version. Every module in the version's module table that some platform's
// template builds is in Leave or in Modules.
type ModuleRules struct {
	// Leave: modules this never sets, with why: a build option in the
	// editor's table decides them.
	Leave map[string]string `json:"leave"`
	// Modules: when a project needs each other module.
	Modules map[string]ModuleRule `json:"modules"`
	// Platform is the platform the rules are applied for, and Built the
	// modules its release template builds (PlatformModules): any other
	// module is left alone, since no option makes SCons build it. A nil
	// Built leaves no module alone for the platform.
	Platform string          `json:"-"`
	Built    map[string]bool `json:"-"`
}

// notBuilt returns why a module is left alone for the platform, or "".
func (r ModuleRules) notBuilt(name string) string {
	if r.Built == nil || r.Built[name] {
		return ""
	}
	label := map[string]string{PlatformWeb: "Web", PlatformAndroid: "Android"}[r.Platform]
	if label == "" {
		label = r.Platform
	}
	return "not in " + label + " templates"
}

// LeftAlone returns why gdslim never sets a module's option: a build option
// decides it, or the platform's templates don't build it. "" if it does.
func (r ModuleRules) LeftAlone(name string) string {
	if why := r.Leave[name]; why != "" {
		return why
	}
	return r.notBuilt(name)
}

// LoadPlatformModules parses a platform module table: each platform's
// modules, as SCons builds them into its release template.
func LoadPlatformModules(data []byte) (map[string][]string, error) {
	var t map[string][]string
	err := json.Unmarshal(data, &t)
	return t, err
}

// MarshalPlatformModules writes a platform module table, a platform per
// line.
func MarshalPlatformModules(t map[string][]string) ([]byte, error) {
	var b strings.Builder
	b.WriteString("{\n")
	for i, platform := range slices.Sorted(maps.Keys(t)) {
		modules := slices.Clone(t[platform])
		slices.Sort(modules)
		line, err := json.Marshal(modules)
		if err != nil {
			return nil, err
		}
		name, _ := json.Marshal(platform)
		b.WriteString(" " + string(name) + ": " + strings.ReplaceAll(string(line), `","`, `", "`))
		if i < len(t)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("}\n")
	return []byte(b.String()), nil
}

// ModuleRule is when a project needs a module. It keeps the module when a
// class the module declares is kept, when Always is set, or when one of its
// conditions holds; and when a kept module depends on it.
type ModuleRule struct {
	// Always: every project keeps it, for this reason.
	Always string `json:"always"`
	// BuiltUnless: a build option that, set to true, stops SCons from
	// building the module at all (its config.py can_build), such as
	// disable_3d for csg. The module is then left alone.
	BuiltUnless string `json:"built_unless"`
	// Classes: more kept classes that need the module, such as Crypto for
	// mbedtls, which implements it.
	Classes []string `json:"classes"`
	// Files: extensions (lowercase, with the dot) of project files that need
	// it, imported or not.
	Files []string `json:"files"`
	// RawFiles: extensions of files the game loads as they are, with the
	// module's image loader: the project icon and boot splash, which the
	// export stores unimported, and files kept unimported.
	RawFiles []string `json:"raw_files"`
	// RawContains: a raw file with one of these extensions that holds one of
	// these texts, such as an SVG icon that embeds a JPEG.
	RawContains *struct {
		Files []string `json:"files"`
		Text  []string `json:"text"`
	} `json:"raw_contains"`
	// Words: identifiers that need it in a script or a scene, such as rpc.
	Words []string `json:"words"`
	// Imports: any import other than a plain one needs it (see plainImport),
	// for the decoders of VRAM-compressed textures.
	Imports bool `json:"imports"`
	// UnusedWith: a build option that, set to true, leaves the module
	// nothing to do although SCons still builds it, such as disable_3d for
	// raycast: the module is then disabled, whatever Always says.
	UnusedWith string `json:"unused_with"`
	// IgnoreUses: optional dependencies that don't keep a module the game
	// doesn't otherwise need, with why.
	IgnoreUses map[string]string `json:"ignore_uses"`
}

// LoadModuleRules parses a module rules file.
func LoadModuleRules(data []byte) (ModuleRules, error) {
	var r ModuleRules
	err := json.Unmarshal(data, &r)
	return r, err
}

// ModuleFacts are what the module rules read from a project.
type ModuleFacts struct {
	// Files maps each extension (lowercase) to the first file with it.
	Files map[string]string
	// RawFiles are the files loaded as they are, by extension: the project
	// icon and boot splash, and files with no .import or one that keeps them
	// as they are. An icon given by a uid that no .import resolves is listed
	// under unresolvedRaw, which every raw-file rule matches.
	RawFiles map[string][]string
	// Words maps each identifier in scripts, scenes and resources (which
	// can embed scripts, binary ones included) to the first file with it.
	Words map[string]string
	// Import is the first .import file that isn't a plain import, or "".
	Import string
	// Keep: modules the project's keep file lists, with where.
	Keep map[string]string
}

// plainImporters are importers whose output holds no VRAM-compressed image.
var plainImporters = map[string]bool{
	"csv_translation": true, "font_data_dynamic": true, "wav": true, "oggvorbisstr": true,
	"mp3": true, "keep": true, "skip": true,
}

// rawImporters keep a file as it is, to be read by an image loader.
var rawImporters = map[string]bool{"keep": true, "image": true}

// plainImport reports whether an .import file's output holds no
// VRAM-compressed or Basis Universal image: a plain importer, or a texture
// imported lossless (0), lossy (1) or uncompressed (3).
func plainImport(values map[string]string) bool {
	importer := settingValue(values["remap/importer"])
	if s, ok := importer.(string); ok && plainImporters[s] {
		return true
	}
	if importer != "texture" {
		return false
	}
	switch values["params/compress/mode"] {
	case "0", "1", "3":
		return true
	}
	return false
}

// unresolvedRaw stands for a raw file gdslim cannot name: an icon given by a
// uid no .import file has.
const unresolvedRaw = "uid://"

// rawSettings are the settings whose files the export stores unimported, for
// the game to load with an image loader at start (main/main.cpp).
var rawSettings = []string{"application/config/icon", "application/boot_splash/image"}

// ProjectModuleFacts reads what the module rules need from a project: the
// files the editor would (see walkProject), less the excluded ones.
func ProjectModuleFacts(project fs.FS, excluded Excludes) (ModuleFacts, error) {
	facts := ModuleFacts{Files: map[string]string{}, RawFiles: map[string][]string{}, Words: map[string]string{}}
	dataDir := projectDataDir(project)
	var files []string
	imports := map[string]map[string]string{} // source -> .import values
	err := walkProject(project, dataDir, excluded, func(p string) error {
		files = append(files, p)
		ext := strings.ToLower(suffix(p))
		if _, ok := facts.Files[ext]; !ok {
			facts.Files[ext] = p
		}
		switch ext {
		case ".import":
			data, err := fs.ReadFile(project, p)
			if err != nil {
				return err
			}
			values := ConfigValues(data)
			imports[strings.TrimSuffix(p, ".import")] = values
			if facts.Import == "" && !plainImport(values) {
				facts.Import = p
			}
		case ".gd", ".tscn", ".tres", ".scn", ".res", ".cs":
			data, err := fs.ReadFile(project, p)
			if err != nil {
				return err
			}
			if data, err = resourceBytes(p, data); err != nil {
				return err
			}
			for _, w := range words(decodeLossy(data)) {
				if _, ok := facts.Words[w]; !ok {
					facts.Words[w] = p
				}
			}
		}
		return nil
	})
	if err != nil {
		return facts, err
	}
	raw := map[string]bool{}
	for _, p := range files {
		if strings.HasSuffix(p, ".import") {
			continue
		}
		values, ok := imports[p]
		if !ok {
			raw[p] = true
			continue
		}
		if s, ok := settingValue(values["remap/importer"]).(string); ok && rawImporters[s] {
			raw[p] = true
		}
	}
	if text, err := fs.ReadFile(project, "project.godot"); err == nil {
		settings := ConfigValues(text)
		for _, name := range rawSettings {
			value, ok := settingValue(settings[name]).(string)
			if !ok || value == "" {
				continue
			}
			if p, ok := strings.CutPrefix(value, "res://"); ok {
				raw[path.Clean(p)] = true
			} else if p, ok := uidSource(value, imports); ok {
				raw[p] = true
			} else {
				raw[unresolvedRaw] = true
			}
		}
	}
	for _, p := range slices.Sorted(maps.Keys(raw)) {
		ext := strings.ToLower(suffix(p))
		if p == unresolvedRaw {
			ext = unresolvedRaw
		}
		facts.RawFiles[ext] = append(facts.RawFiles[ext], p)
	}
	return facts, nil
}

// uidSource finds the source an .import file gives a uid:// to.
func uidSource(uid string, imports map[string]map[string]string) (string, bool) {
	for _, source := range slices.Sorted(maps.Keys(imports)) {
		if settingValue(imports[source]["remap/uid"]) == uid {
			return source, true
		}
	}
	return "", false
}

// words returns the identifiers in text: runs of letters, digits and
// underscores.
func words(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !isWordRune(r) })
}

// ModuleChoice is what DeriveModules decided for a module.
type ModuleChoice struct {
	Keep bool `json:"keep"`
	// Leave: a build option or the platform decides it, not the project.
	Leave bool `json:"leave,omitempty"`
	// Why the module is kept or left alone.
	Why string `json:"why,omitempty"`
	// ClassKeeper explains the class that triggered a module rule, with
	// its chain and source filled in by AnalyzeWith.
	ClassKeeper *Keeper `json:"-"`
}

// DeriveModules decides, for each module in the table, whether the project
// needs it, by the rules:
//
//  1. a module in Leave is left to its build option, one the platform's
//     templates don't build (rules.Built) is left to the platform, and
//     so is one whose BuiltUnless option the profile sets (options);
//  2. a module whose UnusedWith option the profile sets is disabled; else
//     a module with Always set is kept, and so is one the keep file lists;
//  3. otherwise a module is kept when a class it declares or one of its
//     rule's classes is kept, or one of the rule's conditions holds;
//  4. a module kept, or left alone, keeps the modules it requires and the
//     ones it uses (save its rule's IgnoreUses), and theirs;
//  5. every other module is disabled.
//
// A module with no rule is kept, so a new version's table never drops a
// module nobody has looked at. project is read for RawContains.
func DeriveModules(table map[string]Module, rules ModuleRules, options map[string]bool, kept map[string]bool, facts ModuleFacts, project fs.FS) map[string]ModuleChoice {
	choices := map[string]ModuleChoice{}
	for _, name := range slices.Sorted(maps.Keys(table)) {
		if why := rules.LeftAlone(name); why != "" {
			choices[name] = ModuleChoice{Leave: true, Why: why}
			continue
		}
		rule, ok := rules.Modules[name]
		switch {
		case !ok:
			choices[name] = ModuleChoice{Keep: true, Why: "gdslim has no rule for it"}
		case rule.BuiltUnless != "" && options[rule.BuiltUnless]:
			choices[name] = ModuleChoice{Leave: true, Why: "not built with " + rule.BuiltUnless}
		case rule.UnusedWith != "" && options[rule.UnusedWith]:
			choices[name] = ModuleChoice{}
		case rule.Always != "":
			choices[name] = ModuleChoice{Keep: true, Why: rule.Always}
		case facts.Keep[name] != "":
			choices[name] = ModuleChoice{Keep: true, Why: facts.Keep[name]}
		default:
			choices[name] = rule.choose(table[name], kept, facts, project)
		}
	}
	// Dependencies of every module that may be built, kept or left alone. A
	// module left alone because it isn't built keeps nothing, but checking
	// would only drop what SCons ignores anyway.
	var queue []string
	for _, name := range slices.Sorted(maps.Keys(choices)) {
		if c := choices[name]; c.Keep || c.Leave {
			queue = append(queue, name)
		}
	}
	for i := 0; i < len(queue); i++ {
		from := queue[i]
		m := table[from]
		ignore := rules.Modules[from].IgnoreUses
		deps := slices.Clone(m.Requires)
		for _, u := range m.Uses {
			if _, ok := ignore[u]; !ok {
				deps = append(deps, u)
			}
		}
		for _, d := range deps {
			c, ok := choices[d]
			if !ok || c.Keep || c.Leave {
				continue
			}
			how := "uses"
			if slices.Contains(m.Requires, d) {
				how = "requires"
			}
			choices[d] = ModuleChoice{Keep: true, Why: fmt.Sprintf("module %s %s it", from, how)}
			queue = append(queue, d)
		}
	}
	return choices
}

// choose evaluates the project's use of a module after unconditional rules.
func (r ModuleRule) choose(m Module, kept map[string]bool, facts ModuleFacts, project fs.FS) ModuleChoice {
	for _, c := range append(slices.Clone(m.Classes), r.Classes...) {
		if kept[c] {
			return ModuleChoice{Keep: true, Why: "class " + c + " is kept", ClassKeeper: &Keeper{Class: c}}
		}
	}
	for _, ext := range r.Files {
		if p, ok := facts.Files[ext]; ok {
			return ModuleChoice{Keep: true, Why: "the project has " + p}
		}
	}
	if len(r.RawFiles) > 0 && len(facts.RawFiles[unresolvedRaw]) > 0 {
		return ModuleChoice{Keep: true, Why: "the project icon or boot splash is a uid gdslim cannot resolve"}
	}
	for _, ext := range r.RawFiles {
		if ps := facts.RawFiles[ext]; len(ps) > 0 {
			return ModuleChoice{Keep: true, Why: "the game loads " + ps[0] + " as it is"}
		}
	}
	if rc := r.RawContains; rc != nil {
		for _, ext := range rc.Files {
			for _, p := range facts.RawFiles[ext] {
				data, err := fs.ReadFile(project, p)
				if err != nil {
					return ModuleChoice{Keep: true, Why: "the game loads " + p + " as it is, and gdslim cannot read it"}
				}
				for _, text := range rc.Text {
					if strings.Contains(strings.ToLower(decodeLossy(data)), text) {
						return ModuleChoice{Keep: true, Why: fmt.Sprintf("the game loads %s as it is, and it holds %q", p, text)}
					}
				}
			}
		}
	}
	for _, w := range r.Words {
		if p, ok := facts.Words[w]; ok {
			return ModuleChoice{Keep: true, Why: fmt.Sprintf("%s says %q", p, w)}
		}
	}
	if r.Imports && facts.Import != "" {
		return ModuleChoice{Keep: true, Why: facts.Import + " may hold VRAM-compressed images"}
	}
	return ModuleChoice{}
}

// DisabledModules returns the build options that turn off the modules
// DeriveModules disables: module_<name>_enabled=false.
func DisabledModules(choices map[string]ModuleChoice) map[string]bool {
	off := map[string]bool{}
	for name, c := range choices {
		if !c.Keep && !c.Leave {
			off["module_"+name+"_enabled"] = false
		}
	}
	return off
}

// loadModules returns a version's module table and its rules for a
// platform ("" is Web).
func loadModules(version, platform string) (map[string]Module, ModuleRules, error) {
	data, err := godotdata.Modules(version)
	if err != nil {
		return nil, ModuleRules{}, err
	}
	table, err := LoadModuleTable(data)
	if err != nil {
		return nil, ModuleRules{}, fmt.Errorf("module table for Godot %s: %w", version, err)
	}
	if data, err = godotdata.ModuleRules(version); err != nil {
		return nil, ModuleRules{}, err
	}
	rules, err := LoadModuleRules(data)
	if err != nil {
		return nil, ModuleRules{}, fmt.Errorf("module rules for Godot %s: %w", version, err)
	}
	if data, err = godotdata.PlatformModules(version); err != nil {
		return nil, ModuleRules{}, err
	}
	platforms, err := LoadPlatformModules(data)
	if err != nil {
		return nil, ModuleRules{}, fmt.Errorf("platform module table for Godot %s: %w", version, err)
	}
	if platform == "" {
		platform = PlatformWeb
	}
	built, ok := platforms[platform]
	if !ok {
		return nil, ModuleRules{}, fmt.Errorf("no module table for %s templates of Godot %s", platform, version)
	}
	rules.Platform, rules.Built = platform, map[string]bool{}
	for _, m := range built {
		rules.Built[m] = true
	}
	return table, rules, nil
}
