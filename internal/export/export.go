// Package export exports a Godot project to Web with the headless editor,
// with the official template or a custom one, and measures the result.
package export

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
	"github.com/kevintcoughlin/gdslim/internal/proc"
)

// Preset is a Web export preset gdslim adds to the project's copy: the
// project's own Web preset (Base), or the stock one, under another name,
// with another template and exclude filter.
type Preset struct {
	Name string
	// Base is the preset whose settings and options it exports with; the
	// zero value means StockWebPreset.
	Base WebPreset
	// ExcludeFilter is the editor's comma-separated list of path globs to
	// leave out of the pack, such as "tests/*, addons/gut/*". It replaces
	// Base's.
	ExcludeFilter string
	// Template is the template's path; empty means the official template
	// installed for the editor's version.
	Template string
	// Debug makes Template the debug template (custom_template/debug), for
	// Editor.Export with debug; else it is the release one.
	Debug bool
	// Platform is the preset's platform as export_presets.cfg names it;
	// empty means "Web".
	Platform string
	// Set are options written over Base's and the template, each value as
	// export_presets.cfg holds it (a string in quotes).
	Set map[string]string
}

// quote writes s as a Godot config string.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// AddPresets appends presets to an export_presets.cfg. The editor reads
// preset.0, preset.1, ... and stops at the first one missing, so each new
// preset takes the first index with no [preset.N] settings. An orphaned
// [preset.N.options] left at that index would merge into the new preset's
// options, so its keys are erased (key=null).
func AddPresets(cfg []byte, presets ...Preset) []byte {
	values := analyze.ConfigValues(cfg)
	out := bytes.Clone(cfg)
	next := 0
	for _, p := range presets {
		for sectionValues(values, "preset."+strconv.Itoa(next)) != nil {
			next++
		}
		stray := sectionValues(values, "preset."+strconv.Itoa(next)+".options")
		out = append(out, presetConfig(next, p.Base, p.Platform, p.Name, p.Template, p.Debug, p.ExcludeFilter, p.Set, stray)...)
		// Taken: the next preset goes after it.
		values["preset."+strconv.Itoa(next)+"/name"] = quote(p.Name)
		next++
	}
	return out
}

// CopyOptions say what CopyProject leaves out.
type CopyOptions struct {
	// Skip are folders left out whole, such as an output folder inside the
	// project, or one the caller replaces in the copy.
	Skip []string
	// All copies the files neither the editor nor an export reads as well
	// (analyze.ProjectUnread).
	All bool
}

// CopyProject copies a project to dst, so that adding presets and importing
// never touch the original. It leaves out .git, dst, each folder in
// opt.Skip and, unless opt.All is set, the files the editor never reads
// (analyze.ProjectUnread: what is in folders the editor does not enter, and
// compiler output in a build tool's cache), which it returns.
// A symbolic link to a path outside the project still points there from the
// copy; one inside the project points inside the copy.
func CopyProject(src, dst string, opt CopyOptions) (*analyze.Unread, error) {
	src, err := filepath.Abs(src)
	if err != nil {
		return nil, err
	}
	if dst, err = filepath.Abs(dst); err != nil {
		return nil, err
	}
	leave := map[string]bool{dst: true}
	for _, s := range opt.Skip {
		abs, err := filepath.Abs(s)
		if err != nil {
			return nil, err
		}
		leave[abs] = true
	}
	unread := &analyze.Unread{}
	if !opt.All {
		if unread, err = analyze.ProjectUnread(os.DirFS(src)); err != nil {
			return nil, err
		}
	}
	inside := func(p string) (string, bool) {
		rel, err := filepath.Rel(src, p)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", false
		}
		return rel, true
	}
	return unread, filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		slash := filepath.ToSlash(rel)
		switch {
		case d.IsDir() && leave[p]:
			return filepath.SkipDir
		case d.IsDir() && d.Name() == ".git" && rel != ".":
			return filepath.SkipDir
		case d.IsDir() && unread.Sparse(slash):
			return nil // made for the first file kept in it, if any
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case unread.LeftOut(slash):
			return nil
		}
		if unread.Sparse(path.Dir(slash)) {
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			to := link
			if !filepath.IsAbs(to) {
				to = filepath.Join(filepath.Dir(p), to)
			}
			if r, ok := inside(filepath.Clean(to)); ok {
				// Into the project: the same file of the copy, so the
				// editor never writes to the original.
				if link, err = filepath.Rel(filepath.Dir(target), filepath.Join(dst, r)); err != nil {
					return err
				}
			} else {
				link = to
			}
			return os.Symlink(link, target)
		case d.Type().IsRegular():
			return copyFile(p, target)
		}
		return nil // sockets, devices: not part of a project
	})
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

// Editor is the Godot editor that exports.
type Editor struct {
	Path string
	Log  io.Writer
	// Env is the environment the editor runs with (default: this
	// process's).
	Env []string
}

func (e Editor) run(ctx context.Context, args ...string) error {
	cmd := proc.Command(ctx, e.Path, append([]string{"--headless"}, args...)...)
	cmd.Stdout, cmd.Stderr = e.Log, e.Log
	cmd.Env = e.Env
	return cmd.Run()
}

// Version returns the editor's --version output.
func (e Editor) Version(ctx context.Context) (string, error) {
	probe, cancel, timedOut := proc.Probe(ctx)
	defer cancel()
	out, err := proc.Command(probe, e.Path, "--headless", "--version").Output()
	if timedOut() {
		return "", fmt.Errorf("the Godot editor %s did not answer --version in %v: pass -editor or set GODOT to a Godot editor", e.Path, proc.ProbeTimeout)
	}
	if err != nil {
		return "", fmt.Errorf("cannot run the Godot editor %s (%v): pass -editor or set GODOT", e.Path, err)
	}
	return string(out), nil
}

// Import imports a project's resources, as opening it in the editor does.
func (e Editor) Import(ctx context.Context, project string) error {
	// The editor's exit status says nothing useful here: a first import
	// logs errors for files it has yet to generate. The export checks.
	_ = e.run(ctx, "--path", project, "--import")
	return ctx.Err()
}

// ExportFile exports a project with the named preset to file, with the
// preset's release template. args go before the export option, such as
// --install-android-build-template. It fails if the editor wrote no file.
func (e Editor) ExportFile(ctx context.Context, project, preset, file string, args ...string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return err
	}
	if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
		return err
	}
	runErr := e.run(ctx, append(append([]string{"--path", project}, args...), "--export-release", preset, abs)...)
	if err := ctx.Err(); err != nil {
		return err
	}
	if st, err := os.Stat(abs); err != nil || st.Size() == 0 {
		return fmt.Errorf("exporting %q wrote no %s (editor: %v)", preset, filepath.Base(abs), runErr)
	}
	return nil
}

// Export exports a project with the named preset to dir/index.html, with
// the preset's debug template (--export-debug) if debug is set, else its
// release one.
func (e Editor) Export(ctx context.Context, project, preset, dir string, debug bool) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	abs, err := filepath.Abs(filepath.Join(dir, "index.html"))
	if err != nil {
		return err
	}
	outputs := []string{"index.html", "index.wasm", "index.pck"}
	for _, f := range outputs {
		if err := os.Remove(filepath.Join(dir, f)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	mode := "--export-release"
	if debug {
		mode = "--export-debug"
	}
	runErr := e.run(ctx, "--path", project, mode, preset, abs)
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, f := range outputs {
		if st, err := os.Stat(filepath.Join(dir, f)); err != nil || st.Size() == 0 {
			return fmt.Errorf("exporting %q wrote no %s (editor: %v)", preset, f, runErr)
		}
	}
	return nil
}

// File is the size of one file of an export, in bytes. Brotli is 0 when no
// brotli tool was found.
type File struct {
	Name   string `json:"file"`
	Raw    int64  `json:"raw"`
	Gzip   int64  `json:"gzip"`
	Brotli int64  `json:"brotli,omitempty"`
}

// Sizes is every file of an export and the total.
type Sizes struct {
	Files []File `json:"files"`
	Total File   `json:"total"`
}

// Measure returns the raw, gzip and, if brotli names the brotli tool, the
// brotli -q 11 size of every file in dir. Compressed sizes are kept in
// cacheDir by content, since every export with the same template ships the
// same index.wasm.
func Measure(ctx context.Context, dir, brotli, cacheDir string) (Sizes, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return Sizes{}, err
	}
	s := Sizes{Total: File{Name: "total"}}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return Sizes{}, err
		}
		sum := sha256.Sum256(data)
		id := hex.EncodeToString(sum[:])
		f := File{Name: e.Name(), Raw: int64(len(data))}
		if f.Gzip, err = cached(cacheDir, "gzip-"+id, func() (int64, error) { return gzipSize(data) }); err != nil {
			return Sizes{}, err
		}
		if brotli != "" {
			path := filepath.Join(dir, e.Name())
			if f.Brotli, err = cached(cacheDir, "brotli-"+id, func() (int64, error) { return brotliSize(ctx, brotli, path) }); err != nil {
				return Sizes{}, err
			}
		}
		s.Files = append(s.Files, f)
		s.Total.Raw += f.Raw
		s.Total.Gzip += f.Gzip
		s.Total.Brotli += f.Brotli
	}
	return s, nil
}

func cached(dir, name string, measure func() (int64, error)) (int64, error) {
	p := filepath.Join(dir, "sizes", name)
	if data, err := os.ReadFile(p); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil {
			return n, nil
		}
	}
	n, err := measure()
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
		_ = os.WriteFile(p, []byte(strconv.FormatInt(n, 10)+"\n"), 0o644)
	}
	return n, nil
}

type counter int64

func (c *counter) Write(p []byte) (int, error) { *c += counter(len(p)); return len(p), nil }

func gzipSize(data []byte) (int64, error) {
	var n counter
	w, err := gzip.NewWriterLevel(&n, gzip.BestCompression)
	if err != nil {
		return 0, err
	}
	if _, err := w.Write(data); err != nil {
		return 0, err
	}
	if err := w.Close(); err != nil {
		return 0, err
	}
	return int64(n), nil
}

func brotliSize(ctx context.Context, brotli, path string) (int64, error) {
	var n counter
	cmd := exec.CommandContext(ctx, brotli, "-q", "11", "-c", path)
	cmd.Stdout = &n
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("%s -q 11 %s: %w", brotli, path, err)
	}
	return int64(n), nil
}

// templatesDir returns where the editor installs export templates.
func templatesDir(goos, home, xdgData, appData string) string {
	switch goos {
	case "windows":
		return filepath.Join(appData, "Godot", "export_templates")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Godot", "export_templates")
	}
	if xdgData == "" {
		xdgData = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(xdgData, "godot", "export_templates")
}

// TemplatesRoot returns the folder where the editor installs export
// templates, a folder per version.
func TemplatesRoot() string {
	home, _ := os.UserHomeDir()
	return templatesDir(runtime.GOOS, home, os.Getenv("XDG_DATA_HOME"), os.Getenv("APPDATA"))
}

// OfficialTemplate returns the installed official template file for an
// editor version, such as "4.8.stable".
func OfficialTemplate(version, file string) (string, error) {
	p := filepath.Join(TemplatesRoot(), version, file)
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("the official template %s is not installed (no %s): install Godot %s's export templates from the editor, or pass -official-template", file, p, version)
	}
	return p, nil
}
