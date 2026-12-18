// Command gensavings measures what leaving each engine feature out of a Web
// export template saves, and writes <version>/savings_web.json, the table
// gdslim analyze's tips quote (analyze.Savings):
//
//	go run ./internal/godotdata/gensavings -src ~/godot-4.8-stable -emsdk ~/emsdk -j 6 -only disable_3d,disable_advanced_gui
//
// It builds a reference template (the safe preset's flags, no threads,
// release, an empty build profile: everything in) and, for each option it
// is asked for, a template from a build profile that turns only that option
// off, with the template cache and the source tree lock gdslim build uses.
// An entry is the reference's size less that template's: every file of the
// template zip, raw and compressed with brotli -q 11, a file at a time, as
// an export ships them.
//
// The options are those of the editor's build option table
// (build_options.json), the options of the class groups (class_groups.json)
// and module_<name>_enabled for each module gdslim decides
// (module_rules.json). -list prints them. Four kinds are special:
//
//   - The advanced text server is measured with the fallback one in its
//     place, as the smallest preset builds it.
//   - A module that other modules require takes them out with it; the entry
//     lists them (with). So does 3D physics for the csg module, which
//     doesn't compile without it.
//   - A class group's option is measured twice. "disable_advanced_gui" is a
//     build with the option against the reference. "disable_advanced_gui+always"
//     is the group as a profile gdslim writes leaves it when the project
//     names none of its classes: a build whose profile disables the group's
//     classes but the ones the editor always keeps (and what they need),
//     against the build with the option. That is what the option saves
//     such a project, and the entry lists it under keeping.
//   - The options for what the Web platform doesn't build (windowing, audio
//     drivers, RenderingDevice and its renderers and drivers) are turned off
//     in one build, named "web-absent". Each gets what that build saves
//     (nothing, if the template is the reference's byte for byte) and lists
//     the others (together): alone it saves at most that.
//
// A build that only turns a module off relinks, in minutes; one that
// changes a define the whole engine sees (disable_3d, disable_advanced_gui)
// recompiles it. So a full table takes hours, and -only measures a part:
// entries already in the table stay, and the options still to measure are
// listed in it under unmeasured. A table measured with another Godot or
// Emscripten version, or other flags, is refused: pass -fresh to start over.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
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

const about = "Measured by go run ./internal/godotdata/gensavings; do not edit. Each entry is what a Web template " +
	"built with only that option off is smaller by than the reference (an empty build profile: everything in), in bytes: every file of " +
	"the template, raw, and compressed with brotli -q 11. The savings overlap, so they don't add up."

const aboutAndroid = "Measured by go run ./internal/godotdata/gensavings -platform android; do not edit. Each entry is what the " +
	"Android engine library (libgodot_android.so, arm64-v8a, release) built with only that option off is smaller by than the reference " +
	"(an empty build profile: everything in), in bytes: the library as an APK holds it, raw (a Gradle export stores it uncompressed, " +
	"and strips it again, which changes it by a few hundred bytes), and compressed with brotli -q 11, a guide to what a download " +
	"of it weighs. The savings overlap, so they don't add up."

// androidAbsent are the build options for what the Android platform doesn't
// build: desktop windowing and audio drivers, accessibility, and the
// Direct3D 12 and Metal drivers. RenderingDevice, its renderers and Vulkan
// are in an Android template, and each is measured alone.
var androidAbsent = []string{"accesskit", "sdl", "wayland", "x11", "pulseaudio", "alsa", "d3d12", "metal"}

// platform is what differs between the Web and the Android table.
type platform struct {
	name string
	// absent and absentName: the options measured in one build, and its name.
	absent     []string
	absentName string
	skipped    map[string]string
	about      string
	variant    template.Variant
	table      string
}

var platforms = map[string]platform{
	analyze.PlatformWeb: {name: analyze.PlatformWeb, absent: webAbsent, absentName: webAbsentName, skipped: skipped, about: about,
		table: "savings_web.json"},
	analyze.PlatformAndroid: {name: analyze.PlatformAndroid, absent: androidAbsent, absentName: "android-absent",
		skipped: map[string]string{
			"module_text_server_fb_enabled": skipped["module_text_server_fb_enabled"],
			// Godot 4.8: platform/android/display_server_android.cpp calls
			// free_vulkan_global_context whether Vulkan is built or not.
			"vulkan": "not measured: an Android engine does not compile with only vulkan off (it is the one RenderingDevice driver there: see rendering_device)",
		}, about: aboutAndroid, variant: template.AndroidVariant(), table: "savings_android.json"},
}

// webAbsent are the build options for what the Web platform doesn't build:
// desktop windowing and audio drivers, accessibility, and RenderingDevice
// with its renderers and drivers (SConstruct turns rendering_device off for
// platform=web).
var webAbsent = []string{"accesskit", "sdl", "wayland", "x11", "pulseaudio", "alsa",
	"rendering_device", "forward_plus_renderer", "forward_mobile_renderer", "vulkan", "d3d12", "metal"}

// webAbsentName is the item that measures webAbsent in one build.
const webAbsentName = "web-absent"

// skipped are the options no reference build turns off alone, with why.
var skipped = map[string]string{
	"opengl3":                       "not measured: the Web template has no other renderer, so a template without it draws nothing",
	"module_text_server_fb_enabled": "not measured: it is off unless it replaces the advanced text server, whose entry is measured with it in",
}

// alsoOff are the options a reference build needs off with another, because
// the engine doesn't compile otherwise: Godot 4.8's csg module needs 3D
// physics (modules/csg/csg_shape.cpp calls is_using_collision without it).
// The entry includes what they save, and lists them (with).
var alsoOff = map[string]map[string]bool{
	"disable_physics_3d": {"module_csg_enabled": false},
}

const (
	textServerAdvanced = "module_text_server_adv_enabled"
	textServerFallback = "module_text_server_fb_enabled"
)

// item is one reference build: a profile that sets options, measured for
// ids (one option, or all of webAbsent).
type item struct {
	name    string
	ids     []string
	options map[string]bool
	// with are the options other than ids the build sets or SCons turns
	// off with them.
	with map[string]bool
	// A class group's "keeping" build has no option of its own: its
	// profile disables classes, the group's classes other than kept and
	// what inherits from them, and it is measured against the build with
	// the group's option, keptOf.
	classes []string
	kept    []string
	keptOf  string
}

// plan returns the reference builds for a version's tables, in order, and
// the options that have none, with why.
func plan(version string, on platform) ([]item, map[string]string, error) {
	load := func(read func(string) ([]byte, error)) []byte {
		data, err := read(version)
		if err != nil {
			panic(err)
		}
		return data
	}
	if !slices.Contains(godotdata.Versions(), version) {
		return nil, nil, fmt.Errorf("no data for Godot %s (have %s)", version, strings.Join(godotdata.Versions(), ", "))
	}
	options, err := analyze.LoadBuildOptions(load(godotdata.BuildOptions))
	if err != nil {
		return nil, nil, err
	}
	groups, err := analyze.LoadClassGroups(load(godotdata.ClassGroups))
	if err != nil {
		return nil, nil, err
	}
	modules, err := analyze.LoadModuleTable(load(godotdata.Modules))
	if err != nil {
		return nil, nil, err
	}
	rules, err := analyze.LoadModuleRules(load(godotdata.ModuleRules))
	if err != nil {
		return nil, nil, err
	}
	var items []item
	skip := maps.Clone(on.skipped)
	absent := item{name: on.absentName, options: map[string]bool{}}
	for _, o := range options.Options {
		switch {
		case skip[o.ID] != "":
		case slices.Contains(on.absent, o.ID):
			absent.ids = append(absent.ids, o.ID)
			absent.options[o.ID] = o.DisableValue
		case o.ID == textServerAdvanced:
			items = append(items, item{name: o.ID, ids: []string{o.ID},
				options: map[string]bool{o.ID: o.DisableValue, textServerFallback: true},
				with:    map[string]bool{textServerFallback: true}})
		default:
			it := item{name: o.ID, ids: []string{o.ID}, options: map[string]bool{o.ID: o.DisableValue}}
			for also, value := range alsoOff[o.ID] {
				it.options[also] = value
				it.with = map[string]bool{also: value}
			}
			items = append(items, it)
		}
	}
	if len(absent.ids) > 0 {
		items = append(items, absent)
	}
	db, err := analyze.LoadClassDB(load(godotdata.ClassDB))
	if err != nil {
		return nil, nil, err
	}
	var deps map[string][]string
	if err := json.Unmarshal(load(godotdata.ClassDependencies), &deps); err != nil {
		return nil, nil, err
	}
	// What every profile keeps, whatever the project uses.
	always := analyze.KeptClasses(nil, db, deps, analyze.Reach{})
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		g := groups[name]
		items = append(items, item{name: g.Option, ids: []string{g.Option}, options: map[string]bool{g.Option: true}})
		// The group as a project that names none of its classes has it:
		// only the classes the editor always keeps, and what they need.
		keeping := item{name: g.Option + "+always", keptOf: g.Option}
		for _, class := range slices.Sorted(maps.Keys(db)) {
			switch {
			case always[class]:
				if slices.Contains(g.Classes, class) {
					keeping.kept = append(keeping.kept, class)
				}
			case inGroup(class, g.Classes, db):
				keeping.classes = append(keeping.classes, class)
			}
		}
		if len(keeping.kept) > 0 && len(keeping.classes) > 0 {
			items = append(items, keeping)
		}
	}
	platforms, err := analyze.LoadPlatformModules(load(godotdata.PlatformModules))
	if err != nil {
		return nil, nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(rules.Modules)) {
		if !slices.Contains(platforms[on.name], name) {
			continue // the platform's templates never build it: nothing to measure
		}
		id := moduleOption(name)
		it := item{name: id, ids: []string{id}, options: map[string]bool{id: false}}
		for _, dependent := range dependents(name, modules) {
			if it.with == nil {
				it.with = map[string]bool{}
			}
			it.with[moduleOption(dependent)] = false
		}
		items = append(items, it)
	}
	return items, skip, nil
}

// inGroup reports whether class is one of a group's classes or inherits
// from one.
func inGroup(class string, group []string, db analyze.ClassDB) bool {
	for at, steps := class, 0; at != "" && steps <= len(db); at, steps = db[at].Parent, steps+1 {
		if slices.Contains(group, at) {
			return true
		}
	}
	return false
}

func moduleOption(module string) string { return "module_" + module + "_enabled" }

// dependents returns the modules that cannot build without module, directly
// or through another, sorted: SCons turns them off with it.
func dependents(module string, table map[string]analyze.Module) []string {
	found := map[string]bool{module: true}
	for grew := true; grew; {
		grew = false
		for name, m := range table {
			if !found[name] && !m.DisabledByDefault && slices.ContainsFunc(m.Requires, func(r string) bool { return found[r] }) {
				found[name], grew = true, true
			}
		}
	}
	delete(found, module)
	return slices.Sorted(maps.Keys(found))
}

func main() {
	version := flag.String("version", "4.8", "the Godot version, as godotdata names it")
	platformName := flag.String("platform", analyze.PlatformWeb, "web (the template zip) or android (the arm64-v8a release engine library)")
	out := flag.String("o", "", "the table to add to and write (default: internal/godotdata/<version>/savings_<platform>.json)")
	only := flag.String("only", "", "the options to measure, comma-separated, as -list names them (default: every one the table lacks)")
	list := flag.Bool("list", false, "print the options and whether the table has them, and build nothing")
	fresh := flag.Bool("fresh", false, "start a new table instead of adding to the one there")
	brotli := flag.String("brotli", "brotli", "the brotli tool")
	tc := template.Toolchain{}
	flag.StringVar(&tc.GodotSrc, "src", os.Getenv("GODOT_SRC"), "the Godot source tree at that version (env GODOT_SRC)")
	flag.StringVar(&tc.Emsdk, "emsdk", os.Getenv("EMSDK"), "the emsdk folder; empty if emcc is on PATH (env EMSDK)")
	flag.StringVar(&tc.AndroidSDK, "android-sdk", envOr("ANDROID_HOME", os.Getenv("ANDROID_SDK_ROOT")), "android: the Android SDK folder, with the NDK Godot's source tree builds with (env ANDROID_HOME)")
	flag.StringVar(&tc.SCons, "scons", envOr("SCONS", "scons"), "the scons command (env SCONS)")
	flag.IntVar(&tc.Jobs, "j", 0, "compile jobs at once (default: one per CPU)")
	cache := flag.String("cache", envOr("GDSLIM_CACHE", defaultCache()), "the template cache, as gdslim build's (env GDSLIM_CACHE)")
	timeout := flag.Duration("timeout", 2*time.Hour, "the longest each build may take, waiting for another build in the same source tree included")
	logPath := flag.String("log", "", "where the tools' output goes (default: standard error)")
	flag.Parse()
	on, ok := platforms[*platformName]
	if !ok {
		fmt.Fprintf(os.Stderr, "gensavings: -platform %q: want web or android\n", *platformName)
		os.Exit(2)
	}
	tc.Platform = on.variant.Platform
	if *out == "" {
		*out = filepath.Join("internal", "godotdata", *version, on.table)
	}
	tc.Progress, tc.Log = os.Stderr, os.Stderr
	if *logPath != "" {
		f, err := os.Create(*logPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gensavings: %v\n", err)
			os.Exit(1)
		}
		defer func() { _ = f.Close() }()
		tc.Log = f
	}
	if err := run(tc, on, *version, *out, *only, *cache, *brotli, *timeout, *list, *fresh); err != nil {
		fmt.Fprintf(os.Stderr, "gensavings: %v\n", err)
		os.Exit(1)
	}
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func defaultCache() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ".gdslim-cache"
	}
	return filepath.Join(dir, "gdslim")
}

func run(tc template.Toolchain, on platform, version, out, only, cache, brotli string, timeout time.Duration, list, fresh bool) error {
	items, skip, err := plan(version, on)
	if err != nil {
		return err
	}
	table := analyze.Savings{}
	if data, err := os.ReadFile(out); err == nil && !fresh {
		if table, err = analyze.LoadSavings(data); err != nil {
			return fmt.Errorf("%s: %w", out, err)
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if list {
		for _, it := range items {
			state := "to measure"
			if has(table, it) {
				state = "measured"
			}
			fmt.Printf("%-40s %s\n", it.name, state)
		}
		for _, id := range slices.Sorted(maps.Keys(skip)) {
			fmt.Printf("%-40s %s\n", id, skip[id])
		}
		return nil
	}
	todo, err := choose(items, only, table)
	if err != nil {
		return err
	}
	if _, err := exec.LookPath(brotli); err != nil {
		return fmt.Errorf("no brotli tool (%w): install brotli or pass -brotli", err)
	}
	preset, variant := template.Presets["safe"], on.variant
	build := func(what string, profile []byte) (map[string]fileSize, error) {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		fmt.Fprintf(os.Stderr, "%s: building...\n", what)
		r, err := template.Build(ctx, tc, cache, profile, preset, variant)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if r.Cached {
			fmt.Fprintf(os.Stderr, "%s: from the cache (%s)\n", what, r.Hash[:12])
		} else {
			fmt.Fprintf(os.Stderr, "%s: built in %.0f s (%s)\n", what, r.Seconds, r.Hash[:12])
		}
		return measure(ctx, r.Template, brotli)
	}
	id, err := tc.Identify(context.Background())
	if err != nil {
		return err
	}
	flags := template.Flags(preset, variant)
	slices.Sort(flags)
	// The reference is built from an empty build profile, not taken as
	// gdslim build's baseline (no profile at all): every other template
	// here comes from a profile too, so the two differ by the option alone.
	empty, err := analyze.NewBuildProfile(nil, nil).Marshal()
	if err != nil {
		return err
	}
	baseline, err := build("reference (an empty build profile: everything in)", empty)
	if err != nil {
		return err
	}
	head := analyze.Savings{About: on.about, Godot: id.Godot, Emscripten: id.Emscripten, NDK: id.NDK, Platform: on.name,
		Preset: preset.Name, Variant: variant.String(), Flags: flags, Baseline: total(baseline)}
	if table.Godot != "" && (table.Godot != head.Godot || table.Emscripten != head.Emscripten || table.NDK != head.NDK || table.Platform != head.Platform ||
		!slices.Equal(table.Flags, head.Flags) || table.Baseline != head.Baseline) {
		return fmt.Errorf("%s was measured for %s with Godot %s, compiler %s, a reference template of %d bytes: this toolchain is for %s, Godot %s, compiler %s, %d bytes; pass -fresh to start a new table",
			out, table.Platform, table.Godot, table.Emscripten+table.NDK, table.Baseline.Raw, head.Platform, head.Godot, head.Emscripten+head.NDK, head.Baseline.Raw)
	}
	head.Options = table.Options
	if head.Options == nil {
		head.Options = map[string]analyze.OptionSaving{}
	}
	table = head
	write := func() error {
		table.Unmeasured = maps.Clone(skip)
		for _, it := range items {
			if !has(table, it) {
				for _, id := range it.ids {
					table.Unmeasured[id] = "not measured yet (gensavings -only " + it.name + ")"
				}
			}
		}
		data, err := table.Marshal()
		if err != nil {
			return err
		}
		return os.WriteFile(out, data, 0o644)
	}
	var failed []string
	for _, it := range todo {
		if it.keptOf != "" {
			if _, ok := table.Options[it.keptOf]; !ok {
				fmt.Fprintf(os.Stderr, "%s: measure %s first\n", it.name, it.keptOf)
				failed = append(failed, it.name)
				continue
			}
		}
		profile, err := analyze.NewBuildProfile(it.classes, it.options).Marshal()
		if err != nil {
			return err
		}
		built, err := build(it.name, profile)
		if err != nil {
			// A build that fails says so in the table; the rest go on.
			fmt.Fprintf(os.Stderr, "%v\n", err)
			failed = append(failed, it.name)
			continue
		}
		saved := analyze.Size{Raw: table.Baseline.Raw - total(built).Raw, Brotli: table.Baseline.Brotli - total(built).Brotli}
		switch {
		case it.keptOf != "":
			// Against the template built with the group's option, whose
			// size the option's entry gives.
			o := table.Options[it.keptOf]
			saved = analyze.Size{Raw: saved.Raw*-1 + o.Raw, Brotli: saved.Brotli*-1 + o.Brotli}
			o.Keeping = slices.DeleteFunc(o.Keeping, func(k analyze.KeepingSaving) bool { return slices.Equal(k.Kept, it.kept) })
			o.Keeping = append(o.Keeping, analyze.KeepingSaving{Kept: it.kept, Size: saved})
			table.Options[it.keptOf] = o
		case len(it.ids) == 1:
			keeping := table.Options[it.ids[0]].Keeping
			if len(keeping) > 0 {
				fmt.Fprintf(os.Stderr, "%s: measured again, so its keeping builds are dropped: measure them again\n", it.name)
			}
			table.Options[it.ids[0]] = analyze.OptionSaving{Size: saved, With: it.with}
		default:
			// One build for them all: each saves at most what they save
			// together, and nothing if the template is the reference's.
			if maps.Equal(built, baseline) {
				saved = analyze.Size{}
			}
			for _, id := range it.ids {
				others := slices.DeleteFunc(slices.Clone(it.ids), func(o string) bool { return o == id })
				table.Options[id] = analyze.OptionSaving{Size: saved, Together: others}
			}
		}
		fmt.Fprintf(os.Stderr, "%s: saves %d bytes raw, %d brotli\n", it.name, saved.Raw, saved.Brotli)
		if err := write(); err != nil {
			return err
		}
	}
	if err := write(); err != nil {
		return err
	}
	if len(failed) > 0 {
		return fmt.Errorf("not measured, the build failed: %s", strings.Join(failed, ", "))
	}
	return nil
}

// has reports whether the table has an entry for every option of an item,
// or its keeping build.
func has(table analyze.Savings, it item) bool {
	if it.keptOf != "" {
		return slices.ContainsFunc(table.Options[it.keptOf].Keeping, func(k analyze.KeepingSaving) bool { return slices.Equal(k.Kept, it.kept) })
	}
	for _, id := range it.ids {
		if _, ok := table.Options[id]; !ok {
			return false
		}
	}
	return true
}

// choose returns the items -only names, or the ones the table lacks.
func choose(items []item, only string, table analyze.Savings) ([]item, error) {
	var todo []item
	if only == "" {
		for _, it := range items {
			if !has(table, it) {
				todo = append(todo, it)
			}
		}
		return todo, nil
	}
	for name := range strings.SplitSeq(only, ",") {
		name = strings.TrimSpace(name)
		i := slices.IndexFunc(items, func(it item) bool { return it.name == name })
		if i < 0 {
			return nil, fmt.Errorf("-only %s: no such option; see -list", name)
		}
		todo = append(todo, items[i])
	}
	return todo, nil
}

// fileSize is a template file's size and what it holds.
type fileSize struct {
	analyze.Size
	SHA256 string
}

func total(files map[string]fileSize) analyze.Size {
	var t analyze.Size
	for _, f := range files {
		t.Raw += f.Raw
		t.Brotli += f.Brotli
	}
	return t
}

// measure returns the size of every file in a template zip, or, of a
// template that is one file (the Android engine library), of that file.
func measure(ctx context.Context, templateZip, brotli string) (map[string]fileSize, error) {
	files := map[string]fileSize{}
	add := func(name string, data []byte) error {
		cmd := exec.CommandContext(ctx, brotli, "-q", "11", "-c")
		cmd.Stdin = bytes.NewReader(data)
		compressed, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("%s -q 11 on %s: %w", brotli, name, err)
		}
		sum := sha256.Sum256(data)
		files[name] = fileSize{Size: analyze.Size{Raw: int64(len(data)), Brotli: int64(len(compressed))}, SHA256: hex.EncodeToString(sum[:])}
		return nil
	}
	if filepath.Ext(templateZip) == ".so" {
		data, err := os.ReadFile(templateZip)
		if err != nil {
			return nil, err
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("%s is empty", templateZip)
		}
		return files, add(template.AndroidEngine, data)
	}
	z, err := zip.OpenReader(templateZip)
	if err != nil {
		return nil, err
	}
	defer func() { _ = z.Close() }()
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			return nil, fmt.Errorf("%s in %s: %w", f.Name, templateZip, err)
		}
		if err := add(f.Name, data); err != nil {
			return nil, err
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s holds no files", templateZip)
	}
	return files, nil
}
