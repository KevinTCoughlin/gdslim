package serve

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"math"
)

// This file is a guard, not a zip parser. archive/zip's NewReader reads
// every record of an archive's central directory into memory before
// ExtractZip can count them, about 190 bytes for each 46-byte record, so a
// directory of nothing but minimal records costs about 4 times its size.
// The count in the archive's end record can't bound that: NewReader
// compares only its low 16 bits with what it read. checkZipDirectory finds
// the directory the way NewReader does and walks it, reading only the
// fixed part of each record, and refuses the archive once it holds more
// records than ExtractZip allows. After that, NewReader reads no more
// records than the limit.
//
// Each record's name and comment are copied as NewReader reads it, so a
// directory of a few records with long comments costs twice its size. The
// walk also refuses a directory larger than dirBytesPerEntry for each
// entry allowed: a generous average, since a record is 46 bytes plus a
// name and an extra field of a few dozen bytes.
//
// The folders entry names imply are still counted in extractZip, after
// NewReader: reading them here would mean holding the names, and NewReader
// spends nothing on them.

// Signatures and fixed lengths from the zip format (APPNOTE.TXT 4.3).
const (
	dirRecordSig    = 0x02014b50 // central directory file header
	dirEndSig       = 0x06054b50 // end of central directory record
	dir64EndSig     = 0x06064b50 // zip64 end of central directory record
	dir64LocatorSig = 0x07064b50 // zip64 end of central directory locator

	dirRecordLen    = 46 // fixed part of a central directory file header
	dirEndLen       = 22 // end record, without its comment
	dir64EndLen     = 56 // zip64 end record, without its extensible data
	dir64LocatorLen = 20

	// dirBytesPerEntry is the directory's size allowed for each entry
	// ExtractZip allows, on average; at least 64 entries' worth.
	dirBytesPerEntry = 1 << 10
)

// zipDirectory is what an archive's end record says about its directory.
type zipDirectory struct {
	end     int64  // where the end record, or the zip64 one, starts
	records uint64 // the declared number of records
	size    uint64 // the declared size of the directory in bytes
	offset  uint64 // the declared offset of the directory
}

// errNotZip is a refusal for an archive whose directory can't be found
// where archive/zip would look for it, so it would refuse it too.
var errNotZip = errors.New("no central directory")

// checkZipDirectory refuses an archive of size bytes read from r whose
// central directory holds, or declares, more than maxFiles records, is
// larger than dirBytesPerEntry for each, or whose records run past the
// end of the directory or have a name longer than maxEntryName. It reads
// at most 65 KiB to find the directory and then each record's fixed 46
// bytes, buffered, stopping at maxFiles+1.
func checkZipDirectory(r io.ReaderAt, size int64, maxFiles int) error {
	_, err := scanZipDirectory(r, size, maxFiles)
	return err
}

// scanZipDirectory is checkZipDirectory, also returning the most records
// archive/zip could read: what it counted.
func scanZipDirectory(r io.ReaderAt, size int64, maxFiles int) (int, error) {
	d, err := findZipDirectory(r, size)
	if errors.Is(err, errNotZip) {
		return 0, unsafeArchive("not a zip archive: %v", err)
	}
	if err != nil {
		return 0, err
	}
	// NewReader sizes its list of files from this count when the archive
	// could hold that many, so a lying count would still cost memory.
	if d.records > uint64(maxFiles) {
		return 0, unsafeArchive("%d entries, more than the %d allowed", d.records, maxFiles)
	}

	// Where the directory starts, the way archive/zip works it out: data
	// may be prepended to an archive (a self-extractor), so the offsets in
	// it are taken as relative to where the directory must start for it
	// to end at the end record. The arithmetic and checks are archive/zip's.
	if d.size > math.MaxInt64 || d.offset > math.MaxInt64 {
		return 0, unsafeArchive("not a zip archive: the directory's size or offset is out of range")
	}
	base := d.end - int64(d.size) - int64(d.offset)
	start := base + int64(d.offset)
	if start < 0 || start >= size {
		return 0, unsafeArchive("not a zip archive: the directory starts outside the archive")
	}
	n, err := countDirectory(r, size, start, d.end, maxFiles)
	if err != nil || base <= 0 {
		return n, err
	}
	// When that gives prepended data, archive/zip still starts at the
	// offset as written if a valid record is found there. Rather than
	// repeat its test for valid, walk from there too: both must pass.
	m, err := countDirectory(r, size, int64(d.offset), d.end, maxFiles)
	return max(n, m), err
}

// findZipDirectory finds the end record as archive/zip does: the last
// signature in the archive's last 1 KiB, or else its last 65 KiB, whose
// comment fits in the archive. Any other end record would mean another
// directory than the one NewReader reads, so this follows its rules
// exactly, the zip64 records included.
func findZipDirectory(r io.ReaderAt, size int64) (zipDirectory, error) {
	var d zipDirectory
	var buf []byte
	for i, n := range []int64{1024, 65 * 1024} {
		n = min(n, size)
		buf = make([]byte, n)
		if _, err := r.ReadAt(buf, size-n); err != nil && err != io.EOF {
			return d, err
		}
		if p := findDirectoryEnd(buf); p >= 0 {
			buf = buf[p:]
			d.end = size - n + int64(p)
			break
		}
		if i == 1 || n == size {
			return d, errNotZip
		}
	}
	le := binary.LittleEndian
	d.records = uint64(le.Uint16(buf[10:]))
	d.size = uint64(le.Uint32(buf[12:]))
	d.offset = uint64(le.Uint32(buf[16:]))

	// Any of these at its largest means the real values may be in a zip64
	// end record, which a locator just before this record points to.
	if d.records != math.MaxUint16 && d.size != math.MaxUint32 && d.offset != math.MaxUint32 {
		return d, nil
	}
	loc := d.end - dir64LocatorLen
	if loc < 0 {
		return d, nil
	}
	b := make([]byte, dir64LocatorLen)
	if _, err := r.ReadAt(b, loc); err != nil {
		return d, err
	}
	// No locator, or one for a multi-disk archive: archive/zip then keeps
	// the values above, and so does this.
	if le.Uint32(b) != dir64LocatorSig || le.Uint32(b[4:]) != 0 || le.Uint32(b[16:]) != 1 {
		return d, nil
	}
	p := int64(le.Uint64(b[8:]))
	if p < 0 {
		return d, nil
	}
	// A locator that points outside the archive or at anything but a
	// zip64 end record: archive/zip refuses the archive.
	if p > size-dir64EndLen {
		return d, errNotZip
	}
	b = make([]byte, dir64EndLen)
	if _, err := r.ReadAt(b, p); err != nil {
		return d, err
	}
	if le.Uint32(b) != dir64EndSig {
		return d, errNotZip
	}
	d.end = p
	d.records = le.Uint64(b[32:])
	d.size = le.Uint64(b[40:])
	d.offset = le.Uint64(b[48:])
	return d, nil
}

// findDirectoryEnd returns where the last end record signature in b
// starts, or -1. As in archive/zip, if that record's comment runs past the
// end of b, it gives up rather than look further back.
func findDirectoryEnd(b []byte) int {
	for i := len(b) - dirEndLen; i >= 0; i-- {
		if binary.LittleEndian.Uint32(b[i:]) == dirEndSig {
			if comment := int(binary.LittleEndian.Uint16(b[i+dirEndLen-2:])); i+dirEndLen+comment > len(b) {
				return -1
			}
			return i
		}
	}
	return -1
}

// countDirectory walks the directory's records from start, as archive/zip
// does: one after another until one lacks the record signature or the
// archive ends. It refuses past maxFiles records or their bytes'
// allowance, a record that runs past end (into the end record, or past
// the archive), and a name longer than maxEntryName. Only the fixed part
// of each record is read; its name, extra field and comment are skipped.
// It returns the records it counted.
func countDirectory(r io.ReaderAt, size, start, end int64, maxFiles int) (int, error) {
	if start < 0 || start >= size {
		return 0, nil // archive/zip finds no record there either
	}
	budget := max(int64(maxFiles), 64) * dirBytesPerEntry
	br := bufio.NewReader(io.NewSectionReader(r, start, size-start))
	var h [dirRecordLen]byte
	off := start
	for n := 0; ; n++ {
		if _, err := io.ReadFull(br, h[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return n, nil // the archive ends: so does the directory
			}
			return n, err
		}
		le := binary.LittleEndian
		if le.Uint32(h[:]) != dirRecordSig {
			return n, nil // the directory ends
		}
		if n == maxFiles {
			return n, unsafeArchive("more than the %d entries allowed", maxFiles)
		}
		name := int64(le.Uint16(h[28:]))
		rest := name + int64(le.Uint16(h[30:])) + int64(le.Uint16(h[32:]))
		if name > maxEntryName {
			return n, unsafeArchive("an entry has a name longer than %d bytes", maxEntryName)
		}
		if off+dirRecordLen+rest > end {
			return n, unsafeArchive("the archive's directory runs past its end record")
		}
		if off+dirRecordLen+rest-start > budget {
			return n, unsafeArchive("the archive's directory is larger than the %d bytes allowed for %d entries", budget, maxFiles)
		}
		if _, err := br.Discard(int(rest)); err != nil {
			return n, err
		}
		off += dirRecordLen + rest
	}
}
