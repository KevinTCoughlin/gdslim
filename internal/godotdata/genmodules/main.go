// Command genmodules writes the tables a Godot version's source and editor
// give, from that version's source tree, its editor and the class tree
// already in godotdata:
//
//			go run ./internal/godotdata/genmodules -src ~/godot-4.8-stable -editor ~/godot-4.8 -version 4.8
//
//		  - <version>/modules.json: each module's classes (GDCLASS) and its
//		    dependencies (module_add_dependencies in config.py); see
//		    analyze.ModuleTable. What a project needs each module for is in the
//		    hand-written <version>/module_rules.json.
//		  - <version>/compat_classes.json: the old class names the runtime still
//		    resolves, the ClassDB::add_compatibility_class calls; see
//		    analyze.CompatibilityClasses.
//		  - <version>/class_groups.json: the classes the engine registers only
//		    without a define that an SCons option outside the editor's build
//		    options sets (disable_advanced_gui); see analyze.ClassGroups.
//		  - <version>/import_extensions.json, with -editor: the extensions of the
//		    files the editor imports, which it lists only once its importers are
//		    registered. They are the extensions the editor's resource loaders
//		    recognize less the ones the runtime's do.
//		  - <version>/member_classes.json, with -editor: the classes each class's
//		    methods and properties use, from the extension API the editor dumps
//		    (--dump-extension-api); see analyze.MemberClasses.
//
//	  - <version>/platform_modules.json, with -src and -platform-modules:
//	    the modules a release template of each platform builds (web, and
//	    android for arm64), as SCons lists them with gdslim's build flags and
//	    no profile. It runs SCons in the source tree, which needs Emscripten
//	    (-emsdk) and the Android SDK with Godot's NDK (-android-sdk), and
//	    compiles nothing; see analyze.PlatformModules.
//
// With -src it also checks the hand-written <version>/option_needs.json
// against the tree: the line each need names must still be in its file
// (analyze.CheckOptionNeeds).
//
// Without -src it writes only the -editor tables; without -editor, only the
// -src ones.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
	"github.com/kevintcoughlin/gdslim/internal/godotdata"
	"github.com/kevintcoughlin/gdslim/internal/template"
)

func main() {
	src := flag.String("src", os.Getenv("GODOT_SRC"), "the Godot source tree, for modules.json, compat_classes.json and class_groups.json (env GODOT_SRC; default: leave them as they are)")
	editor := flag.String("editor", os.Getenv("GODOT"), "the Godot editor at that version, for import_extensions.json and member_classes.json (env GODOT; default: leave them as they are)")
	version := flag.String("version", "4.8", "the Godot version, as godotdata names it")
	out := flag.String("o", "", "the folder to write the tables to (default: internal/godotdata/<version>)")
	var tc template.Toolchain
	platformModules := flag.Bool("platform-modules", false, "also write platform_modules.json: ask SCons, in -src, which modules each platform's template builds")
	flag.StringVar(&tc.SCons, "scons", envOr("SCONS", "scons"), "-platform-modules: the scons command (env SCONS)")
	flag.StringVar(&tc.Emsdk, "emsdk", os.Getenv("EMSDK"), "-platform-modules: the emsdk folder; empty if emcc is on PATH (env EMSDK)")
	flag.StringVar(&tc.AndroidSDK, "android-sdk", envOr("ANDROID_HOME", os.Getenv("ANDROID_SDK_ROOT")), "-platform-modules: the Android SDK folder (env ANDROID_HOME)")
	flag.Parse()
	if !*platformModules {
		tc = template.Toolchain{}
	} else if *src == "" {
		fmt.Fprintln(os.Stderr, "genmodules: -platform-modules needs -src")
		os.Exit(2)
	} else {
		tc.GodotSrc = *src
	}
	if err := run(*src, *editor, *version, *out, tc); err != nil {
		fmt.Fprintf(os.Stderr, "genmodules: %v\n", err)
		os.Exit(1)
	}
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// platformModules asks SCons for the modules of each platform's release
// template (template.Toolchain.BuiltModules).
func platformModules(tc template.Toolchain) (map[string][]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	tc.Log = os.Stderr
	out := map[string][]string{}
	for name, v := range map[string]template.Variant{analyze.PlatformWeb: {}, analyze.PlatformAndroid: template.AndroidVariant()} {
		t := tc
		t.Platform = v.Platform
		modules, err := t.BuiltModules(ctx, template.Presets["safe"], v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[name] = modules
	}
	return out, nil
}

func run(src, editor, version, out string, tc template.Toolchain) error {
	if src == "" && editor == "" {
		return fmt.Errorf("pass -src (or set GODOT_SRC) to a Godot source tree, -editor (or set GODOT) to its editor, or both")
	}
	classes, err := godotdata.ClassDB(version)
	if err != nil {
		return err
	}
	db, err := analyze.LoadClassDB(classes)
	if err != nil {
		return err
	}
	if out == "" {
		out = filepath.Join("internal", "godotdata", version)
	}
	tables := map[string][]byte{}
	if src != "" {
		table, err := analyze.ModuleTable(os.DirFS(src), db)
		if err != nil {
			return err
		}
		if tables["modules.json"], err = analyze.MarshalModuleTable(table); err != nil {
			return err
		}
		compat, err := analyze.CompatibilityClasses(os.DirFS(src), db)
		if err != nil {
			return err
		}
		if len(compat) == 0 {
			return fmt.Errorf("%s registers no compatibility classes: is it a Godot source tree?", src)
		}
		if tables["compat_classes.json"], err = analyze.MarshalCompatibilityClasses(compat); err != nil {
			return err
		}
		optionTable, err := godotdata.BuildOptions(version)
		if err != nil {
			return err
		}
		options, err := analyze.LoadBuildOptions(optionTable)
		if err != nil {
			return err
		}
		groups, err := analyze.ClassGroups(os.DirFS(src), options, db)
		if err != nil {
			return err
		}
		if tables["class_groups.json"], err = analyze.MarshalClassGroups(groups); err != nil {
			return err
		}
		needsData, err := godotdata.OptionNeeds(version)
		if err != nil {
			return err
		}
		needs, err := analyze.LoadOptionNeeds(needsData)
		if err != nil {
			return fmt.Errorf("option_needs.json: %w", err)
		}
		rulesData, err := godotdata.ModuleRules(version)
		if err != nil {
			return err
		}
		rules, err := analyze.LoadModuleRules(rulesData)
		if err != nil {
			return err
		}
		if err := analyze.CheckOptionNeeds(needs, options, rules, os.DirFS(src)); err != nil {
			return fmt.Errorf("option_needs.json: %w", err)
		}
		if tc.GodotSrc != "" {
			built, err := platformModules(tc)
			if err != nil {
				return err
			}
			for platform, modules := range built {
				for _, m := range modules {
					if _, ok := table[m]; !ok {
						return fmt.Errorf("SCons builds the module %q for %s, which modules/ does not hold", m, platform)
					}
				}
			}
			if tables["platform_modules.json"], err = analyze.MarshalPlatformModules(built); err != nil {
				return err
			}
		}
	}
	if editor != "" {
		exts, err := importExtensions(editor)
		if err != nil {
			return err
		}
		extData, err := json.Marshal(exts)
		if err != nil {
			return err
		}
		tables["import_extensions.json"] = append(bytes.ReplaceAll(extData, []byte(`","`), []byte(`", "`)), '\n')
		api, err := dumpExtensionAPI(editor)
		if err != nil {
			return err
		}
		members, err := analyze.MemberClassesFromAPI(api, db)
		if err != nil {
			return err
		}
		if tables["member_classes.json"], err = analyze.MarshalMemberClasses(members); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(tables)) {
		if err := os.WriteFile(filepath.Join(out, name), tables[name], 0o644); err != nil {
			return err
		}
	}
	return nil
}

// dumpExtensionAPI runs the editor's --dump-extension-api in an empty folder
// and returns the extension_api.json it writes there.
func dumpExtensionAPI(editor string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "gdslim-genmodules-api-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, editor, "--headless", "--dump-extension-api")
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%s --dump-extension-api: %w: %s", editor, err, output)
	}
	return os.ReadFile(filepath.Join(dir, "extension_api.json"))
}

// dumpExtensions prints the extensions the resource loaders recognize, on a
// line of its own, and quits: as a script (the runtime's loaders) or as an
// editor plugin (with the importers).
const dumpExtensions = `
	var exts := ResourceLoader.get_recognized_extensions_for_type("")
	exts.sort()
	print("GDSLIM_EXTENSIONS ", JSON.stringify(exts))
`

// importExtensions runs the editor twice on an empty project and returns, sorted,
// the extensions the editor's resource loaders recognize and the runtime's
// don't: those of the importers.
func importExtensions(editor string) ([]string, error) {
	dir, err := os.MkdirTemp("", "gdslim-genmodules-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	files := map[string]string{
		"project.godot":          "config_version=5\n\n[editor_plugins]\n\nenabled=PackedStringArray(\"res://addons/dump/plugin.cfg\")\n",
		"runtime.gd":             "extends SceneTree\n\nfunc _init() -> void:" + dumpExtensions + "\tquit()\n",
		"addons/dump/plugin.cfg": "[plugin]\n\nname=\"dump\"\ndescription=\"\"\nauthor=\"\"\nversion=\"1\"\nscript=\"plugin.gd\"\n",
		"addons/dump/plugin.gd":  "@tool\nextends EditorPlugin\n\nfunc _enter_tree() -> void:" + dumpExtensions + "\tget_tree().quit()\n",
	}
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			return nil, err
		}
	}
	runtime, err := extensions(editor, "--headless", "--path", dir, "--script", "res://runtime.gd")
	if err != nil {
		return nil, err
	}
	inEditor, err := extensions(editor, "--headless", "--editor", "--path", dir)
	if err != nil {
		return nil, err
	}
	var imported []string
	for _, e := range inEditor {
		if !slices.Contains(runtime, e) {
			imported = append(imported, e)
		}
	}
	if len(imported) == 0 {
		return nil, errors.New("the editor lists no extensions the runtime doesn't: were its importers registered?")
	}
	return imported, nil
}

func extensions(editor string, args ...string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	output, err := exec.CommandContext(ctx, editor, args...).CombinedOutput()
	for _, line := range strings.Split(string(output), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "GDSLIM_EXTENSIONS "); ok {
			var exts []string
			if err := json.Unmarshal([]byte(rest), &exts); err != nil {
				return nil, fmt.Errorf("%s %s: %w", editor, strings.Join(args, " "), err)
			}
			return exts, nil
		}
	}
	return nil, fmt.Errorf("%s %s printed no extensions (%v): %s", editor, strings.Join(args, " "), err, output)
}
