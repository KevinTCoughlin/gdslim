package serve

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"errors"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// entry is one zip entry to write: a file, a folder (name ending in "/")
// or, with link set, a symbolic link.
type entry struct {
	name, body string
	link       bool
	mode       fs.FileMode
}

func makeZip(t testing.TB, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.link {
			h.SetMode(fs.ModeSymlink | 0o777)
		} else if e.mode != 0 {
			h.SetMode(e.mode)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if e.body != "" {
			if _, err := w.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func extractBytes(t testing.TB, data []byte, dst string, l Limits) error {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return extractZip(zr, dst, l)
}

var testLimits = Limits{Files: 20, Bytes: 1 << 16, File: 1 << 15}

func TestExtractZip(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "out")
	data := makeZip(t,
		entry{name: "./"},
		entry{name: "game/"},
		entry{name: "game/project.godot", body: "config_version=5\n"},
		entry{name: `game\scenes\main.tscn`, body: "[gd_scene]\n"},
		entry{name: "game/./icon.svg", body: "<svg/>"},
	)
	if err := extractBytes(t, data, dst, testLimits); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"game/project.godot": "config_version=5\n", "game/scenes/main.tscn": "[gd_scene]\n", "game/icon.svg": "<svg/>",
	} {
		got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Errorf("%s: %q, %v; want %q", name, got, err, want)
		}
	}
	root, err := projectRoot(dst)
	if err != nil || root != filepath.Join(dst, "game") {
		t.Errorf("projectRoot = %q, %v; want the game folder", root, err)
	}
}

func TestExtractZipBackslashDir(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "out")
	data := makeZip(t,
		entry{name: `game\`},
		entry{name: `game\empty\`},
		entry{name: `game\project.godot`, body: "config_version=5\n"},
		entry{name: `game\scenes\`},
		entry{name: `game\scenes\main.tscn`, body: "[gd_scene]\n"},
	)
	if err := extractBytes(t, data, dst, testLimits); err != nil {
		t.Fatalf("extractZip failed on backslash directory entries: %v", err)
	}
	for _, dir := range []string{"game", "game/empty", "game/scenes"} {
		fi, err := os.Lstat(filepath.Join(dst, filepath.FromSlash(dir)))
		if err != nil || !fi.IsDir() {
			t.Errorf("%s: fi=%v, err=%v; want directory", dir, fi, err)
		}
	}
	for name, want := range map[string]string{
		"game/project.godot":    "config_version=5\n",
		"game/scenes/main.tscn": "[gd_scene]\n",
	} {
		got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Errorf("%s: %q, %v; want %q", name, got, err, want)
		}
	}
	root, err := projectRoot(dst)
	if err != nil || root != filepath.Join(dst, "game") {
		t.Errorf("projectRoot = %q, %v; want the game folder", root, err)
	}
}

func TestExtractZipRefuses(t *testing.T) {
	big := strings.Repeat("x", int(testLimits.File)+1)
	many := make([]entry, testLimits.Files+1)
	for i := range many {
		many[i] = entry{name: strings.Repeat("a", i+1)}
	}
	half := strings.Repeat("y", int(testLimits.File)-1)
	tests := []struct {
		name    string
		entries []entry
	}{
		{"parent", []entry{{name: "../evil", body: "x"}}},
		{"parent inside", []entry{{name: "a/../../evil", body: "x"}}},
		{"parent backslash", []entry{{name: `..\evil`, body: "x"}}},
		{"absolute", []entry{{name: "/etc/evil", body: "x"}}},
		{"absolute backslash", []entry{{name: `\evil`, body: "x"}}},
		{"empty name", []entry{{name: "", body: "x"}}},
		{"nul", []entry{{name: "a\x00b", body: "x"}}},
		{"symlink", []entry{{name: "link", body: "/etc/passwd", link: true}}},
		{"symlink then through it", []entry{{name: "link", body: "..", link: true}, {name: "link/evil", body: "x"}}},
		{"duplicate", []entry{{name: "a", body: "1"}, {name: "a", body: "2"}}},
		{"duplicate case", []entry{{name: "A", body: "1"}, {name: "a", body: "2"}}},
		{"duplicate cleaned", []entry{{name: "a", body: "1"}, {name: "x/../a", body: "2"}}},
		{"root file", []entry{{name: ".", body: "x"}}},
		{"root symlink", []entry{{name: ".", body: "/etc/passwd", link: true}}},
		{"root slash symlink", []entry{{name: "./", link: true}}},
		{"root slash fifo", []entry{{name: "./", mode: fs.ModeNamedPipe | 0o644}}},
		{"dir slash fifo", []entry{{name: "pipe/", mode: fs.ModeNamedPipe | 0o644}}},
		{"dir backslash socket", []entry{{name: `sock\`, mode: fs.ModeSocket | 0o755}}},
		{"cleaned root file", []entry{{name: "a/..", body: "x"}}},
		{"file too big", []entry{{name: "big", body: big}}},
		{"all too big", []entry{{name: "a", body: half}, {name: "b", body: half}, {name: "c", body: half}}},
		{"too many", many},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			dst := filepath.Join(parent, "out")
			err := extractBytes(t, makeZip(t, tc.entries...), dst, testLimits)
			if !errors.Is(err, errUnsafe) {
				t.Fatalf("err = %v, want the archive refused", err)
			}
			// Refused before writing anything, and nothing outside dst.
			names, _ := os.ReadDir(parent)
			if len(names) != 0 {
				t.Errorf("wrote %v", names)
			}
		})
	}
}

// A zip bomb: an entry that declares a few bytes and inflates to many.
func TestExtractZipLyingSize(t *testing.T) {
	body := bytes.Repeat([]byte{0}, 1<<20)
	var deflated bytes.Buffer
	fw, _ := flate.NewWriter(&deflated, flate.BestCompression)
	_, _ = fw.Write(body)
	_ = fw.Close()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateRaw(&zip.FileHeader{
		Name: "bomb", Method: zip.Deflate, CRC32: crc32.ChecksumIEEE(body),
		CompressedSize64: uint64(deflated.Len()), UncompressedSize64: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(deflated.Bytes())
	_ = zw.Close()
	dst := filepath.Join(t.TempDir(), "out")
	if err := extractBytes(t, buf.Bytes(), dst, testLimits); !errors.Is(err, errUnsafe) {
		t.Fatalf("err = %v, want the archive refused", err)
	}
	if fi, err := os.Stat(filepath.Join(dst, "bomb")); err == nil && fi.Size() > testLimits.File+1 {
		t.Errorf("wrote %d bytes, past the limit", fi.Size())
	}
}

// A link already in the destination doesn't let an entry out of it.
func TestExtractZipExistingLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	parent := t.TempDir()
	outside := filepath.Join(parent, "outside")
	dst := filepath.Join(parent, "out")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dst, "link")); err != nil {
		t.Fatal(err)
	}
	err := extractBytes(t, makeZip(t, entry{name: "link/evil", body: "x"}), dst, testLimits)
	if err == nil {
		t.Fatal("extracted through a link to outside")
	}
	if _, err := os.Stat(filepath.Join(outside, "evil")); err == nil {
		t.Error("wrote outside the destination")
	}
}

func TestProjectRoot(t *testing.T) {
	write := func(dir string, files ...string) {
		for _, f := range files {
			p := filepath.Join(dir, filepath.FromSlash(f))
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.WriteFile(p, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	tests := []struct {
		files []string
		want  string // "" for refused
	}{
		{[]string{"project.godot", "a/b"}, "."},
		{[]string{"g/project.godot", "__MACOSX/g/._project.godot"}, "g"},
		{[]string{"g/project.godot", "h/project.godot"}, ""},
		{[]string{"g/h/project.godot"}, ""},
		{[]string{"readme"}, ""},
	}
	for _, tc := range tests {
		dir := t.TempDir()
		write(dir, tc.files...)
		got, err := projectRoot(dir)
		switch {
		case tc.want == "" && err == nil:
			t.Errorf("%v: found %s, want refused", tc.files, got)
		case tc.want != "" && (err != nil || got != filepath.Join(dir, tc.want)):
			t.Errorf("%v: %q, %v; want %s", tc.files, got, err, tc.want)
		}
	}
}

func FuzzExtractZip(f *testing.F) {
	f.Add(makeZip(f, entry{name: "g/project.godot", body: "x"}, entry{name: "g/a/b.gd", body: "extends Node"}))
	f.Add(makeZip(f, entry{name: "../evil", body: "x"}))
	f.Add(makeZip(f, entry{name: "link", body: "..", link: true}, entry{name: "link/x", body: "x"}))
	f.Add(makeZip(f, entry{name: `a\..\..\b`, body: "x"}, entry{name: "a/"}))
	f.Add(makeZip(f, entry{name: "a", body: "x"}, entry{name: "a/b", body: "y"}))
	f.Fuzz(func(t *testing.T, data []byte) {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return
		}
		parent := t.TempDir()
		dst := filepath.Join(parent, "out")
		l := Limits{Files: 64, Bytes: 1 << 16, File: 1 << 14}
		err = extractZip(zr, dst, l)
		// Whatever the archive, nothing but dst in parent, no links in dst,
		// and no more bytes than the limit.
		names, _ := os.ReadDir(parent)
		if len(names) > 1 || (len(names) == 1 && names[0].Name() != "out") {
			t.Fatalf("wrote outside the destination: %v", names)
		}
		var total int64
		_ = filepath.WalkDir(dst, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				t.Fatalf("%s: a symbolic link", p)
			}
			if d.Type().IsRegular() {
				fi, _ := d.Info()
				total += fi.Size()
			}
			return nil
		})
		// The last file may hold one byte past its limit before it is
		// refused.
		if total > l.Bytes+1 {
			t.Fatalf("extracted %d bytes, past the %d limit", total, l.Bytes)
		}
		if err == nil {
			for _, zf := range zr.File {
				name, nerr := entryName(zf.Name)
				if nerr != nil {
					t.Fatalf("accepted %q: %v", zf.Name, nerr)
				}
				if _, serr := os.Lstat(filepath.Join(dst, filepath.FromSlash(name))); serr != nil {
					t.Fatalf("accepted, but %q is missing: %v", zf.Name, serr)
				}
			}
		}
	})
}

// The folders an entry's name implies are created too: they count toward
// the limit on entries, or one entry with a long name makes thousands.
func TestExtractZipCountsImpliedFolders(t *testing.T) {
	deep := strings.Repeat("d/", 500) + "f"
	err := extractBytes(t, makeZip(t, entry{name: deep, body: "x"}), t.TempDir(), Limits{Files: 100, Bytes: 1 << 20, File: 1 << 20})
	if err == nil || !strings.Contains(err.Error(), "entries") {
		t.Errorf("an entry in 500 folders, with at most 100 entries: %v", err)
	}
	// A name longer than any path is refused at once.
	long := strings.Repeat("d/", 2100) + "f"
	if err := extractBytes(t, makeZip(t, entry{name: long, body: "x"}), t.TempDir(), DefaultLimits); err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Errorf("an entry named with %d bytes: %v", len(long), err)
	}
	// Folders shared by entries count once.
	var es []entry
	for i := range 50 {
		es = append(es, entry{name: "a/b/c/" + strings.Repeat("x", i+1), body: "x"})
	}
	if err := extractBytes(t, makeZip(t, es...), t.TempDir(), Limits{Files: 53, Bytes: 1 << 20, File: 1 << 20}); err != nil {
		t.Errorf("50 files in 3 folders, with at most 53 entries: %v", err)
	}
	if err := extractBytes(t, makeZip(t, es...), t.TempDir(), Limits{Files: 52, Bytes: 1 << 20, File: 1 << 20}); err == nil {
		t.Error("50 files in 3 folders, with at most 52 entries: extracted")
	}
}

// rawZip writes one entry as given, its sizes and checksum included, so
// they can disagree with its data.
func rawZip(t testing.TB, name string, method uint16, data []byte, crc uint32, size uint64) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateRaw(&zip.FileHeader{Name: name, Method: method, CRC32: crc, CompressedSize64: uint64(len(data)), UncompressedSize64: size})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// An archive that can't be extracted is the submitter's fault, so it is
// refused (400), not an I/O error (500), whatever is wrong with it.
func TestExtractZipRefusesWhatCannotBeExtracted(t *testing.T) {
	body := []byte("hello")
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"fewer bytes than declared", rawZip(t, "a", zip.Store, body, crc32.ChecksumIEEE(body), 50)},
		{"more bytes than declared", rawZip(t, "a", zip.Store, body, crc32.ChecksumIEEE(body), 2)},
		{"bad checksum", rawZip(t, "a", zip.Store, body, 1, 5)},
		{"not deflate", rawZip(t, "a", zip.Deflate, []byte{0xff, 0xff, 0xff}, 0, 5)},
		{"a file, then a file in it", makeZip(t, entry{name: "a", body: "x"}, entry{name: "a/b", body: "y"})},
		{"a file in a folder, then the folder as a file", makeZip(t, entry{name: "a/b", body: "y"}, entry{name: "a", body: "x"})},
		{"a file, then a file in a folder of it", makeZip(t, entry{name: "a/b", body: "x"}, entry{name: "a/b/c/d", body: "y"})},
		{"a folder, then a file of its name", makeZip(t, entry{name: "a/"}, entry{name: "A", body: "x"})},
	} {
		src := filepath.Join(t.TempDir(), "upload.zip")
		if err := os.WriteFile(src, tc.data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ExtractZip(src, filepath.Join(t.TempDir(), "out"), testLimits); !errors.Is(err, errUnsafe) {
			t.Errorf("%s: %v, want refused", tc.name, err)
		}
	}
	// A folder named both by an entry and by the names in it is fine.
	data := makeZip(t, entry{name: "a/"}, entry{name: "a/b", body: "x"}, entry{name: "a/c/d", body: "y"}, entry{name: "a/c/"})
	if err := extractBytes(t, data, filepath.Join(t.TempDir(), "out"), testLimits); err != nil {
		t.Errorf("folders named twice: %v", err)
	}
}

// Whatever the bytes uploaded, extracting them into a new folder fails
// only by refusing them: the folder is writable, so any other error is
// one the submitter caused but the server would answer 500 for.
func FuzzExtractZipRefusals(f *testing.F) {
	body := []byte("hello")
	f.Add(makeZip(f, entry{name: "g/project.godot", body: "x"}))
	f.Add(makeZip(f, entry{name: "a", body: "x"}, entry{name: "a/b", body: "y"}))
	f.Add(rawZip(f, "a", zip.Store, body, crc32.ChecksumIEEE(body), 50))
	f.Add(rawZip(f, "a", zip.Deflate, []byte{0xff, 0xff, 0xff}, 0, 5))
	f.Add([]byte("PK\x05\x06" + strings.Repeat("\x00", 18)))
	f.Fuzz(func(t *testing.T, data []byte) {
		src := filepath.Join(t.TempDir(), "upload.zip")
		if err := os.WriteFile(src, data, 0o644); err != nil {
			t.Fatal(err)
		}
		err := ExtractZip(src, filepath.Join(t.TempDir(), "out"), Limits{Files: 64, Bytes: 1 << 16, File: 1 << 14})
		if err != nil && !errors.Is(err, errUnsafe) {
			t.Fatalf("an error not refusing the archive: %v", err)
		}
	})
}
