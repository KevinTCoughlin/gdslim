package analyze

import (
	"bytes"
	"debug/elf"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

// A GDExtension is native code: no scan of the project's scenes and scripts
// says which engine classes it calls. What can be read is the library
// itself. A binding (godot-cpp, godot-rust, any other) reaches the engine
// through the GDExtension interface by name: it asks for a class's method
// with the class's name and the method's (classdb_get_method_bind), makes
// an object from the class's name (classdb_construct_object), and so on.
// Those names are text in the library, so every engine class whose name is
// in the library's bytes is kept.
//
// This keeps too much, on purpose: a class's name inside a longer word or
// in a message counts, and so does a binding that names every class whether
// the game uses it or not (then nothing is disabled, which is what such a
// binding needs: it looks every class up when it loads).
//
// Of an ELF library (Android, Linux) only the sections the loader maps as
// code and data are read (see libraryText). Its symbol tables are not: a
// symbol's name is not text the code passes to the engine, and a Rust or
// C++ symbol spells out the types of everything linked in, used or not,
// which would keep every singleton the binding knows.
//
// It can miss a class the library names no such way:
//   - a name built at run time (a prefix plus a suffix) or read from a file
//     or the network;
//   - a library whose text is packed, compressed or encrypted, or stored in
//     another encoding than ASCII or UTF-8 (UTF-16 or UTF-32 literals);
//   - a class named only by a library the extension loads itself and the
//     .gdextension file doesn't list under [dependencies];
//   - an object the library only receives from the engine and hands back,
//     never calling a method of its own class: its class needs no name, but
//     a script that then looks the class up would miss it.
//
// gdslim.keep (KeepFile) is for those.

// Target is what an analysis is for, when that changes what the project
// loads: the feature tags of the export, which pick a GDExtension's
// library.
type Target struct {
	// Features are the export's feature tags, such as android, arm64 and
	// release. Empty means no native library is read: the Web analysis,
	// whose build refuses presets with GDExtension support.
	Features []string
	// More are the feature tags of the export's other architectures, a set
	// each: an Android export for several ABIs ships a library for each,
	// and all are read.
	More [][]string
}

// Platform is the platform whose template is built: PlatformAndroid for an
// export with the android feature tag, else PlatformWeb. It says which
// modules SCons builds at all, and so which the module rules decide.
func (t Target) Platform() string {
	if slices.Contains(t.Features, PlatformAndroid) {
		return PlatformAndroid
	}
	return PlatformWeb
}

// androidArchTags are the architecture feature tags of each Android ABI
// (EditorExportPlatformAndroid's ABI table), with the ABI's own name.
var androidArchTags = map[string][]string{
	"arm64-v8a":   {"arm64", "arm64-v8a"},
	"armeabi-v7a": {"arm32", "armeabi-v7a"},
	"x86_64":      {"x86_64"},
	"x86":         {"x86_32", "x86"},
}

// AndroidFeatures are the feature tags of a release export for Android
// arm64 (EditorExportPlatformAndroid's preset and platform features, and
// the export's own), with the preset's custom features.
func AndroidFeatures(custom ...string) []string {
	return AndroidFeaturesFor("arm64-v8a", custom...)
}

// AndroidFeaturesFor is AndroidFeatures for one ABI: the tags that pick a
// GDExtension's library for it. An export for several ABIs picks a library
// for each.
func AndroidFeaturesFor(abi string, custom ...string) []string {
	tags := append([]string{"android", "mobile"}, androidArchTags[abi]...)
	return append(append(tags, "etc2", "astc", "template", "release", "template_release"), custom...)
}

// AndroidTarget is the target of a release export for the given Android
// ABIs (arm64-v8a if none), with the preset's custom features.
func AndroidTarget(abis []string, custom ...string) Target {
	if len(abis) == 0 {
		abis = []string{"arm64-v8a"}
	}
	t := Target{Features: AndroidFeaturesFor(abis[0], custom...)}
	for _, abi := range abis[1:] {
		t.More = append(t.More, AndroidFeaturesFor(abi, custom...))
	}
	return t
}

// ExtensionUse is what the analysis read from one GDExtension.
type ExtensionUse struct {
	// File is the .gdextension file.
	File string `json:"file"`
	// Libraries are the files read: the library for the target, and its
	// dependencies.
	Libraries []string `json:"libraries"`
	// Classes are the engine classes named in them, sorted.
	Classes []string `json:"classes"`
}

// extensionClasses are kept for any project that loads a GDExtension: the
// engine's own classes for loading one.
var extensionClasses = []string{"GDExtension", "GDExtensionManager"}

// ProjectExtensions finds the project's .gdextension files (the ones the
// export ships: see walkProject) and, for each, the library the target
// loads and its dependencies, and returns the engine classes named in
// them. A .gdextension with no library for the target is skipped, as the
// engine skips it. A library that is listed but missing is an error: the
// export would ship the game without it.
//
// For a target of several architectures (Target.More) it reads the library
// of each, and an extension's entry lists them all: one extension may name
// a class only in the code built for one of them.
func ProjectExtensions(project fs.FS, excluded Excludes, target Target, isClass func(string) bool, classNames []string) ([]ExtensionUse, error) {
	if len(target.Features) == 0 {
		return nil, nil
	}
	uses, err := extensionsFor(project, excluded, target.Features, isClass, classNames)
	if err != nil {
		return nil, err
	}
	for _, features := range target.More {
		more, err := extensionsFor(project, excluded, features, isClass, classNames)
		if err != nil {
			return nil, err
		}
		for _, m := range more {
			i := slices.IndexFunc(uses, func(u ExtensionUse) bool { return u.File == m.File })
			if i < 0 {
				uses = append(uses, m)
				continue
			}
			for _, lib := range m.Libraries {
				if !slices.Contains(uses[i].Libraries, lib) {
					uses[i].Libraries = append(uses[i].Libraries, lib)
				}
			}
			uses[i].Classes = slices.Compact(slices.Sorted(slices.Values(append(uses[i].Classes, m.Classes...))))
		}
	}
	return uses, nil
}

// extensionsFor is ProjectExtensions for one set of feature tags.
func extensionsFor(project fs.FS, excluded Excludes, targetFeatures []string, isClass func(string) bool, classNames []string) ([]ExtensionUse, error) {
	features := map[string]bool{}
	for _, f := range targetFeatures {
		features[f] = true
	}
	var uses []ExtensionUse
	err := walkProject(project, projectDataDir(project), excluded, func(p string) error {
		if strings.ToLower(suffix(p)) != ".gdextension" {
			return nil
		}
		data, err := fs.ReadFile(project, p)
		if err != nil {
			return err
		}
		values, err := ParseConfig(data)
		if err != nil {
			return fmt.Errorf("%s does not parse at %w", p, err)
		}
		lib, ok := bestTagged(values, "libraries/", features)
		if !ok {
			return nil
		}
		libPath, ok := ConfigString(lib)
		if !ok || libPath == "" {
			return fmt.Errorf("%s: the library for %s is %s, which gdslim cannot read as a path", p, strings.Join(targetFeatures, "."), lib)
		}
		paths := []string{libPath}
		if deps, ok := bestTagged(values, "dependencies/", features); ok {
			paths = append(paths, dependencyPaths(deps)...)
		}
		use := ExtensionUse{File: p}
		found := map[string]bool{}
		for _, lp := range paths {
			file, err := extensionPath(p, lp)
			if err != nil {
				return err
			}
			bin, err := fs.ReadFile(project, file)
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%s lists %s for %s, but the project has no such file: build the extension for the target first, "+
					"since gdslim reads the library for the engine classes it names, and the export would ship the game without it",
					p, lp, strings.Join(targetFeatures, "."))
			}
			if err != nil {
				return err
			}
			use.Libraries = append(use.Libraries, file)
			for _, c := range LibraryClasses(bin, classNames) {
				found[c] = true
			}
		}
		for _, c := range extensionClasses {
			if isClass(c) {
				found[c] = true
			}
		}
		for c := range found {
			use.Classes = append(use.Classes, c)
		}
		slices.Sort(use.Classes)
		uses = append(uses, use)
		return nil
	})
	return uses, err
}

// bestTagged returns the value of the section's key whose dot-separated
// tags are all features, the one with the most tags, as
// GDExtensionLibraryLoader::find_extension_library picks it; of equal ones,
// the first in key order.
func bestTagged(values map[string]string, section string, features map[string]bool) (string, bool) {
	best, bestTags := "", 0
	var keys []string
	for k := range values {
		if strings.HasPrefix(k, section) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		tags := strings.Split(strings.TrimPrefix(k, section), ".")
		all := true
		for _, t := range tags {
			if !features[strings.TrimSpace(t)] {
				all = false
				break
			}
		}
		if all && len(tags) > bestTags {
			best, bestTags = values[k], len(tags)
		}
	}
	return best, bestTags > 0
}

var dependencyKey = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"\s*:`)

// dependencyPaths returns the keys of a [dependencies] value, a dictionary
// from each library's path to where the export puts it.
func dependencyPaths(dict string) []string {
	var out []string
	for _, m := range dependencyKey.FindAllStringSubmatch(dict, -1) {
		if s, ok := ConfigString(`"` + m[1] + `"`); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// extensionPath resolves a library path of a .gdextension file to a path in
// the project: res:// is the project root, and any other path is relative
// to the file, as the engine reads it.
func extensionPath(gdextension, lib string) (string, error) {
	var p string
	if rest, ok := strings.CutPrefix(lib, "res://"); ok {
		p = path.Clean(rest)
	} else if strings.Contains(lib, "://") || path.IsAbs(lib) {
		return "", fmt.Errorf("%s lists the library %s, which is outside the project: gdslim cannot read it", gdextension, lib)
	} else {
		p = path.Join(path.Dir(gdextension), lib)
	}
	if !fs.ValidPath(p) {
		return "", fmt.Errorf("%s lists the library %s, which is outside the project: gdslim cannot read it", gdextension, lib)
	}
	return p, nil
}

// LibraryClasses returns the names in classNames found anywhere in a native
// library's text: its runs of letters, digits and underscores. A name
// counts inside a longer run too, since compilers store text end to end
// (Rust stores "Node2D" and "Performance" as Node2DPerformance).
//
// So a short name is kept for any longer word that holds it (IP for
// "GRIP", Tree for SceneTree), for the game's own text (Curve, a field of
// one game's tracks) and for machine code that happens to spell it (IP and
// Sky, each in a few instructions). No stricter rule was found that cannot
// miss a class. Checked on the Android arm64
// libraries of two godot-rust games (gdext, Rust 1.100, release, stripped
// of debug information), which name 53 and 49 classes this way:
//   - a whole string (a NUL on both sides, as C stores text): 11 classes
//     of each, the singletons. Label, Button, CanvasLayer and
//     AudioStreamPlayer, which the games use, are not among them.
//   - a whole word (no letter, digit or underscore on either side): 22 and
//     23. The same classes are missing: Rust text has no terminator and no
//     length beside it (the length is in the code or in another table), so
//     a name's neighbours are the texts the linker put next to it, method
//     names and file names included: ...ScreenTouchLabelNode2DPerformance,
//     ...ImageTexturecreate_from_image, ...SceneTreereport.json.
//   - a capital letter or a lower-case one before or after says nothing
//     either, for the same reason.
//
// No library built with a C++ binding was at hand to read. C++ stores text
// with a NUL after it, but a linker may keep "Tree" only as the end of
// "SceneTree", and a library does not say which binding built it.
func LibraryClasses(library []byte, classNames []string) []string {
	text := identifierText(libraryText(library))
	var out []string
	for _, name := range classNames {
		if name != "" && strings.Contains(text, name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// libraryText returns the bytes of a native library that its code can read
// as data at run time. For an ELF file with section headers, those are the
// sections the loader maps from the file (SHF_ALLOC, SHT_PROGBITS): code,
// which can hold short text inline, and constant and initialized data. The
// symbol and string tables, relocations, notes and debug information are
// left out. Any other file, or an ELF file gdslim cannot read that way, is
// read whole.
func libraryText(library []byte) []byte {
	f, err := elf.NewFile(bytes.NewReader(library))
	if err != nil {
		return library
	}
	defer func() { _ = f.Close() }()
	var out []byte
	for _, s := range f.Sections {
		if s.Type != elf.SHT_PROGBITS || s.Flags&elf.SHF_ALLOC == 0 {
			continue
		}
		if s.Flags&elf.SHF_COMPRESSED != 0 || s.Offset > uint64(len(library)) || s.FileSize > uint64(len(library))-s.Offset {
			return library
		}
		out = append(out, library[s.Offset:s.Offset+s.FileSize]...)
		out = append(out, 0)
	}
	if len(out) == 0 {
		return library
	}
	return out
}

// identifierText returns a binary's runs of two or more identifier bytes,
// each on a line.
func identifierText(data []byte) string {
	var b strings.Builder
	start := -1
	for i := 0; i <= len(data); i++ {
		if i < len(data) && isIdentByte(data[i], false) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 && i-start >= 2 {
			b.Write(data[start:i])
			b.WriteByte('\n')
		}
		start = -1
	}
	return b.String()
}
