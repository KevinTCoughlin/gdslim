package serve

import (
	"archive/zip"
	"compress/flate"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Limits bounds what an uploaded archive may hold once extracted.
type Limits struct {
	// Files is the most entries, folders included, whether the archive
	// lists them or only names files in them.
	Files int
	// Bytes is the most bytes of all files together.
	Bytes int64
	// File is the most bytes of one file.
	File int64
}

// DefaultLimits are serve's limits unless its flags say otherwise.
var DefaultLimits = Limits{Files: 100_000, Bytes: 4 << 30, File: 2 << 30}

// errUnsafe marks an archive refused for what it holds, not for an I/O
// error: the submitter's fault, so the server answers 400.
var errUnsafe = errors.New("archive refused")

func unsafeArchive(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errUnsafe, fmt.Sprintf(format, a...))
}

// ExtractZip extracts the zip archive src into the folder dst, which it
// creates. It refuses, before writing anything, an archive with an entry
// whose name leaves dst (absolute, a drive or "..", the zip-slip attack),
// a symbolic link or other special file, two entries of the same name, or
// more entries or declared bytes than l allows; and it stops at l while
// writing, whatever the entries declare, so a zip bomb fills no disk.
// Files are written through an os.Root at dst, so nothing, a symbolic link
// already there included, can make a write land outside it. The archive's
// directory is counted before archive/zip reads it (checkZipDirectory), so
// reading it takes memory in proportion to l.Files, not to the archive.
func ExtractZip(src, dst string, l Limits) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if err := checkZipDirectory(f, fi.Size(), l.Files); err != nil {
		return err
	}
	zr, err := zip.NewReader(f, fi.Size())
	if err != nil {
		return unsafeArchive("not a zip archive: %v", err)
	}
	return extractZip(zr, dst, l)
}

type zipEntry struct {
	f    *zip.File
	name string
	dir  bool
}

func extractZip(zr *zip.Reader, dst string, l Limits) error {
	if len(zr.File) > l.Files {
		return unsafeArchive("%d entries, more than the %d allowed", len(zr.File), l.Files)
	}
	var entries []zipEntry
	seen := map[string]bool{}
	// paths are the files and folders extracting makes: the entries, and
	// the folders their names imply, which are made too. They count
	// toward l.Files, or one entry named a/a/a/... would make thousands.
	paths := map[string]bool{}
	// kinds says, for each path in paths, case-folded, whether it is a
	// folder.
	kinds := map[string]bool{}
	var declared uint64
	for _, f := range zr.File {
		name, err := entryName(f.Name)
		if err != nil {
			return err
		}
		mode := f.Mode()
		dir := mode.IsDir() || strings.HasSuffix(f.Name, "/") || strings.HasSuffix(f.Name, `\`)
		switch {
		case mode&fs.ModeSymlink != 0:
			return unsafeArchive("%q is a symbolic link", f.Name)
		case mode.Type() != 0 && mode.Type() != fs.ModeDir:
			return unsafeArchive("%q is not a regular file (%v)", f.Name, mode.Type())
		}
		if name == "." {
			if !dir {
				return unsafeArchive("entry %q leaves the archive's folder", f.Name)
			}
			continue
		}
		for p := name; p != "." && !paths[p]; p = path.Dir(p) {
			if paths[p] = true; len(paths) > l.Files {
				return unsafeArchive("more than the %d entries allowed, counting the folders their names make", l.Files)
			}
		}
		// A file whose path another entry's name makes a folder (a, and
		// a/b) can't be extracted: refused here, as the archive's fault,
		// not halfway through writing it. Case-folded, as seen is.
		for p := name; p != "."; p = path.Dir(p) {
			isDir, k := dir || p != name, strings.ToLower(p)
			was, ok := kinds[k]
			if ok && was != isDir {
				return unsafeArchive("%q is both a file and a folder", p)
			}
			if kinds[k] = isDir; ok && p != name {
				break // its folders are recorded already
			}
		}
		key := strings.ToLower(name)
		if seen[key] {
			// Two entries for one path (or two that differ only in case,
			// one path on some systems): which wins would be up to the
			// order, so neither does.
			return unsafeArchive("%q appears twice", f.Name)
		}
		seen[key] = true
		if !dir {
			if f.UncompressedSize64 > uint64(l.File) {
				return unsafeArchive("%q is %d bytes, more than the %d allowed for one file", f.Name, f.UncompressedSize64, l.File)
			}
			if declared += f.UncompressedSize64; declared > uint64(l.Bytes) {
				return unsafeArchive("more than the %d bytes allowed in all", l.Bytes)
			}
		}
		entries = append(entries, zipEntry{f: f, name: name, dir: dir})
	}

	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	var written int64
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
		n, err := extractFile(root, local, e.f, min(l.File, l.Bytes-written))
		written += n
		if err != nil {
			return err
		}
	}
	return nil
}

// extractFile writes one entry, refusing it past limit bytes. O_EXCL: an
// entry never writes over another, or through a link.
func extractFile(root *os.Root, name string, f *zip.File, limit int64) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, unsafeArchive("%q: %v", f.Name, err)
	}
	defer func() { _ = rc.Close() }()
	out, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(rc, limit+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	switch {
	case n > limit:
		return n, unsafeArchive("%q holds more than it declares, past the size limit", f.Name)
	case errors.Is(err, zip.ErrChecksum), errors.Is(err, zip.ErrFormat), errors.Is(err, zip.ErrAlgorithm),
		// Reading the entry, never writing it: fewer bytes than it
		// declares, or a deflate stream that isn't one.
		errors.Is(err, io.ErrUnexpectedEOF), errors.As(err, new(flate.CorruptInputError)):
		return n, unsafeArchive("%q: %v", f.Name, err)
	case err != nil:
		return n, err
	}
	return n, nil
}

// maxEntryName is the longest entry name taken: PATH_MAX on Linux, so no
// project file has a longer one, and checking the folders a name makes
// stays cheap.
const maxEntryName = 4096

// entryName returns an entry's path within the archive, slash-separated
// and clean ("." for the root), or refuses a name that could leave it.
func entryName(name string) (string, error) {
	// Some Windows tools write backslashes; they mean folders there.
	n := strings.ReplaceAll(name, `\`, "/")
	if n == "" || strings.ContainsRune(n, 0) || strings.HasPrefix(n, "/") {
		return "", unsafeArchive("entry %q has an absolute or empty path", name)
	}
	n = path.Clean(n)
	if n == "." {
		return n, nil
	}
	if len(n) > maxEntryName {
		return "", unsafeArchive("entry %.64q... has a name longer than %d bytes", n, maxEntryName)
	}
	// fs.ValidPath refuses ".." anywhere; IsLocal also refuses a Windows
	// drive or reserved name, such as C: or NUL, on Windows.
	if !fs.ValidPath(n) || !filepath.IsLocal(filepath.FromSlash(n)) {
		return "", unsafeArchive("entry %q leaves the archive's folder", name)
	}
	return n, nil
}

// projectRoot returns the Godot project's folder in an extracted archive:
// the archive's root if it holds project.godot, or its one top folder (a
// folder zipped whole), leaving out what macOS adds.
func projectRoot(dir string) (string, error) {
	if isFile(filepath.Join(dir, "project.godot")) {
		return dir, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var top []string
	for _, e := range entries {
		if e.Name() == "__MACOSX" || e.Name() == ".DS_Store" {
			continue
		}
		top = append(top, e.Name())
	}
	if len(top) == 1 && isFile(filepath.Join(dir, top[0], "project.godot")) {
		return filepath.Join(dir, top[0]), nil
	}
	return "", unsafeArchive("no project.godot at the archive's root or in its one top folder, so not a Godot project")
}

// isFile reports whether p is a regular file, not following a final link.
func isFile(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular()
}
