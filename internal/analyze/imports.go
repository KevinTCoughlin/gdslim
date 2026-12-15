package analyze

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/kevintcoughlin/gdslim/internal/godotdata"
)

// Unimported is a file the editor would import, or import again, before it
// exports the project, and why.
type Unimported struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

// StaleImports returns, in path order, the files of a project (as the editor
// reads it; see walkProject) that a Godot version's editor would import
// before an export, because their imported files are missing or out of date.
// Their classes may be named only in what that import writes, so a profile
// made without it can miss them.
func StaleImports(project fs.FS, version string, excluded []*regexp.Regexp) ([]Unimported, error) {
	data, err := godotdata.ImportExtensions(version)
	if err != nil {
		return nil, err
	}
	var exts []string
	if err := json.Unmarshal(data, &exts); err != nil {
		return nil, fmt.Errorf("import extensions for Godot %s: %w", version, err)
	}
	importable := map[string]bool{}
	for _, e := range exts {
		importable["."+e] = true
	}
	return staleImports(project, importable, excluded)
}

// staleImports checks each file with an importable extension (".png") as
// the editor does before it trusts an import
// (EditorFileSystem::_test_for_reimport in Godot 4.8):
//
//   - it has a .import file, with a uid (older Godots wrote none);
//   - the files its path and files settings name exist;
//   - the import record (<data dir>/imported/<name>-<md5 of its res:// path>.md5)
//     exists, names the file's own path as the source, and holds the md5 of
//     the file's contents, and of its imported files' (dest_md5).
//
// A file imported with the keep or skip importer, or whose last import
// failed (valid=false), is never imported again. Modification times are not
// compared: a copy or a fresh clone changes them, and the editor itself
// trusts the md5 sums. What the editor checks in its importers (their
// version and settings) is left out. Hidden files are skipped: the editor
// does not import them on Linux or macOS.
func staleImports(project fs.FS, importable map[string]bool, excluded []*regexp.Regexp) ([]Unimported, error) {
	dataDir := projectDataDir(project)
	var stale []Unimported
	err := walkProject(project, dataDir, excluded, func(p string) error {
		if !importable[strings.ToLower(suffix(p))] || strings.HasPrefix(path.Base(p), ".") {
			return nil
		}
		why, err := importProblem(project, dataDir, p)
		if why != "" {
			stale = append(stale, Unimported{p, why})
		}
		return err
	})
	return stale, err
}

// importProblem returns why the editor would import p, or "".
func importProblem(project fs.FS, dataDir, p string) (string, error) {
	data, err := fs.ReadFile(project, p+".import")
	if errors.Is(err, fs.ErrNotExist) {
		return "never imported: no .import file", nil
	}
	if err != nil {
		return "", err
	}
	values := ConfigValues(data)
	setting := func(name string) (string, bool) {
		for _, section := range []string{"remap/", "deps/"} {
			if v, ok := values[section+name]; ok {
				return v, true
			}
		}
		return "", false
	}
	if v, _ := setting("valid"); settingValue(v) == false {
		return "", nil // the last import failed; the editor doesn't retry
	}
	if v, _ := setting("importer"); settingValue(v) == "keep" || settingValue(v) == "skip" {
		return "", nil
	}
	if _, ok := setting("uid"); !ok {
		return "its .import file has no uid (an older Godot wrote it)", nil
	}
	var outputs []string
	for name, value := range values {
		section, key, _ := strings.Cut(name, "/")
		if (section == "remap" || section == "deps") && (strings.HasPrefix(key, "path") || key == "files") {
			outputs = append(outputs, resPaths(value)...)
		}
	}
	for _, out := range outputs {
		if exists, err := isFile(project, out); err != nil || !exists {
			return "its imported file res://" + out + " is missing", err
		}
	}
	res := "res://" + p
	sum := md5.Sum([]byte(res))
	record, err := fs.ReadFile(project, dataDir+"/imported/"+path.Base(p)+"-"+hex.EncodeToString(sum[:])+".md5")
	if errors.Is(err, fs.ErrNotExist) {
		return "not imported here: no import record", nil
	}
	if err != nil {
		return "", err
	}
	sums := ConfigValues(record)
	if v, ok := setting("source_file"); ok {
		if source, _ := settingValue(v).(string); source != "" && source != res {
			return "moved since its import, from " + source, nil
		}
	}
	sourceMD5, _ := settingValue(sums["source_md5"]).(string)
	source, err := fs.ReadFile(project, p)
	if err != nil {
		return "", err
	}
	if sum := md5.Sum(source); sourceMD5 != hex.EncodeToString(sum[:]) {
		return "changed since its import", nil
	}
	destMD5, _ := settingValue(sums["dest_md5"]).(string)
	v, _ := setting("dest_files")
	if dests := resPaths(v); len(dests) > 0 && destMD5 != "" {
		h := md5.New()
		for _, d := range dests {
			data, err := fs.ReadFile(project, d)
			if errors.Is(err, fs.ErrNotExist) {
				continue // Godot skips it too
			}
			if err != nil {
				return "", err
			}
			h.Write(data)
		}
		if hex.EncodeToString(h.Sum(nil)) != destMD5 {
			return "its imported files changed since its import", nil
		}
	}
	return "", nil
}

// resPaths returns the res:// paths in a setting's value, a string or an
// array of them, as project paths. Others are left out.
func resPaths(value string) []string {
	var found []string
	for i := 0; i < len(value); {
		switch value[i] {
		case ';':
			i = skipComment(value, i)
			continue
		case '"':
			s, end, ok := unquote(value, i)
			if !ok {
				return found
			}
			i = end
			if rest, ok := strings.CutPrefix(s, "res://"); ok {
				if p := path.Clean(rest); fs.ValidPath(p) && p != "." {
					found = append(found, p)
				}
			}
			continue
		}
		i++
	}
	return found
}

// isFile reports whether p is a file in project.
func isFile(project fs.FS, p string) (bool, error) {
	info, err := fs.Stat(project, p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !info.IsDir(), nil
}

// HasImports reports whether the project data folder holds imported files:
// the editor has imported the project at least once.
func HasImports(project fs.FS) bool {
	info, err := fs.Stat(project, projectDataDir(project)+"/imported")
	return err == nil && info.IsDir()
}
