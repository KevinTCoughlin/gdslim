package analyze

import (
	"bytes"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Unread are the files of a project that neither the editor nor an export
// reads, so a copy made to import and export can leave them out
// (ProjectUnread).
type Unread struct {
	// Files are the files left out, as slash-separated paths from the
	// project root.
	Files map[string]bool
	// Bytes is their size together.
	Bytes int64
	// Folders are the folders they are in, outermost only, each with a
	// trailing slash and why its files are not read.
	Folders []UnreadFolder

	// sparse are the folders with files left out: a copy makes one only
	// for a file it keeps.
	sparse map[string]bool
}

// UnreadFolder is a folder whose files a copy leaves out, and why.
type UnreadFolder struct {
	Path  string `json:"path"`
	Why   string `json:"why"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

// Sparse reports whether dir is a folder a copy makes only for the files
// it keeps there: one the editor does not scan, or a build tool's cache.
func (u *Unread) Sparse(dir string) bool { return u != nil && u.sparse[dir] }

// LeftOut reports whether a copy leaves out the file at p.
func (u *Unread) LeftOut(p string) bool { return u != nil && u.Files[p] }

// folderKind is how the editor treats a folder.
type folderKind int

const (
	scanned folderKind = iota // the editor lists its files
	whole                     // read by path, all of it: .godot, android
	ignored                   // the editor never enters it
	cache                     // scanned, but a build tool's cache
)

// cacheTag is how a CACHEDIR.TAG file starts (the Cache Directory Tagging
// Specification); cargo writes one in the target folder it creates.
const cacheTag = "Signature: 8a477f597d28d172789f06886806bc55"

// compilerOutput are the extensions (lowercase, no dot) of what a compiler
// and a linker write: object files, static and shared libraries, Rust
// libraries and metadata, dependency lists and debug information; and ""
// for a file with no extension, as an executable has. No resource loader
// or importer of the engine takes one, and none is a text file to the
// editor (docks/filesystem/textfile_extensions), so the editor's file
// system lists no such file (EditorFileSystem::_process_file_system) and an
// export of all resources packs none. Not in the list although cargo writes
// them: .bin (a glTF's buffer is one, read by the importer of the .gltf
// beside it) and .json, .txt and .rs, which the editor or a plugin's script
// language may list.
var compilerOutput = map[string]bool{
	"": true, "o": true, "a": true, "so": true, "dylib": true, "dll": true, "lib": true, "exp": true,
	"rlib": true, "rmeta": true, "d": true, "pdb": true, "dwo": true, "dwp": true, "timestamp": true, "lock": true,
}

// namedPath finds the res:// paths in a script or a settings file.
var namedPath = regexp.MustCompile(`res://[^\s"'<>|*?,;()\[\]{}\\]+`)

// namingFile reports whether p is a file whose res:// paths keep a file: the project's
// settings and presets, and what runs in the editor during an export
// (GDExtensions, scripts, plugin settings).
func namingFile(p string) bool {
	switch strings.ToLower(suffix(p)) {
	case ".godot", ".cfg", ".gdextension", ".gd", ".cs":
		return true
	}
	return false
}

// namingLimit is the largest file read for the paths it names.
const namingLimit = 8 << 20

// ProjectUnread finds the files a copy of the project can leave out
// without changing what the editor imports or exports from it. A file is
// left out only if it is in one of these folders:
//
//   - a folder the editor never enters: one that holds a .gdignore file or
//     another project.godot, or a hidden one (its name starts with a dot).
//     The file system scan skips them (EditorFileSystem::_scan_new_dir,
//     _should_skip_directory) and so do an export preset's include and
//     exclude filters (EditorExportPlatform::_edit_files_with_filter), so
//     no file in one is imported or packed. The marker files themselves
//     are kept, so the folder stays ignored in the copy.
//   - a build tool's cache: a folder that holds a CACHEDIR.TAG file with
//     the standard signature, or cargo's .rustc_info.json (cargo writes it
//     in every target folder, whatever the folder's name). The editor does
//     scan it, so only compiler output is left out (compilerOutput), and
//     not what a preset's include_filter matches, which packs any file.
//
// and nothing names it. A file is named, and kept, if a .gdextension file
// lists it as a library or a dependency for any target, or if its res://
// path, or that of a folder above it, is written in project.godot,
// export_presets.cfg, another .cfg file, a .gdextension file or a script
// (.gd, .cs) outside those folders: an editor plugin or an export plugin
// reads files by path. A path a script puts together at run time from
// parts is not seen; -copy-all is for that.
//
// Never left out: the project data folder (.godot), which holds the
// import, and the android folder at the root, where the editor reads
// Android plugins and the Gradle project by path.
func ProjectUnread(project fs.FS) (*Unread, error) {
	dataDir := projectDataDir(project)
	u := &Unread{Files: map[string]bool{}, sparse: map[string]bool{}}
	named := map[string]bool{}
	var include Excludes
	if data, err := fs.ReadFile(project, "export_presets.cfg"); err == nil {
		values, err := ParseConfig(data)
		if err != nil {
			// The editor loads no preset of a file it cannot parse; what an
			// export of it reads is anyone's guess. Leave nothing out.
			return u, nil
		}
		for k, v := range values {
			if strings.HasSuffix(k, "/include_filter") {
				if s, ok := ConfigString(v); ok {
					include = append(include, SplitFilter(s)...)
				}
			}
		}
	}

	type candidate struct {
		path string
		size int64
		root string
	}
	var candidates []candidate
	kinds := map[string]folderKind{".": scanned}
	roots := map[string]string{} // folder -> the outermost folder it is left out with
	why := map[string]string{}
	err := fs.WalkDir(project, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		dir := path.Dir(p)
		parent := kinds[dir]
		if d.IsDir() && d.Name() == ".git" {
			return fs.SkipDir // no copy holds it (export.CopyProject)
		}
		if d.IsDir() {
			kind, reason := parent, ""
			switch {
			case parent == whole || parent == ignored:
			case p == dataDir || p == "android":
				kind = whole
			case strings.HasPrefix(d.Name(), "."):
				kind, reason = ignored, "a hidden folder, which the editor does not enter"
			case hasFile(project, p, ".gdignore"):
				kind, reason = ignored, "it holds a .gdignore file, so the editor does not enter it"
			case hasFile(project, p, "project.godot"):
				kind, reason = ignored, "it holds another project, so the editor does not enter it"
			case parent == cache:
			case isCacheDir(project, p):
				kind, reason = cache, "a build tool's cache (CACHEDIR.TAG or cargo's .rustc_info.json): compiler output the editor does not list"
			}
			kinds[p] = kind
			if kind == ignored || kind == cache {
				u.sparse[p] = true
				root := roots[dir]
				if parent == scanned || parent == whole || root == "" {
					root = p
					why[p] = reason
				}
				roots[p] = root
			}
			return nil
		}
		switch parent {
		case scanned:
			if d.Type().IsRegular() && namingFile(p) {
				addNamed(project, p, named)
			}
		case ignored:
			// The marker keeps the folder ignored in the copy.
			if d.Name() == ".gdignore" || d.Name() == "project.godot" {
				return nil
			}
			candidates = append(candidates, candidate{p, fileSize(d), roots[dir]})
		case cache:
			ext := strings.ToLower(strings.TrimPrefix(suffix(p), "."))
			if compilerOutput[ext] && !include.Match(p) && !strings.HasPrefix(d.Name(), ".") {
				candidates = append(candidates, candidate{p, fileSize(d), roots[dir]})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	isNamed := func(p string) bool {
		for q := p; q != "."; q = path.Dir(q) {
			if named[q] {
				return true
			}
		}
		return false
	}
	folders := map[string]*UnreadFolder{}
	for _, c := range candidates {
		if isNamed(c.path) {
			continue
		}
		u.Files[c.path] = true
		u.Bytes += c.size
		f := folders[c.root]
		if f == nil {
			f = &UnreadFolder{Path: c.root + "/", Why: why[c.root]}
			folders[c.root] = f
		}
		f.Files++
		f.Bytes += c.size
	}
	for _, f := range folders {
		u.Folders = append(u.Folders, *f)
	}
	slices.SortFunc(u.Folders, func(a, b UnreadFolder) int { return strings.Compare(a.Path, b.Path) })
	return u, nil
}

func fileSize(d fs.DirEntry) int64 {
	if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
		return info.Size()
	}
	return 0
}

// isCacheDir reports whether a build tool marks dir as its cache.
func isCacheDir(project fs.FS, dir string) bool {
	if hasFile(project, dir, ".rustc_info.json") {
		return true
	}
	f, err := project.Open(dir + "/CACHEDIR.TAG")
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, len(cacheTag))
	n, _ := f.Read(head)
	return string(head[:n]) == cacheTag
}

// addNamed adds the project paths the file at p names to named: each
// res:// path in it and, of a .gdextension file, each library and
// dependency, which may be relative to the file.
func addNamed(project fs.FS, p string, named map[string]bool) {
	if info, err := fs.Stat(project, p); err != nil || info.Size() > namingLimit {
		return
	}
	data, err := fs.ReadFile(project, p)
	if err != nil {
		return
	}
	for _, m := range namedPath.FindAll(data, -1) {
		if q := path.Clean(string(bytes.TrimPrefix(m, []byte("res://")))); q != "." && fs.ValidPath(q) {
			named[q] = true
		}
	}
	if strings.ToLower(suffix(p)) != ".gdextension" {
		return
	}
	values, err := ParseConfig(data)
	if err != nil {
		return
	}
	for k, v := range values {
		var libs []string
		switch {
		case strings.HasPrefix(k, "libraries/"):
			if s, ok := ConfigString(v); ok {
				libs = []string{s}
			}
		case strings.HasPrefix(k, "dependencies/"):
			libs = dependencyPaths(v)
		}
		for _, lib := range libs {
			if q, err := extensionPath(p, lib); err == nil && q != "." {
				named[q] = true
			}
		}
	}
}
