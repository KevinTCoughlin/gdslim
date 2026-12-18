// Package template compiles a Godot export template from a build profile, or
// takes it from the cache: the Web template, or the Android engine library.
// It drives Godot's own build (SCons with Emscripten, or with the Android
// NDK), as spike/scripts/build_template.sh does for Web.
package template

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
)

// Preset is a named set of build choices on top of the project's profile.
type Preset struct {
	Name string
	// Flags are SCons arguments added to the Web release template's.
	Flags []string
	// Options override the profile's disabled_build_options. Godot's
	// SConstruct applies the profile's options after the command line, so a
	// preset that changes an option the profile may set must change it here.
	Options map[string]bool
	// MaxDiff is the largest fraction of a screenshot's pixels that may
	// differ from the official build's before verification refuses the preset.
	MaxDiff float64
	// Changes says, for the report, what a player could see change.
	Changes []string
}

// sizeFlags are the spike's size choices: full link-time optimization and
// the compiler's smallest code (-Oz).
var sizeFlags = []string{"production=yes", "lto=full", "optimize=size_extra"}

// Presets are the presets gdslim builds, by name.
var Presets = map[string]Preset{
	// Safe changes nothing a player can see: verified pixel-identical.
	"safe": {Name: "safe", Flags: sizeFlags},
	// Smallest also takes the simpler text server: no kerning or shaping.
	// The spike measured 1.36 % of pixels different, all inside text.
	"smallest": {
		Name:  "smallest",
		Flags: sizeFlags,
		Options: map[string]bool{
			"module_text_server_adv_enabled": false,
			"module_text_server_fb_enabled":  true,
		},
		MaxDiff: 0.02,
		Changes: []string{"text uses the fallback text server: no kerning, ligatures or complex scripts"},
	},
}

// PresetNames returns the preset names, sorted.
func PresetNames() []string {
	return slices.Sorted(func(yield func(string) bool) {
		for name := range Presets {
			if !yield(name) {
				return
			}
		}
	})
}

// Android is Variant.Platform for the Android engine library.
const Android = "android"

// AndroidABI is the Android ABI gdslim builds unless told otherwise: the
// one every phone sold today runs, and the only one Google Play requires.
const AndroidABI = "arm64-v8a"

// androidArch is each Android ABI's name in Godot's SCons (arch=), in the
// order AndroidABIs lists them.
var androidArch = [][2]string{{"arm64-v8a", "arm64"}, {"armeabi-v7a", "arm32"}, {"x86_64", "x86_64"}, {"x86", "x86_32"}}

// AndroidABIs are the Android ABIs gdslim can build the engine for: the
// ones Godot builds (platform/android/detect.py), arm64-v8a first.
func AndroidABIs() []string {
	var out []string
	for _, a := range androidArch {
		out = append(out, a[0])
	}
	return out
}

// AndroidArch is an Android ABI's name in Godot's SCons, such as arm64 for
// arm64-v8a; "" for an ABI gdslim does not build.
func AndroidArch(abi string) string {
	for _, a := range androidArch {
		if a[0] == abi {
			return a[1]
		}
	}
	return ""
}

// Variant is which of Godot's templates is built. For Web: with thread
// support or without, and debug or release. The zero value is the
// no-threads release Web template, the one the official no-threads export
// uses. Web builds with GDExtension support (dlink) are not a variant
// gdslim builds. For Android (Platform), it is the engine library of one
// ABI, libgodot_android.so, which goes into the official template in place
// of the official library (see AndroidTemplate).
type Variant struct {
	// Platform is "" for Web, or Android. It is left out of Web keys, so
	// the keys of entries built before Android encode as they did.
	Platform string `json:"platform,omitempty"`
	// Arch is the Android ABI, such as arm64-v8a; empty for Web.
	Arch string `json:"arch,omitempty"`
	// Threads builds with thread support (SCons threads=yes), which needs
	// a cross-origin isolated page; else threads=no.
	Threads bool `json:"threads"`
	// Debug builds the debug template (target=template_debug); else the
	// release one.
	Debug bool `json:"debug"`
}

// Target is the SCons target: template_debug or template_release.
func (v Variant) Target() string {
	if v.Debug {
		return "template_debug"
	}
	return "template_release"
}

// AndroidVariant is the Android release engine library for arm64-v8a.
func AndroidVariant() Variant { return AndroidVariantFor(AndroidABI) }

// AndroidVariantFor is the Android release engine library for an ABI
// (AndroidABIs).
func AndroidVariantFor(abi string) Variant { return Variant{Platform: Android, Arch: abi} }

// IsAndroid reports whether the variant is an Android engine library.
func (v Variant) IsAndroid() bool { return v.Platform == Android }

// Check refuses a variant gdslim cannot build.
func (v Variant) Check() error {
	switch {
	case v.Platform == "" && v.Arch == "":
		return nil
	case v.Platform != Android:
		return fmt.Errorf("gdslim builds no %q template: the platforms are web and %s", v.Platform, Android)
	case AndroidArch(v.Arch) == "":
		return fmt.Errorf("gdslim builds the Android engine for %s, not %q", strings.Join(AndroidABIs(), ", "), v.Arch)
	case v.Threads:
		return errors.New("thread support is a Web variant: the Android engine always has threads")
	case v.Debug:
		return errors.New("gdslim builds the Android release engine only so far, not the debug one")
	}
	return nil
}

// SConsArgs are the SCons arguments that pick the variant.
func (v Variant) SConsArgs() []string {
	if v.IsAndroid() {
		// Swappy paces Vulkan frames from prebuilt libraries Godot's tree
		// does not hold (misc/scripts/install_swappy_android.py fetches
		// them); naming it keeps the build the same with or without them.
		return []string{"platform=android", "arch=" + AndroidArch(v.Arch), "target=" + v.Target(), "swappy=no"}
	}
	threads := "threads=no"
	if v.Threads {
		threads = "threads=yes"
	}
	return []string{"platform=web", "target=" + v.Target(), threads}
}

// BuiltFile is the file SCons writes for the variant, relative to the
// Godot source tree, such as bin/godot.web.template_release.wasm32.nothreads.zip.
//
// The Android build moves the linked library into Godot's Gradle project:
// platform/android/java/lib/libs/release/arm64-v8a/libgodot_android.so.
func (v Variant) BuiltFile() string {
	if v.IsAndroid() {
		return "platform/android/java/lib/libs/release/" + v.Arch + "/" + AndroidEngine
	}
	f := "bin/godot.web." + v.Target() + ".wasm32"
	if !v.Threads {
		f += ".nothreads"
	}
	return f + ".zip"
}

// TemplateName is the file name Godot's export templates use for the
// variant, such as web_nothreads_release.zip; the cache uses it too.
// For Android it is the cache's name for the engine library, such as
// libgodot_android.arm64-v8a.release.so.
func (v Variant) TemplateName() string {
	if v.IsAndroid() {
		return "libgodot_android." + v.Arch + ".release.so"
	}
	name := "web"
	if !v.Threads {
		name += "_nothreads"
	}
	if v.Debug {
		return name + "_debug.zip"
	}
	return name + "_release.zip"
}

// String says what the variant is, such as "threads, debug".
func (v Variant) String() string {
	if v.IsAndroid() {
		return "Android " + v.Arch + ", release"
	}
	s := "no threads"
	if v.Threads {
		s = "threads"
	}
	if v.Debug {
		return s + ", debug"
	}
	return s + ", release"
}

// EffectiveProfile applies a preset's option overrides to a build profile
// and returns the result, canonically encoded: the same profile always
// encodes to the same bytes, whatever its whitespace or key order.
func EffectiveProfile(profile []byte, p Preset) ([]byte, error) {
	var bp analyze.BuildProfile
	if err := json.Unmarshal(profile, &bp); err != nil {
		return nil, fmt.Errorf("build profile: %w", err)
	}
	if bp.Type != "build_profile" {
		return nil, fmt.Errorf("build profile: type is %q, want \"build_profile\"", bp.Type)
	}
	options := map[string]bool{}
	for k, v := range bp.DisabledBuildOptions {
		options[k] = v
	}
	for k, v := range p.Options {
		options[k] = v
	}
	classes := slices.Clone(bp.DisabledClasses)
	slices.Sort(classes)
	return analyze.NewBuildProfile(slices.Compact(classes), options).Marshal()
}

// Key is what a compiled template depends on.
type Key struct {
	Godot string `json:"godot"`
	// Emscripten is the Emscripten version of a Web template; empty for
	// Android.
	Emscripten string `json:"emscripten"`
	// NDK is the Android NDK version of an Android engine; left out for Web.
	NDK string `json:"ndk,omitempty"`
	// Profile is the SHA-256 of the effective build profile; empty for the
	// baseline, built with no profile at all.
	Profile string   `json:"profile_sha256,omitempty"`
	Flags   []string `json:"flags"`
	// Inputs are the rest: the source tree's local changes and custom.py,
	// and the environment SCons and the compiler read (Toolchain.Inputs).
	Inputs map[string]string `json:"inputs,omitempty"`
	// Variant is the template variant, which Flags also select (target=,
	// threads=). It is left out for the no-threads release template, so
	// the keys of entries built before variants encode as they did.
	Variant Variant `json:"variant,omitzero"`
}

// NewKey returns the key for a template built by Godot version godot and
// Emscripten version emscripten from the effective profile, with the given
// SCons arguments (without the profile's path and -j, which don't change
// the result). A nil profile is the baseline's: no profile, so every class
// and module the flags allow is built in.
func NewKey(godot, emscripten string, profile []byte, flags []string) Key {
	f := slices.Clone(flags)
	slices.Sort(f)
	k := Key{Godot: godot, Emscripten: emscripten, Flags: f}
	if profile != nil {
		sum := sha256.Sum256(profile)
		k.Profile = hex.EncodeToString(sum[:])
	}
	return k
}

// Baseline reports whether the key is a baseline's, built with no profile.
func (k Key) Baseline() bool { return k.Profile == "" }

// Hash is the key's cache entry name: the SHA-256 of its JSON encoding
// (which sorts the inputs by name).
func (k Key) Hash() string {
	data, _ := json.Marshal(k) // strings always encode
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Flags returns the SCons arguments, other than the profile and -j, that
// build a preset's template of the variant.
func Flags(p Preset, v Variant) []string {
	return append(v.SConsArgs(), p.Flags...)
}

// SConsArgs returns the full SCons command line arguments. An empty
// profilePath, for the baseline, passes no build profile.
func SConsArgs(flags []string, profilePath string, jobs int) []string {
	args := slices.Clone(flags)
	if profilePath != "" {
		args = append(args, "build_profile="+profilePath)
	}
	return append(args, "-j"+strconv.Itoa(jobs))
}

var versionField = regexp.MustCompile(`(?m)^(major|minor|patch|status)\s*=\s*("?)([A-Za-z0-9_.]+)"?\s*$`)

// SourceVersion reads a Godot source tree's version.py and returns the
// version as the editor prints it before the build name, such as
// "4.8.stable" or "4.8.1.stable".
func SourceVersion(versionPy []byte) (string, error) {
	fields := map[string]string{}
	for _, m := range versionField.FindAllSubmatch(versionPy, -1) {
		fields[string(m[1])] = string(m[3])
	}
	for _, f := range []string{"major", "minor", "patch", "status"} {
		if fields[f] == "" {
			return "", fmt.Errorf("version.py has no %s", f)
		}
	}
	v := fields["major"] + "." + fields["minor"]
	if fields["patch"] != "0" {
		v += "." + fields["patch"]
	}
	return v + "." + fields["status"], nil
}

var emccVersion = regexp.MustCompile(`\) (\d+\.\d+\.\d+)`)

// EmscriptenVersion reads the version from `emcc --version` output.
func EmscriptenVersion(out []byte) (string, error) {
	for line := range strings.Lines(string(out)) {
		if strings.HasPrefix(line, "emcc ") {
			if m := emccVersion.FindStringSubmatch(line); m != nil {
				return m[1], nil
			}
		}
	}
	return "", errors.New("no version in emcc --version output")
}

// EditorMatches reports whether an editor's --version output is for the
// given source version: "4.8.stable.official.6b1d9928d" is for "4.8.stable".
func EditorMatches(editorVersion, source string) bool {
	for line := range strings.Lines(editorVersion) {
		line = strings.TrimSpace(line)
		if line == source || strings.HasPrefix(line, source+".") {
			return true
		}
	}
	return false
}

// AndroidEngine is the file name of Godot's engine library on Android, in
// an APK (lib/<abi>/), in the Gradle build template's AAR (jni/<abi>/) and
// in Godot's own build.
const AndroidEngine = "libgodot_android.so"
