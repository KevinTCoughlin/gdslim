package serve

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// dirRecord is a central directory record with the given name and no
// extra field or comment, for a stored, empty file at offset 0.
func dirRecord(name string) []byte {
	b := make([]byte, dirRecordLen, dirRecordLen+len(name))
	binary.LittleEndian.PutUint32(b, dirRecordSig)
	binary.LittleEndian.PutUint16(b[28:], uint16(len(name)))
	return append(b, name...)
}

// dirEnd is an end of central directory record.
func dirEnd(records uint16, size, offset uint32) []byte {
	b := make([]byte, dirEndLen)
	le := binary.LittleEndian
	le.PutUint32(b, dirEndSig)
	le.PutUint16(b[8:], records)
	le.PutUint16(b[10:], records)
	le.PutUint32(b[12:], size)
	le.PutUint32(b[16:], offset)
	return b
}

// dir64End is a zip64 end record at offset at, its locator, and the end
// record that sends a reader to them.
func dir64End(at int64, records, size, offset uint64) []byte {
	le := binary.LittleEndian
	b := make([]byte, dir64EndLen+dir64LocatorLen)
	le.PutUint32(b, dir64EndSig)
	le.PutUint64(b[4:], dir64EndLen-12)
	le.PutUint64(b[24:], records)
	le.PutUint64(b[32:], records)
	le.PutUint64(b[40:], size)
	le.PutUint64(b[48:], offset)
	loc := b[dir64EndLen:]
	le.PutUint32(loc, dir64LocatorSig)
	le.PutUint64(loc[8:], uint64(at))
	le.PutUint32(loc[16:], 1)
	return append(b, dirEnd(0xffff, 0xffffffff, 0xffffffff)...)
}

// directoryBomb is an archive of nothing but n minimal 47-byte directory
// records (a one-byte name), whose end record gives the count's low 16
// bits, all archive/zip checks. Reading it costs archive/zip about 4 times
// its size.
func directoryBomb(n int) []byte {
	rec := dirRecord("a")
	var buf bytes.Buffer
	buf.Grow(n*len(rec) + dirEndLen)
	for range n {
		buf.Write(rec)
	}
	buf.Write(dirEnd(uint16(n), uint32(n*len(rec)), 0))
	return buf.Bytes()
}

// directoryBomb64 is directoryBomb with zip64 end records declaring
// records entries.
func directoryBomb64(n int, records uint64) []byte {
	rec := dirRecord("a")
	var buf bytes.Buffer
	for range n {
		buf.Write(rec)
	}
	buf.Write(dir64End(int64(buf.Len()), records, uint64(n*len(rec)), 0))
	return buf.Bytes()
}

// commentedRecords is an archive of n directory records, each with a
// comment of the given length.
func commentedRecords(n, comment int) []byte {
	var buf bytes.Buffer
	for range n {
		r := dirRecord("a")
		binary.LittleEndian.PutUint16(r[32:], uint16(comment))
		buf.Write(r)
		buf.Write(make([]byte, comment))
	}
	buf.Write(dirEnd(uint16(n), uint32(buf.Len()), 0))
	return buf.Bytes()
}

// checkAgainstZip runs checkZipDirectory on data and, if it passes,
// archive/zip's reader, which must then read no more than maxFiles
// entries.
func checkAgainstZip(t testing.TB, data []byte, maxFiles int) error {
	t.Helper()
	err := checkZipDirectory(bytes.NewReader(data), int64(len(data)), maxFiles)
	if err != nil {
		return err
	}
	if zr, zerr := zip.NewReader(bytes.NewReader(data), int64(len(data))); zerr == nil && len(zr.File) > maxFiles {
		t.Fatalf("passed, but archive/zip read %d entries, more than %d", len(zr.File), maxFiles)
	}
	return nil
}

// makeZip64 writes n empty, stored entries with archive/zip, which adds
// zip64 end records from 65535 entries.
func makeZip64(t testing.TB, n int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for range n {
		if _, err := zw.CreateRaw(&zip.FileHeader{Name: "a", Method: zip.Store}); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCheckZipDirectory(t *testing.T) {
	three := makeZip(t, entry{name: "a", body: "x"}, entry{name: "b/"}, entry{name: "b/c", body: "y"})
	empty := makeZip(t)
	commented := func() []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		if err := zw.SetComment(strings.Repeat("c", 2000)); err != nil {
			t.Fatal(err)
		}
		if _, err := zw.Create("a"); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}()
	// Data before the archive, its offsets as written (relative to the
	// archive) or moved along (relative to the file).
	prefix := []byte(strings.Repeat("#!/bin/sh\n", 50))
	prepended := append(append([]byte{}, prefix...), three...)
	moved := func() []byte {
		var buf bytes.Buffer
		buf.Write(prefix)
		zw := zip.NewWriter(&buf)
		zw.SetOffset(int64(len(prefix)))
		for _, n := range []string{"a", "b", "c"} {
			if _, err := zw.Create(n); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}()

	// A record whose name runs into the end record.
	overlapping := append(dirRecord("a"), dirEnd(1, dirRecordLen+1, 0)...)
	binary.LittleEndian.PutUint16(overlapping[28:], 10)
	// A directory said to be larger than the archive, so it would start
	// before it.
	outside := append(dirRecord("a"), dirEnd(1, 1<<20, 0)...)
	// A zip64 locator pointing past the end of the archive.
	badLocator := directoryBomb64(2, 2)
	binary.LittleEndian.PutUint64(badLocator[len(badLocator)-dirEndLen-12:], 1<<40)
	// A zip64 directory at an offset past 4 GiB: archive/zip takes that
	// as data prepended to the archive and starts where the directory
	// ends at the end record, so this passes.
	farOffset := directoryBomb64(2, 2)
	binary.LittleEndian.PutUint64(farOffset[len(farOffset)-dirEndLen-dir64LocatorLen-8:], 5<<30)
	// A zip64 directory larger than the archive.
	farSize := directoryBomb64(2, 2)
	binary.LittleEndian.PutUint64(farSize[len(farSize)-dirEndLen-dir64LocatorLen-16:], 5<<30)
	longName := append(dirRecord(strings.Repeat("n", maxEntryName+1)), dirEnd(1, dirRecordLen+maxEntryName+1, 0)...)

	// Prepended "data" that is itself a directory of 65545 records,
	// before the real one-record directory. The end record's offset (0)
	// is relative to the archive, so the directory seems to start after
	// the prepended data; but archive/zip finds a valid record at offset 0
	// and reads from there, all 65546, which its count's low 16 bits (10)
	// match.
	hidden := func() []byte {
		var buf bytes.Buffer
		for range 1<<16 + 9 {
			buf.Write(dirRecord("a"))
		}
		buf.Write(dirRecord("b"))
		buf.Write(dirEnd(10, dirRecordLen+1, 0))
		return buf.Bytes()
	}()

	cases := []struct {
		name     string
		data     []byte
		maxFiles int
		want     string // in the refusal, or "" for passed
	}{
		{"ordinary", three, 3, ""},
		{"ordinary, over", three, 2, "3 entries, more than the 2 allowed"},
		{"empty", empty, 1, ""},
		{"archive comment", commented, 1, ""},
		{"prepended data", prepended, 3, ""},
		{"prepended data, over", prepended, 2, "entries"},
		{"prepended data, offsets moved", moved, 3, ""},
		{"zip64 bomb, true count", directoryBomb64(10, 10), 9, "10 entries, more than the 9 allowed"},
		{"zip64, lying count", directoryBomb64(10, 2), 9, "more than the 9 entries allowed"},
		{"zip64, at the limit", directoryBomb64(10, 10), 10, ""},
		{"zip64, huge count", directoryBomb64(1, 1<<62), 100, "entries, more than the 100 allowed"},
		{"lying 16-bit count", directoryBomb(70000 + 3), 65536, "more than the 65536 entries allowed"},
		{"record overlaps the end record", overlapping, 10, "runs past its end record"},
		{"directory larger than the archive", outside, 10, "outside the archive"},
		{"zip64 locator outside the archive", badLocator, 10, "not a zip archive"},
		{"zip64 directory at a large offset", farOffset, 10, ""},
		{"zip64 directory larger than the archive", farSize, 10, "outside the archive"},
		{"name too long", longName, 10, "longer than 4096"},
		// archive/zip copies each comment: a directory of long ones costs
		// twice its size, so its size is bounded by the limit too.
		{"directory too large", commentedRecords(63, 1100), 64, "larger than the 65536 bytes allowed for 64 entries"},
		{"directory just small enough", commentedRecords(63, 900), 64, ""},
		{"directory hidden in prepended data", hidden, 50, "more than the 50 entries allowed"},
		{"not a zip", []byte("hello, world"), 10, "not a zip archive"},
		{"nothing", nil, 10, "not a zip archive"},
	}
	for _, tc := range cases {
		err := checkAgainstZip(t, tc.data, tc.maxFiles)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: %v, want refused with %q", tc.name, err, tc.want)
		case err != nil && !errors.Is(err, errUnsafe):
			t.Errorf("%s: %v is not a refusal", tc.name, err)
		}
	}

	// Every truncation of an ordinary archive: refused or, if passed, no
	// more entries than allowed; never a panic.
	for n := range len(three) {
		_ = checkAgainstZip(t, three[:n], 3)
	}
}

// archive/zip writes zip64 end records for 65535 entries or more: they
// are followed, and their 64-bit count is checked.
func TestCheckZipDirectoryZip64(t *testing.T) {
	data := makeZip64(t, 0xffff+10)
	if binary.LittleEndian.Uint32(data[len(data)-dirEndLen-dir64LocatorLen:]) != dir64LocatorSig {
		t.Fatal("archive/zip wrote no zip64 records")
	}
	if err := checkAgainstZip(t, data, 0xffff+10); err != nil {
		t.Errorf("at the limit: %v", err)
	}
	if err := checkAgainstZip(t, data, 0xffff+9); err == nil || !strings.Contains(err.Error(), "65545 entries, more than") {
		t.Errorf("over the limit: %v", err)
	}
}

// heapAllocated returns the bytes f allocates on the heap.
func heapAllocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// A directory-only bomb is refused before archive/zip reads it, so it
// costs memory in proportion to the limit on entries, not to its size.
func TestExtractZipDirectoryBomb(t *testing.T) {
	// 12 MB of records, whose count's low 16 bits say 500.
	const n = 4<<16 + 500
	src := filepath.Join(t.TempDir(), "bomb.zip")
	if err := os.WriteFile(src, directoryBomb(n), 0o644); err != nil {
		t.Fatal(err)
	}
	l := Limits{Files: 1000, Bytes: 1 << 20, File: 1 << 20}
	var err error
	guarded := heapAllocated(func() { err = ExtractZip(src, filepath.Join(t.TempDir(), "out"), l) })
	if err == nil || !errors.Is(err, errUnsafe) || !strings.Contains(err.Error(), "more than the 1000 entries allowed") {
		t.Fatalf("a directory of %d records: %v", n, err)
	}

	// archive/zip alone reads every record first.
	var zr *zip.ReadCloser
	unguarded := heapAllocated(func() { zr, err = zip.OpenReader(src) })
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != n {
		t.Fatalf("archive/zip read %d records, want %d", len(zr.File), n)
	}
	_ = zr.Close()
	t.Logf("%d records: %d KiB with the check, %d KiB for archive/zip alone", n, guarded>>10, unguarded>>10)
	if guarded > 1<<20 {
		t.Errorf("refusing took %d KiB, want under 1 MiB", guarded>>10)
	}
	if unguarded < 20*guarded {
		t.Errorf("archive/zip alone took %d KiB, the check %d KiB: want a large gap", unguarded>>10, guarded>>10)
	}
}

// FuzzZipPrecount: whatever checkZipDirectory passes, archive/zip reads
// at most the limit's entries from; and it never panics. Small inputs
// rarely get past the declared count, which archive/zip checks in part,
// so the walk is also checked on its own: archive/zip never reads more
// records than it counted.
func FuzzZipPrecount(f *testing.F) {
	f.Add(makeZip(f, entry{name: "a", body: "x"}, entry{name: "b/"}, entry{name: "b/c", body: "y"}), uint8(2))
	f.Add(makeZip(f), uint8(0))
	f.Add(directoryBomb(20), uint8(3))
	f.Add(directoryBomb64(6, 2), uint8(4))
	f.Add(append([]byte("prefix data"), makeZip(f, entry{name: "a", body: "x"})...), uint8(0))
	hidden := append(append(append(dirRecord("a"), dirRecord("a")...), dirRecord("b")...), dirEnd(3, dirRecordLen+1, 0)...)
	f.Add(hidden, uint8(1))
	f.Fuzz(func(t *testing.T, data []byte, m uint8) {
		zr, zerr := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if n, err := scanZipDirectory(bytes.NewReader(data), int64(len(data)), 1<<16); err == nil && zerr == nil && len(zr.File) > n {
			t.Fatalf("counted %d records, but archive/zip read %d", n, len(zr.File))
		}
		maxFiles := int(m%8) + 1
		if err := checkZipDirectory(bytes.NewReader(data), int64(len(data)), maxFiles); err != nil || zerr != nil {
			return
		}
		if len(zr.File) > maxFiles {
			t.Fatalf("passed, but archive/zip read %d entries, more than %d", len(zr.File), maxFiles)
		}
		if cap(zr.File) > 2*maxFiles {
			t.Fatalf("passed, but archive/zip made room for %d entries", cap(zr.File))
		}
	})
}
