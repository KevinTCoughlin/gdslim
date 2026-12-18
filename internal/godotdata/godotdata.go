// Package godotdata holds the per-version engine data gdslim needs, embedded
// in the binary:
//
//   - <version>/classdb.json: the class tree, written by
//     spike/scripts/dump_classdb.gd from that version's editor;
//   - <version>/class_dependencies.json: the ADD_CLASS_DEPENDENCY table, read
//     from that version's source by analyze.ClassDependencies;
//   - <version>/build_options.json: the editor's build option table
//     (EditorBuildProfile in editor/settings/editor_build_profile.cpp), with
//     the defaults of the project settings it checks (main/main.cpp,
//     servers/), in analyze.BuildOptions' format;
//   - <version>/modules.json: the engine modules, with the classes each
//     declares and the modules it depends on, written from that version's
//     source by genmodules (go run ./internal/godotdata/genmodules -src
//     <godot source> -version <version>);
//   - <version>/module_rules.json: what a project needs each module for, by
//     hand, in analyze.ModuleRules' format;
//   - <version>/platform_modules.json: the modules a release template of
//     each platform builds (web; android, arm64), as SCons lists them for
//     gdslim's build flags with no profile (each module's can_build),
//     written by genmodules -platform-modules;
//   - <version>/option_needs.json: what the engine does not compile
//     without (an Android template with RenderingDevice needs Vulkan), by
//     hand, in analyze.OptionNeeds' format; genmodules -src checks each
//     entry's source line is still in the tree;
//   - <version>/compat_classes.json: the old class names the runtime still
//     resolves (ClassDB::add_compatibility_class), old name to new, written
//     from that version's source by genmodules;
//   - <version>/import_extensions.json: the extensions of the files the
//     editor imports, written from that version's editor by genmodules
//     -editor;
//   - <version>/member_classes.json: the classes each class's methods and
//     properties use (return values, arguments, property getters), from the
//     extension API that version's editor dumps, written by genmodules
//     -editor; see analyze.MemberClasses;
//   - <version>/class_groups.json: the classes the engine registers only
//     without a define an SCons option sets and the editor's build profile
//     has no option for (disable_advanced_gui), written from that version's
//     source by genmodules; see analyze.ClassGroups;
//   - <version>/savings_web.json: what leaving each build option, module
//     and class group out of a Web template saves, measured on reference
//     builds by gensavings (go run ./internal/godotdata/gensavings -h); see
//     analyze.Savings;
//   - <version>/savings_android.json: the same for the Android engine
//     library (libgodot_android.so, arm64-v8a, release), by gensavings
//     -platform android.
//
// A version is Godot's major.minor, as project.godot's config/features names it.
package godotdata

import (
	"embed"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

//go:embed */*.json
var files embed.FS

// Versions returns the Godot versions with data, sorted.
func Versions() []string {
	entries, _ := fs.ReadDir(files, ".")
	var versions []string
	for _, e := range entries {
		versions = append(versions, e.Name())
	}
	slices.Sort(versions)
	return versions
}

// ClassDB returns the class tree for a Godot version.
func ClassDB(version string) ([]byte, error) { return read(version, "classdb.json") }

// ClassDependencies returns the ADD_CLASS_DEPENDENCY table for a Godot version.
func ClassDependencies(version string) ([]byte, error) {
	return read(version, "class_dependencies.json")
}

// BuildOptions returns the build option table for a Godot version.
func BuildOptions(version string) ([]byte, error) { return read(version, "build_options.json") }

// Modules returns the module table for a Godot version.
func Modules(version string) ([]byte, error) { return read(version, "modules.json") }

// ModuleRules returns the rules that say which modules a project needs.
func ModuleRules(version string) ([]byte, error) { return read(version, "module_rules.json") }

// PlatformModules returns the modules each platform's release template
// builds, for a Godot version.
func PlatformModules(version string) ([]byte, error) {
	return read(version, "platform_modules.json")
}

// OptionNeeds returns what a Godot version does not compile without.
func OptionNeeds(version string) ([]byte, error) { return read(version, "option_needs.json") }

// CompatClasses returns the compatibility class names for a Godot version.
func CompatClasses(version string) ([]byte, error) { return read(version, "compat_classes.json") }

// ImportExtensions returns the extensions of the files a Godot version's
// editor imports.
func ImportExtensions(version string) ([]byte, error) {
	return read(version, "import_extensions.json")
}

// MemberClasses returns the classes each class's members use, for a Godot
// version.
func MemberClasses(version string) ([]byte, error) { return read(version, "member_classes.json") }

// ClassGroups returns the class groups of a Godot version.
func ClassGroups(version string) ([]byte, error) { return read(version, "class_groups.json") }

// SavingsWeb returns the measured savings table for a Godot version's Web
// templates.
func SavingsWeb(version string) ([]byte, error) { return read(version, "savings_web.json") }

// SavingsAndroid returns the measured savings table for a Godot version's
// Android engine library (arm64-v8a, release).
func SavingsAndroid(version string) ([]byte, error) { return read(version, "savings_android.json") }

func read(version, name string) ([]byte, error) {
	if !slices.Contains(Versions(), version) {
		return nil, fmt.Errorf("no data for Godot %q (have %s)", version, strings.Join(Versions(), ", "))
	}
	return files.ReadFile(version + "/" + name)
}
