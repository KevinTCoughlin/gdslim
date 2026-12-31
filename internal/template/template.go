package template

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/proc"
)

// Toolchain is what compiles a template: a Godot source tree, SCons, and
// Emscripten (Web) or the Android SDK with the NDK Godot asks for (Android).
type Toolchain struct {
	// Platform is "" for Web, or Android: which compiler the toolchain
	// has, and so which variants it builds.
	Platform string
	// AndroidSDK is the Android SDK folder (ANDROID_HOME), which holds the
	// NDK under ndk/<version>. Android only.
	AndroidSDK string
	// GodotSrc is a Godot source tree at the version to build.
	GodotSrc string
	// Emsdk is an emsdk folder whose emsdk_env.sh sets up Emscripten. If
	// empty, emcc must already be on PATH.
	Emsdk string
	// SCons is the scons command (default "scons").
	SCons string
	// Jobs is how many compiles run at once (default: one per CPU).
	Jobs int
	// Env is the environment the tools run with (default: this process's).
	// The variables that change the build are part of the cache key.
	Env []string
	// Log receives the output of the tools.
	Log io.Writer
	// Progress receives what a person waiting should know, such as that the
	// source tree is busy with another build. Nil discards it.
	Progress io.Writer
}

func (t Toolchain) progress() io.Writer {
	if t.Progress == nil {
		return io.Discard
	}
	return t.Progress
}

// command returns a command run in Emscripten's environment. When ctx is
// done, it and every process it started are stopped.
func (t Toolchain) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	var cmd *exec.Cmd
	if t.Platform == Android {
		cmd = proc.Command(ctx, name, args...)
		// Godot's build reads the SDK's folder from ANDROID_HOME, and
		// would take ANDROID_SDK_ROOT without it.
		cmd.Env = append(slices.Clone(t.environ()), "ANDROID_HOME="+t.AndroidSDK)
		return cmd
	}
	if t.Emsdk == "" {
		cmd = proc.Command(ctx, name, args...)
	} else {
		// emsdk_env.sh only exists for sh-like shells, as in build_template.sh.
		script := `source "$0/emsdk_env.sh" >/dev/null 2>&1 && exec "$@"`
		cmd = proc.Command(ctx, "bash", append([]string{"-c", script, t.Emsdk, name}, args...)...)
	}
	cmd.Env = t.environ()
	return cmd
}

func (t Toolchain) scons() string {
	if t.SCons == "" {
		return "scons"
	}
	return t.SCons
}

// Versions returns the Godot version of the source tree and the compiler's:
// the Emscripten version, or for Android the NDK version, after checking
// every tool is there.
func (t Toolchain) Versions(ctx context.Context) (godot, emscripten string, err error) {
	if t.GodotSrc == "" {
		return "", "", errors.New("no Godot source tree: pass -godot-src or set GODOT_SRC (git clone --branch 4.8-stable https://github.com/godotengine/godot.git)")
	}
	versionPy, err := os.ReadFile(filepath.Join(t.GodotSrc, "version.py"))
	if err != nil {
		return "", "", fmt.Errorf("%s has no version.py, so is not a Godot source tree", t.GodotSrc)
	}
	if godot, err = SourceVersion(versionPy); err != nil {
		return "", "", fmt.Errorf("%s: %w", t.GodotSrc, err)
	}
	if t.Platform == Android {
		ndk, err := t.ndkVersion()
		if err != nil {
			return "", "", err
		}
		return godot, ndk, t.checkSCons(ctx)
	}
	if t.Emsdk != "" {
		if _, err := os.Stat(filepath.Join(t.Emsdk, "emsdk_env.sh")); err != nil {
			return "", "", fmt.Errorf("%s has no emsdk_env.sh, so is not an emsdk folder", t.Emsdk)
		}
	}
	probe, cancel, timedOut := proc.Probe(ctx)
	defer cancel()
	out, err := t.command(probe, "emcc", "--version").Output()
	if ctx.Err() != nil {
		return "", "", context.Cause(ctx)
	}
	if timedOut() {
		return "", "", fmt.Errorf("emcc --version did not finish in %v: check the Emscripten install (-emsdk, EMSDK or PATH)", proc.ProbeTimeout)
	}
	if err != nil {
		return "", "", fmt.Errorf("cannot run emcc (%v): pass -emsdk or set EMSDK to an emsdk folder with Emscripten installed and activated, or put emcc on PATH", err)
	}
	if emscripten, err = EmscriptenVersion(out); err != nil {
		return "", "", err
	}
	return godot, emscripten, t.checkSCons(ctx)
}

// checkSCons checks that SCons runs.
func (t Toolchain) checkSCons(ctx context.Context) error {
	probe, cancel, timedOut := proc.Probe(ctx)
	defer cancel()
	err := t.command(probe, t.scons(), "--version").Run()
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if timedOut() {
		return fmt.Errorf("%s --version did not finish in %v: check the SCons install, or pass -scons", t.scons(), proc.ProbeTimeout)
	}
	if err != nil {
		return fmt.Errorf("cannot run %s (%v): install SCons (pip install scons) or pass -scons", t.scons(), err)
	}
	return nil
}

var ndkVersionFunc = regexp.MustCompile(`(?s)def get_ndk_version\(\):\s*return\s*"([0-9][0-9.]*)"`)

// NDKVersion reads the Android NDK version a Godot source tree builds with
// from its platform/android/detect.py (get_ndk_version).
func NDKVersion(detectPy []byte) (string, error) {
	m := ndkVersionFunc.FindSubmatch(detectPy)
	if m == nil {
		return "", errors.New("platform/android/detect.py names no NDK version (get_ndk_version)")
	}
	return string(m[1]), nil
}

// ndkVersion returns the NDK version the source tree builds with, after
// checking the SDK holds it. Godot's build would otherwise install it with
// sdkmanager in the middle of a build, or compile with another compiler
// than the official template's, whose libc++_shared.so the export ships
// next to the engine.
func (t Toolchain) ndkVersion() (string, error) {
	detect, err := os.ReadFile(filepath.Join(t.GodotSrc, "platform", "android", "detect.py"))
	if err != nil {
		return "", fmt.Errorf("%s has no platform/android/detect.py, so cannot build for Android", t.GodotSrc)
	}
	ndk, err := NDKVersion(detect)
	if err != nil {
		return "", fmt.Errorf("%s: %w", t.GodotSrc, err)
	}
	if t.AndroidSDK == "" {
		return "", errors.New("no Android SDK: pass -android-sdk or set ANDROID_HOME to the SDK folder (the one that holds ndk/ and platform-tools/)")
	}
	dir := filepath.Join(t.AndroidSDK, "ndk", ndk)
	if _, err := os.Stat(filepath.Join(dir, "toolchains", "llvm", "prebuilt")); err != nil {
		return "", fmt.Errorf("the Android SDK %s has no NDK %s (no %s), the version Godot's source tree builds with: install it with sdkmanager \"ndk;%s\"", t.AndroidSDK, ndk, dir, ndk)
	}
	return ndk, nil
}

// Result is a template, built or taken from the cache.
type Result struct {
	Key      Key     `json:"key"`
	Hash     string  `json:"hash"`
	Template string  `json:"template"`
	SHA256   string  `json:"template_sha256"`
	Cached   bool    `json:"cached"`
	Seconds  float64 `json:"build_seconds"`
}

// ManifestName is the file in each cache entry that says what the entry
// was built from and what it holds.
const ManifestName = "manifest.json"

// Manifest is a cache entry's manifest. An entry whose manifest is missing,
// is for another key, or doesn't match the template's size and hash is
// rebuilt, never used.
type Manifest struct {
	Key          Key     `json:"key"`
	Hash         string  `json:"hash"`
	Template     string  `json:"template"`
	SHA256       string  `json:"template_sha256"`
	Size         int64   `json:"template_size"`
	BuildSeconds float64 `json:"build_seconds"`
	Built        string  `json:"built"`
}

// Build returns the Web template of the variant for a build profile and preset,
// from cacheDir/templates/<hash> if a previous call built it, or compiled
// with the toolchain and stored there.
//
// Builds may run at once. Builds in the same source tree take turns, since
// SCons writes its objects and output into the tree; a build that has to
// wait says so on t.Progress, and gives up when ctx is done. Each build
// compiles into a folder of its own and moves it into the cache only once
// it is complete, so the cache only ever holds whole entries. A build
// stopped before it could remove its work folder, as by SIGKILL, leaves it
// behind; the next build removes it once that build's process is gone.
func Build(ctx context.Context, t Toolchain, cacheDir string, profile []byte, p Preset, v Variant) (Result, error) {
	effective, err := EffectiveProfile(profile, p)
	if err != nil {
		return Result{}, err
	}
	return build(ctx, t, cacheDir, effective, p, v)
}

// BuildBaseline returns the baseline for a preset and variant: the Web
// template of the variant built from the same source tree, with the same Emscripten and the same
// SCons flags as the preset's templates, but with no build profile, so
// every class and module is in, as in the official template. Comparing a
// preset's template with it isolates what the profile changes from what
// the toolchain and flags change. It is cached as Build's templates are,
// under a key of its own (Key.Baseline), shared by every project.
func BuildBaseline(ctx context.Context, t Toolchain, cacheDir string, p Preset, v Variant) (Result, error) {
	return build(ctx, t, cacheDir, nil, p, v)
}

// build builds or takes from the cache the template of the variant for an
// effective profile (nil for the baseline) and preset.
func build(ctx context.Context, t Toolchain, cacheDir string, effective []byte, p Preset, v Variant) (Result, error) {
	if err := v.Check(); err != nil {
		return Result{}, err
	}
	if v.Platform != t.Platform {
		return Result{}, fmt.Errorf("the toolchain builds for %s, not the %s variant", platformName(t.Platform), v)
	}
	id, err := t.Identify(ctx)
	if err != nil {
		return Result{}, err
	}
	flags := Flags(p, v)
	key := id.key(effective, flags, v)
	hash := key.Hash()
	templates := filepath.Join(cacheDir, "templates")
	removeLeftovers(templates, t.progress())
	dir := filepath.Join(templates, hash)
	r := Result{Key: key, Hash: hash, Template: filepath.Join(dir, v.TemplateName())}
	cached := func() (Result, bool) {
		r, err := lookup(cacheDir, key)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				_, _ = fmt.Fprintf(t.progress(), "Template: rebuilding the cache entry %s: %v\n", dir, err)
			}
			return r, false
		}
		return r, true
	}
	if r, ok := cached(); ok {
		return r, nil
	}

	unlock, err := lockTree(ctx, t.GodotSrc, t.progress(), "building template "+hash)
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	// Another build may have stored it while this one waited.
	if r, ok := cached(); ok {
		return r, nil
	}

	// A build killed outright may have left its SCons running in the tree.
	if err := waitForStraySCons(ctx, t.GodotSrc, t.progress()); err != nil {
		return Result{}, err
	}

	if err := os.MkdirAll(templates, 0o755); err != nil {
		return Result{}, err
	}
	work, err := newWorkDir(templates, hash)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = os.RemoveAll(work) }() // nothing left once installed
	var profilePath string
	if effective != nil {
		if profilePath, err = filepath.Abs(filepath.Join(work, "profile.gdbuild")); err != nil {
			return Result{}, err
		}
		if err := os.WriteFile(profilePath, effective, 0o644); err != nil {
			return Result{}, err
		}
	}
	// Never copy a template, or link one from files, left over from an
	// earlier build. Objects SCons keeps: it rebuilds those whose inputs
	// changed, the generated headers that the profile sets included.
	built := filepath.Join(t.GodotSrc, filepath.FromSlash(v.BuiltFile()))
	if err := removeOutputs(built, v); err != nil {
		return Result{}, err
	}
	jobs := t.Jobs
	if jobs <= 0 {
		jobs = runtime.NumCPU()
	}
	cmd := t.command(ctx, t.scons(), SConsArgs(flags, profilePath, jobs)...)
	cmd.Dir = t.GodotSrc
	cmd.Stdout, cmd.Stderr = t.Log, t.Log
	start := time.Now()
	if err := runSCons(cmd, t.GodotSrc, hash); err != nil {
		if ctx.Err() != nil {
			return Result{}, fmt.Errorf("scons stopped in %s, with every compiler it started: %w", t.GodotSrc, context.Cause(ctx))
		}
		return Result{}, fmt.Errorf("scons failed in %s: %w", t.GodotSrc, err)
	}
	r.Seconds = time.Since(start).Seconds()
	sum, size, err := copyHashed(built, filepath.Join(work, v.TemplateName()))
	if err != nil {
		return Result{}, fmt.Errorf("scons succeeded but wrote no template: %w", err)
	}
	r.SHA256 = sum
	m := Manifest{Key: key, Hash: hash, Template: v.TemplateName(), SHA256: sum, Size: size,
		BuildSeconds: r.Seconds, Built: time.Now().UTC().Format(time.RFC3339)}
	if err := writeManifest(work, m); err != nil {
		return Result{}, err
	}
	// The entry is the template and its manifest, not the owner record. A
	// build killed between here and the rename leaves a folder with no
	// record, which other builds leave alone for unrecordedAge.
	if err := os.Remove(filepath.Join(work, OwnerName)); err != nil {
		return Result{}, err
	}
	if err := install(work, dir, key); err != nil {
		return Result{}, err
	}
	// Another tree's build may have stored the same key first: use what
	// the cache holds.
	if m, err := ReadEntry(dir, key); err == nil {
		r.SHA256 = m.SHA256
	} else {
		return Result{}, err
	}
	return r, nil
}

// Identity is what, besides the build profile, the preset and the variant,
// decides the template a toolchain builds, and so keys the cache: the
// Godot and Emscripten versions, and the rest of Toolchain.Inputs.
type Identity struct {
	Godot      string `json:"godot"`
	Emscripten string `json:"emscripten"`
	// NDK is the Android NDK version, for an Android toolchain.
	NDK    string            `json:"ndk,omitempty"`
	Inputs map[string]string `json:"inputs,omitempty"`
}

func platformName(p string) string {
	if p == "" {
		return "web"
	}
	return p
}

// Identify checks every tool is there, as Versions does, and returns the
// toolchain's identity.
func (t Toolchain) Identify(ctx context.Context) (Identity, error) {
	godot, compiler, err := t.Versions(ctx)
	if err != nil {
		return Identity{}, err
	}
	inputs, err := t.Inputs(ctx)
	if err != nil {
		return Identity{}, err
	}
	if t.Platform == Android {
		return Identity{Godot: godot, NDK: compiler, Inputs: inputs}, nil
	}
	return Identity{Godot: godot, Emscripten: compiler, Inputs: inputs}, nil
}

// key returns the key of the template of the variant built with flags from
// the effective profile (nil for the baseline).
func (id Identity) key(effective []byte, flags []string, v Variant) Key {
	key := NewKey(id.Godot, id.Emscripten, effective, flags)
	key.NDK = id.NDK
	key.Inputs = id.Inputs
	key.Variant = v
	return key
}

// Lookup returns the template Build would return for a build profile (nil
// for BuildBaseline's) if the cache already holds it, without the
// toolchain: id says what the toolchain would build. It never builds, and
// never writes to the cache, so it can read one it may not change. The
// error wraps fs.ErrNotExist if the cache has no entry for it.
func Lookup(cacheDir string, id Identity, profile []byte, p Preset, v Variant) (Result, error) {
	var effective []byte
	if profile != nil {
		var err error
		if effective, err = EffectiveProfile(profile, p); err != nil {
			return Result{}, err
		}
	}
	return lookup(cacheDir, id.key(effective, Flags(p, v), v))
}

// lookup returns the cache's entry for key, checked as ReadEntry checks it.
func lookup(cacheDir string, key Key) (Result, error) {
	hash := key.Hash()
	dir := filepath.Join(cacheDir, "templates", hash)
	r := Result{Key: key, Hash: hash, Template: filepath.Join(dir, key.Variant.TemplateName())}
	m, err := ReadEntry(dir, key)
	if err != nil {
		return r, err
	}
	r.SHA256, r.Cached = m.SHA256, true
	return r, nil
}

// runSCons runs cmd, the build of the template hash in src, recording it
// in src (SConsName) while it runs.
func runSCons(cmd *exec.Cmd, src, hash string) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	remove, err := recordSCons(src, cmd.Process.Pid, hash)
	if err != nil {
		if cmd.Cancel != nil {
			_ = cmd.Cancel()
		}
		_ = cmd.Wait()
		return fmt.Errorf("recording the SCons run: %w", err)
	}
	defer remove()
	return cmd.Wait()
}

// ReadEntry reads the cache entry dir for key and checks it: its manifest
// must be for key, and its template must have the size and SHA-256 the
// manifest records. The error wraps fs.ErrNotExist if there is no entry.
func ReadEntry(dir string, key Key) (Manifest, error) {
	if _, err := os.Stat(dir); err != nil {
		return Manifest{}, err
	}
	var m Manifest
	data, err := os.ReadFile(filepath.Join(dir, ManifestName))
	if errors.Is(err, fs.ErrNotExist) {
		return Manifest{}, errors.New("it has no manifest, so may be partial")
	}
	if err != nil {
		return Manifest{}, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("its manifest is unreadable: %w", err)
	}
	if m.Hash != key.Hash() || m.Key.Hash() != key.Hash() {
		return Manifest{}, errors.New("its manifest is for another key")
	}
	name := key.Variant.TemplateName()
	if m.Template != name {
		return Manifest{}, fmt.Errorf("its manifest names the template %q, not %q", m.Template, name)
	}
	sum, size, err := hashFile(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return Manifest{}, errors.New("it has no template")
	}
	if err != nil {
		return Manifest{}, err
	}
	if sum != m.SHA256 || size != m.Size {
		return Manifest{}, fmt.Errorf("its template has SHA-256 %s and %d bytes, but the manifest says %s and %d bytes", sum, size, m.SHA256, m.Size)
	}
	return m, nil
}

func writeManifest(dir string, m Manifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ManifestName), append(data, '\n'), 0o644)
}

// install moves the complete entry work to dir. If dir already holds a
// good entry for key, built meanwhile from another source tree, that one
// stays; one that is not good is replaced.
func install(work, dir string, key Key) error {
	err := os.Rename(work, dir)
	if err == nil {
		return nil
	}
	if _, statErr := os.Stat(dir); statErr != nil {
		return err
	}
	if _, err := ReadEntry(dir, key); err == nil {
		return nil
	}
	// os.Rename refuses to replace a folder, even an empty one.
	stale := dir + ".stale-" + rand.Text()
	if err := os.Rename(dir, stale); err != nil {
		return fmt.Errorf("replacing the unusable cache entry: %w", err)
	}
	defer func() { _ = os.RemoveAll(stale) }()
	return os.Rename(work, dir)
}

// removeOutputs removes the template SCons writes and the files it is
// zipped from (the .wasm, .js and others beside it).
// For Android it is the one library, which SCons moves out of bin/ once
// linked, so every build links again.
func removeOutputs(built string, v Variant) error {
	if v.IsAndroid() {
		if err := os.Remove(built); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	dir := filepath.Dir(built)
	prefix := filepath.Base(strings.TrimSuffix(built, ".zip")) + "."
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// copyHashed copies src to dst and returns its SHA-256 and size.
func copyHashed(src, dst string) (string, int64, error) {
	if err := copyFile(src, dst); err != nil {
		return "", 0, err
	}
	return hashFile(dst)
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// RequestName is the file gdslim build -from-cache writes in its output
// folder when the cache lacks a template it needs: a Request.
const RequestName = "template-request.json"

// Request is what a build that may only take templates from the cache
// needs built: the template for its profile, the baseline, or both. The
// build profile is the one it wrote; whoever builds from it must check it
// first (analyze.CheckProfile), since the build that wrote it ran the
// project.
type Request struct {
	Godot   string  `json:"godot"`
	Preset  string  `json:"preset"`
	Variant Variant `json:"variant"`
	// Profile is the build profile, as analyze wrote it; empty when only
	// the baseline is missing.
	Profile string `json:"profile,omitempty"`
	// Missing are "template", "baseline" or both.
	Missing []string `json:"missing"`
}
