package export

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// AndroidPlatform is the platform of an Android preset in
// export_presets.cfg.
const AndroidPlatform = "Android"

// androidABIs are the ABIs an Android preset can turn on
// (architectures/<abi>).
var androidABIs = []string{"armeabi-v7a", "arm64-v8a", "x86", "x86_64"}

// Gradle reports whether an Android preset exports with the Gradle build
// template (gradle_build/use_gradle_build) instead of the prebuilt APK
// template.
func (p WebPreset) Gradle() bool { return truthy(p.Options["gradle_build/use_gradle_build"]) }

// The formats an Android preset exports (gradle_build/export_format): an
// APK, or an Android App Bundle, which needs a Gradle build.
const (
	FormatAPK = "apk"
	FormatAAB = "aab"
)

// AndroidABIs returns the ABIs an Android preset turns on
// (architectures/<abi>), in the editor's order.
func (p WebPreset) AndroidABIs() []string {
	var out []string
	for _, a := range androidABIs {
		if truthy(p.Options["architectures/"+a]) {
			out = append(out, a)
		}
	}
	return out
}

// AndroidFormat returns the format an Android preset exports: FormatAPK,
// or FormatAAB. An AAR (a library for another app to embed, not a game to
// install) is an error.
func (p WebPreset) AndroidFormat() (string, error) {
	switch strings.TrimSpace(p.Options["gradle_build/export_format"]) {
	case "", "0":
		return FormatAPK, nil
	case "1":
		return FormatAAB, nil
	case "2":
		return "", errors.New("the preset exports an AAR (gradle_build/export_format=2), a library for another app, which gdslim does not build: pass -android-format apk or aab")
	}
	return "", fmt.Errorf("the preset's gradle_build/export_format is %s: want 0 (APK) or 1 (AAB)", p.Options["gradle_build/export_format"])
}

// AndroidOptions are the options gdslim sets on an Android preset to export
// the given ABIs in the given format (FormatAPK or FormatAAB): those ABIs
// on and the others off, and the format. pkg, if not empty, replaces the
// application id (package/unique_name).
func AndroidOptions(abis []string, format, pkg string) map[string]string {
	set := map[string]string{"gradle_build/export_format": "0"}
	if format == FormatAAB {
		set["gradle_build/export_format"] = "1"
	}
	for _, a := range androidABIs {
		set["architectures/"+a] = "false"
	}
	for _, a := range abis {
		set["architectures/"+a] = "true"
	}
	if pkg != "" {
		set["package/unique_name"] = quote(pkg)
	}
	return set
}

// AndroidNotes says what AndroidOptions changes in the preset.
func (p WebPreset) AndroidNotes(abis []string, format, pkg string) []string {
	var notes []string
	if own := p.AndroidABIs(); !sameSet(own, abis) {
		was := "none"
		if len(own) > 0 {
			was = strings.Join(own, ", ")
		}
		notes = append(notes, fmt.Sprintf("the export is for %s, not the preset's architectures (%s)", strings.Join(abis, ", "), was))
	}
	if own, err := p.AndroidFormat(); err != nil || own != format {
		was := "AAR"
		if err == nil {
			was = strings.ToUpper(own)
		}
		notes = append(notes, fmt.Sprintf("the export is an %s, not the preset's %s", strings.ToUpper(format), was))
	}
	if pkg != "" {
		notes = append(notes, "the application id is "+pkg+" (-android-package), not the preset's "+p.Option("package/unique_name"))
	}
	if p.Option("custom_template/release") != "" || p.Option("custom_template/debug") != "" {
		notes = append(notes, "the preset's custom templates are replaced by the official one and gdslim's")
	}
	if truthy(p.Settings["encrypt_pck"]) || truthy(p.Settings["encrypt_directory"]) {
		notes = append(notes, "encryption is turned off: gdslim's templates are built without an encryption key")
	}
	return notes
}

// sameSet reports whether a and b hold the same strings, in any order.
func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		if !slices.Contains(b, x) {
			return false
		}
	}
	return true
}

// rewriteZip copies the archive src to dst, entry by entry as stored,
// leaving out the entries drop names and writing the file replace[name] in
// place of each entry it names, compressed as that entry was. Every name in
// replace must be in src.
func rewriteZip(src, dst string, replace map[string]string, drop func(name string) bool) (err error) {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	w := zip.NewWriter(out)
	replaced := map[string]bool{}
	for _, f := range r.File {
		with, ok := replace[f.Name]
		switch {
		case ok:
			if replaced[f.Name] {
				return fmt.Errorf("%s holds %s twice", src, f.Name)
			}
			replaced[f.Name] = true
			e, err := w.CreateHeader(&zip.FileHeader{Name: f.Name, Method: f.Method, Modified: f.Modified})
			if err != nil {
				return err
			}
			in, err := os.Open(with)
			if err != nil {
				return err
			}
			_, err = io.Copy(e, in)
			_ = in.Close()
			if err != nil {
				return err
			}
		case drop != nil && drop(f.Name):
		case strings.HasSuffix(f.Name, "/"):
			// A folder's entry, which some archivers store as an empty
			// deflated stream: two bytes that cannot be copied into a
			// folder entry as they are.
			if _, err := w.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Store, Modified: f.Modified}); err != nil {
				return err
			}
		default:
			if err := w.Copy(f); err != nil {
				return err
			}
		}
	}
	for name := range replace {
		if !replaced[name] {
			return fmt.Errorf("%s holds no %s to replace", src, name)
		}
	}
	return w.Close()
}

// AndroidTemplate writes dst, an APK template for exports without Gradle
// (custom_template/release): the official template official
// (android_release.apk) with the engine library of each ABI in engines
// (ABI to file) replaced, and without the libraries of every other ABI, so
// an export can never mix gdslim's engine for one ABI with the official one
// for another. Everything else (the Java side, the manifest, the resources
// and libc++_shared.so) is the official template's; the export signs the
// APK it makes from it.
func AndroidTemplate(official string, engines map[string]string, engineName, dst string) error {
	replace := map[string]string{}
	for abi, engine := range engines {
		replace["lib/"+abi+"/"+engineName] = engine
	}
	return rewriteZip(official, dst, replace, func(name string) bool {
		abi, _, ok := strings.Cut(strings.TrimPrefix(name, "lib/"), "/")
		if !strings.HasPrefix(name, "lib/") || !ok {
			return false
		}
		_, keep := engines[abi]
		return !keep
	})
}

// GradleEngineAAR is the release engine archive of Godot's Gradle build
// template, relative to the project's android/build folder.
const GradleEngineAAR = "libs/release/godot-lib.template_release.aar"

// SetGradleEngine puts each ABI's engine (engines: ABI to file) in place of
// that ABI's engine library in the release AAR of the Gradle build template
// installed in buildDir (the project's android/build). A Gradle export
// ignores custom_template: the libraries the Gradle project links are the
// ones in this archive, and it packs only the ABIs the preset turns on.
func SetGradleEngine(buildDir string, engines map[string]string, engineName string) error {
	aar := filepath.Join(buildDir, filepath.FromSlash(GradleEngineAAR))
	tmp := aar + ".gdslim"
	replace := map[string]string{}
	for abi, engine := range engines {
		replace["jni/"+abi+"/"+engineName] = engine
	}
	if err := rewriteZip(aar, tmp, replace, nil); err != nil {
		return fmt.Errorf("putting the engine into the Gradle build template: %w", err)
	}
	return os.Rename(tmp, aar)
}

// APK is what gdslim reads back from an exported APK.
type APK struct {
	// Engine is the engine library's entry, as its part of the APK's
	// sizes: Raw is the bytes it takes in the APK. Of an entry the APK
	// stores as it is, as a Gradle export does, Gzip and Brotli are the
	// library compressed on its own. Of an entry the APK holds deflated,
	// as the prebuilt template does, they are Raw: compressing the APK
	// gains nothing on it.
	Engine File `json:"engine"`
	// EngineSize and EngineSHA256 are of the library as the APK holds it.
	// A Gradle export strips the library again, so it can differ from the
	// one built by a few hundred bytes.
	EngineSize   int64  `json:"engine_size"`
	EngineSHA256 string `json:"engine_sha256"`
	// Libraries are the other native libraries of the ABI, such as
	// libc++_shared.so and a GDExtension's.
	Libraries []string `json:"libraries"`
}

// InspectAPK reads the engine library of abi and the names of the other
// native libraries from an exported APK, or from an Android App Bundle
// (format FormatAAB), whose base module holds them under base/lib/ and
// deflated. It fails if the file has no engine library for the ABI.
func InspectAPK(ctx context.Context, apk, format, abi, engineName, brotli, cacheDir string) (APK, error) {
	r, err := zip.OpenReader(apk)
	if err != nil {
		return APK{}, fmt.Errorf("%s: %w", apk, err)
	}
	defer func() { _ = r.Close() }()
	lib := "lib/" + abi + "/"
	if format == FormatAAB {
		lib = "base/" + lib
	}
	var info APK
	found := false
	for _, f := range r.File {
		rest, ok := strings.CutPrefix(f.Name, lib)
		if !ok || rest == "" || strings.Contains(rest, "/") || !f.Mode().IsRegular() {
			continue
		}
		if rest != engineName {
			if strings.HasSuffix(rest, ".so") {
				info.Libraries = append(info.Libraries, rest)
			}
			continue
		}
		found = true
		rc, err := f.Open()
		if err != nil {
			return APK{}, err
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return APK{}, fmt.Errorf("%s: %s: %w", apk, f.Name, err)
		}
		sum := sha256.Sum256(data)
		id := hex.EncodeToString(sum[:])
		info.EngineSize, info.EngineSHA256 = int64(len(data)), id
		info.Engine = File{Name: f.Name, Raw: int64(f.CompressedSize64)}
		if f.Method != zip.Store {
			info.Engine.Gzip = info.Engine.Raw
			if brotli != "" {
				info.Engine.Brotli = info.Engine.Raw
			}
			continue
		}
		if info.Engine.Gzip, err = cached(cacheDir, "gzip-"+id, func() (int64, error) { return gzipSize(data) }); err != nil {
			return APK{}, err
		}
		if brotli != "" {
			if info.Engine.Brotli, err = cached(cacheDir, "brotli-"+id, func() (int64, error) { return brotliBytes(ctx, brotli, data) }); err != nil {
				return APK{}, err
			}
		}
	}
	if !found {
		return APK{}, fmt.Errorf("%s holds no %s%s: the export has no engine for %s", apk, lib, engineName, abi)
	}
	slices.Sort(info.Libraries)
	return info, nil
}

// brotliBytes is brotliSize for bytes in memory, over the tool's standard
// input.
func brotliBytes(ctx context.Context, brotli string, data []byte) (int64, error) {
	var n counter
	cmd := exec.CommandContext(ctx, brotli, "-q", "11", "-c")
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout = &n
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("%s -q 11: %w", brotli, err)
	}
	return int64(n), nil
}

// InstallGradleTemplate unpacks Godot's Gradle build template (the official
// android_source.zip) into the project's android/build folder, replacing
// what is there, and records the editor's version beside it, as the
// editor's "Install Android Build Template" does. version is the template
// folder's name, such as 4.8.stable.
func InstallGradleTemplate(sourceZip, project, version string) error {
	r, err := zip.OpenReader(sourceZip)
	if err != nil {
		return fmt.Errorf("%s: %w", sourceZip, err)
	}
	defer func() { _ = r.Close() }()
	type entry struct {
		file *zip.File
		name string
		dir  bool
	}
	entries := make([]entry, 0, len(r.File))
	seen := map[string]bool{}
	// kinds tracks whether each path (case-folded) is a folder, so duplicate
	// entries and file-vs-folder conflicts fail before removing android/build.
	kinds := map[string]bool{}
	for _, f := range r.File {
		name, err := gradleEntryName(f.Name)
		if err != nil {
			return fmt.Errorf("%s: %w", sourceZip, err)
		}
		mode := f.Mode()
		dir := mode.IsDir() || strings.HasSuffix(f.Name, "/") || strings.HasSuffix(f.Name, `\`)
		switch {
		case mode&fs.ModeSymlink != 0:
			return fmt.Errorf("%s: the entry %q is a symbolic link", sourceZip, f.Name)
		case mode.Type() != 0 && mode.Type() != fs.ModeDir:
			return fmt.Errorf("%s: the entry %q is not a regular file (%v)", sourceZip, f.Name, mode.Type())
		}
		if name == "." {
			if !dir {
				return fmt.Errorf("%s: the entry %q leaves the archive's folder", sourceZip, f.Name)
			}
			continue
		}
		for p := name; p != "."; p = path.Dir(p) {
			isDir, k := dir || p != name, strings.ToLower(p)
			was, ok := kinds[k]
			if ok && was != isDir {
				return fmt.Errorf("%s: %q is both a file and a folder", sourceZip, p)
			}
			if kinds[k] = isDir; ok && p != name {
				break
			}
		}
		key := strings.ToLower(name)
		if seen[key] {
			return fmt.Errorf("%s: the entry %q appears twice", sourceZip, f.Name)
		}
		seen[key] = true
		entries = append(entries, entry{file: f, name: name, dir: dir})
	}
	android := filepath.Join(project, "android")
	build := filepath.Join(android, "build")
	if err := os.RemoveAll(build); err != nil {
		return err
	}
	if err := os.MkdirAll(build, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(build)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, e := range entries {
		local := filepath.FromSlash(e.name)
		if e.dir {
			if err := root.MkdirAll(local, 0o755); err != nil {
				return err
			}
			continue
		}
		if parent := filepath.Dir(local); parent != "." {
			if err := root.MkdirAll(parent, 0o755); err != nil {
				return err
			}
		}
		mode := os.FileMode(0o644)
		if e.file.Mode()&0o111 != 0 || path.Base(e.name) == "gradlew" {
			mode = 0o755
		}
		if err := extract(root, e.file, local, mode); err != nil {
			return fmt.Errorf("%s: %s: %w", sourceZip, e.file.Name, err)
		}
	}
	// The editor keeps its file system out of the Gradle project, and
	// checks the template's version before a Gradle export.
	if err := os.WriteFile(filepath.Join(build, ".gdignore"), nil, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(android, ".build_version"), []byte(version+"\n"), 0o644)
}

func gradleEntryName(name string) (string, error) {
	n := strings.ReplaceAll(name, `\`, "/")
	if n == "" || strings.ContainsRune(n, 0) || strings.HasPrefix(n, "/") {
		return "", fmt.Errorf("the entry %q leaves the archive's folder", name)
	}
	n = path.Clean(n)
	if n == "." {
		return n, nil
	}
	if !fs.ValidPath(n) || !filepath.IsLocal(filepath.FromSlash(n)) {
		return "", fmt.Errorf("the entry %q leaves the archive's folder", name)
	}
	return n, nil
}

func extract(root *os.Root, f *zip.File, target string, mode os.FileMode) error {
	in, err := f.Open()
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := root.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// ErrNoAndroidPreset is ProjectAndroidPreset's error for a project without
// an Android preset.
var ErrNoAndroidPreset = errors.New("the project has no Android export preset: add one in the editor (Project > Export), since an Android export needs the project's own application id, icons and permissions")
