package template

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// Toolchain is what compiles a template: a Godot source tree, Emscripten
// and SCons.
type Toolchain struct {
	// GodotSrc is a Godot source tree at the version to build.
	GodotSrc string
	// Emsdk is an emsdk folder whose emsdk_env.sh sets up Emscripten. If
	// empty, emcc must already be on PATH.
	Emsdk string
	// SCons is the scons command (default "scons").
	SCons string
	// Jobs is how many compiles run at once (default: one per CPU).
	Jobs int
	// Log receives the output of the tools.
	Log io.Writer
}

// command returns a command run in Emscripten's environment.
func (t Toolchain) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	if t.Emsdk == "" {
		return exec.CommandContext(ctx, name, args...)
	}
	// emsdk_env.sh only exists for sh-like shells, as in build_template.sh.
	script := `source "$0/emsdk_env.sh" >/dev/null 2>&1 && exec "$@"`
	return exec.CommandContext(ctx, "bash", append([]string{"-c", script, t.Emsdk, name}, args...)...)
}

func (t Toolchain) scons() string {
	if t.SCons == "" {
		return "scons"
	}
	return t.SCons
}

// Versions returns the Godot version of the source tree and the Emscripten
// version, after checking every tool is there.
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
	if t.Emsdk != "" {
		if _, err := os.Stat(filepath.Join(t.Emsdk, "emsdk_env.sh")); err != nil {
			return "", "", fmt.Errorf("%s has no emsdk_env.sh, so is not an emsdk folder", t.Emsdk)
		}
	}
	out, err := t.command(ctx, "emcc", "--version").Output()
	if err != nil {
		return "", "", fmt.Errorf("cannot run emcc (%v): pass -emsdk or set EMSDK to an emsdk folder with Emscripten installed and activated, or put emcc on PATH", err)
	}
	if emscripten, err = EmscriptenVersion(out); err != nil {
		return "", "", err
	}
	if err := t.command(ctx, t.scons(), "--version").Run(); err != nil {
		return "", "", fmt.Errorf("cannot run %s (%v): install SCons (pip install scons) or pass -scons", t.scons(), err)
	}
	return godot, emscripten, nil
}

// Result is a template, built or taken from the cache.
type Result struct {
	Key      Key     `json:"key"`
	Hash     string  `json:"hash"`
	Template string  `json:"template"`
	Cached   bool    `json:"cached"`
	Seconds  float64 `json:"build_seconds"`
}

// Build returns the Web release template for a build profile and preset,
// from cacheDir/templates/<hash> if a previous call built it, or compiled
// with the toolchain and stored there.
func Build(ctx context.Context, t Toolchain, cacheDir string, profile []byte, p Preset) (Result, error) {
	effective, err := EffectiveProfile(profile, p)
	if err != nil {
		return Result{}, err
	}
	godot, emscripten, err := t.Versions(ctx)
	if err != nil {
		return Result{}, err
	}
	flags := Flags(p)
	key := NewKey(godot, emscripten, effective, flags)
	hash := key.Hash()
	dir := filepath.Join(cacheDir, "templates", hash)
	r := Result{Key: key, Hash: hash, Template: filepath.Join(dir, TemplateName)}
	if _, err := os.Stat(r.Template); err == nil {
		r.Cached = true
		return r, nil
	}

	// Build into a fresh folder and move it into place only once complete,
	// so an interrupted build never leaves a template in the cache.
	partial := dir + ".partial"
	if err := os.RemoveAll(partial); err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(partial, 0o755); err != nil {
		return Result{}, err
	}
	profilePath, err := filepath.Abs(filepath.Join(partial, "profile.gdbuild"))
	if err != nil {
		return Result{}, err
	}
	if err := os.WriteFile(profilePath, effective, 0o644); err != nil {
		return Result{}, err
	}
	// Never copy a template left over from an earlier build.
	built := filepath.Join(t.GodotSrc, filepath.FromSlash(TemplateFile))
	if err := os.Remove(built); err != nil && !errors.Is(err, os.ErrNotExist) {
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
	if err := cmd.Run(); err != nil {
		return Result{}, fmt.Errorf("scons failed in %s: %w", t.GodotSrc, err)
	}
	r.Seconds = time.Since(start).Seconds()
	if err := copyFile(built, filepath.Join(partial, TemplateName)); err != nil {
		return Result{}, fmt.Errorf("scons succeeded but wrote no template: %w", err)
	}
	meta, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return Result{}, err
	}
	if err := os.WriteFile(filepath.Join(partial, "key.json"), append(meta, '\n'), 0o644); err != nil {
		return Result{}, err
	}
	if err := os.RemoveAll(dir); err != nil {
		return Result{}, err
	}
	if err := os.Rename(partial, dir); err != nil {
		return Result{}, err
	}
	return r, nil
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
