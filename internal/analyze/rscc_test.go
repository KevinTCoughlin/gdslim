package analyze

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/klauspost/compress/zstd"
)

func readTestdata(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/rscc/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// asRSCC gives a file FileAccess.open_compressed wrote (magic GCPF) the
// compressed resource's magic: the container is the same.
func asRSCC(t testing.TB, data []byte) []byte {
	t.Helper()
	if !bytes.HasPrefix(data, []byte("GCPF")) {
		t.Fatalf("not written by open_compressed: %q", data[:min(4, len(data))])
	}
	return append(slices.Clip(rsccMagic), data[4:]...)
}

// Each mode Godot 4.8 writes, as it wrote it (testdata/rscc/gen.gd): a
// resource over several blocks, exactly two blocks (the last one empty) and
// a block FastLZ pads to 16 bytes.
func TestDecompressRSCCModes(t *testing.T) {
	for _, input := range []string{"resource", "two", "short"} {
		want := readTestdata(t, input+".plain")
		for _, mode := range []string{"fastlz", "deflate", "zstd", "gzip"} {
			t.Run(input+"."+mode, func(t *testing.T) {
				got, err := DecompressRSCC(asRSCC(t, readTestdata(t, input+"."+mode)), maxResourceSize)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want) {
					t.Errorf("got %d bytes, want the %d of %s.plain", len(got), len(want), input)
				}
			})
		}
	}
}

// An AnimationLibrary saved with ResourceSaver.FLAG_COMPRESS, as the editor
// saves an imported 3D scene: its classes are found once decompressed, and
// not before.
func TestResourceBytesCompressedResource(t *testing.T) {
	compressed := readTestdata(t, "library.res")
	plain := readTestdata(t, "resource.plain")
	got, err := resourceBytes("library.res", compressed)
	if err != nil {
		t.Fatal(err)
	}
	// The same resource saved plain, but for its resources' offsets: a
	// compressed file counts them from after its magic, 4 bytes earlier.
	if len(got) != len(plain) || !slices.Equal(RSRCTokens(got), RSRCTokens(plain)) {
		t.Fatalf("resourceBytes gave %d bytes with %q, want the %d of the same resource saved plain with %q",
			len(got), RSRCTokens(got), len(plain), RSRCTokens(plain))
	}
	for _, name := range []string{"AnimationLibrary", "Animation"} {
		if !slices.Contains(RSRCTokens(got), name) {
			t.Errorf("%s not found in the decompressed resource", name)
		}
		if bytes.Contains(compressed, []byte(name)) {
			t.Errorf("%s is readable in the compressed file: the fixture tests nothing", name)
		}
	}
	other := []byte("RSRC\x00Image")
	if got, err := resourceBytes("a.res", other); err != nil || !bytes.Equal(got, other) {
		t.Errorf("resourceBytes(RSRC) = %q, %v; want it as it is", got, err)
	}
}

// Issue #5: on starter-kit-3d-platformer, character.glb's imported scene, a
// compressed resource, is the only file that names AnimationLibrary.
func TestClassSourcesCompressedImport(t *testing.T) {
	importFile := []byte("[remap]\nimporter=\"scene\"\ntype=\"PackedScene\"\npath=\"res://.godot/imported/character.glb-1.scn\"\n")
	library := readTestdata(t, "library.res")
	isClass := func(name string) bool { return name == "AnimationLibrary" || name == "Animation" }
	project := fstest.MapFS{
		"project.godot":                       {Data: []byte("config_version=5\n")},
		"models/character.glb":                {Data: []byte("glTF")},
		"models/character.glb.import":         {Data: importFile},
		".godot/imported/character.glb-1.scn": {Data: library},
	}
	got, err := ClassSources(project, Classes{Is: isClass}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if at, ok := got["AnimationLibrary"]; !ok || at.Path != ".godot/imported/character.glb-1.scn" {
		t.Errorf("AnimationLibrary from %+v, %v; want the imported scene", at, ok)
	}

	// One that cannot be read fails the scan, naming the file.
	broken := slices.Clone(library)
	broken = broken[:len(broken)/2]
	project[".godot/imported/character.glb-1.scn"] = &fstest.MapFile{Data: broken}
	_, err = ClassSources(project, Classes{Is: isClass}, nil)
	if err == nil || !strings.Contains(err.Error(), ".godot/imported/character.glb-1.scn") || !strings.Contains(err.Error(), "cut short") {
		t.Errorf("ClassSources with a truncated scene: %v; want an error naming it", err)
	}

	// So does a compressed resource saved in the project itself, for the
	// module rules' words as well.
	delete(project, ".godot/imported/character.glb-1.scn")
	project["level.scn"] = &fstest.MapFile{Data: broken}
	if _, err := ClassSources(project, Classes{Is: isClass}, nil); err == nil || !strings.Contains(err.Error(), "level.scn") {
		t.Errorf("ClassSources with a truncated level.scn: %v", err)
	}
	if _, err := ProjectModuleFacts(project, nil); err == nil || !strings.Contains(err.Error(), "level.scn") {
		t.Errorf("ProjectModuleFacts with a truncated level.scn: %v", err)
	}
	project["level.scn"] = &fstest.MapFile{Data: library}
	facts, err := ProjectModuleFacts(project, nil)
	if err != nil {
		t.Fatal(err)
	}
	if facts.Words["AnimationLibrary"] != "level.scn" {
		t.Errorf("words of level.scn not read: %v", facts.Words["AnimationLibrary"])
	}
}

// rscc builds a compressed file's header: mode, block size, total and the
// block sizes.
func rscc(mode, blockSize, total uint32, csizes ...uint32) []byte {
	b := slices.Clone(rsccMagic)
	for _, v := range append([]uint32{mode, blockSize, total}, csizes...) {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	return b
}

func TestDecompressRSCCRefuses(t *testing.T) {
	two := asRSCC(t, readTestdata(t, "two.zstd"))
	withU32 := func(at int, v uint32) []byte {
		b := slices.Clone(two)
		binary.LittleEndian.PutUint32(b[at:], v)
		return b
	}
	// resource.zstd is 8795 bytes: 3 blocks, the last 603 bytes.
	resource := func(total uint32) []byte {
		b := asRSCC(t, readTestdata(t, "resource.zstd"))
		binary.LittleEndian.PutUint32(b[12:], total)
		return b
	}
	corrupt := slices.Clone(two)
	corrupt[16+3*4+10] ^= 0xff // inside the first block
	tests := []struct {
		name string
		data []byte
		want string
	}{
		{"not compressed", []byte("RSRC\x00\x00"), "does not start with RSCC"},
		{"header cut short", two[:15], "header cut short"},
		{"block size 0", withU32(8, 0), "block size 0"},
		{"brotli", withU32(4, modeBrotli), "Brotli"},
		{"unknown mode", withU32(4, 9), "unknown compression mode 9"},
		{"over the limit", withU32(12, 1<<30), "more than the"},
		{"huge block count", rscc(modeZstd, 1, 1<<28), "sizes need"},
		{"block table cut short", two[:16+2*4], "sizes need"},
		{"block cut short", two[:len(two)-20], "cut short: block 2 of 3"},
		{"block size past the end", withU32(16, 1<<31), "cut short: block 1 of 3"},
		// The same number of blocks, so they are still where the header
		// says: the last one decompresses to 0 bytes, not total % 4096.
		{"total too large", withU32(12, 8192+4095), "decompresses to 0 bytes, want 4095"},
		{"total too small", resource(8192 + 2), "decompresses to more than 2 bytes"},
		{"corrupt block", corrupt, "block 1 of 3"},
		{"fastlz overruns", rscc(modeFastLZ, 4096, 20, 3, 0x1f, 'a', 'b'), "more than 20 bytes"},
		{"deflate garbage", rscc(modeDeflate, 4096, 4, 2, 0, 0), "block 1 of 1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecompressRSCC(tc.data, maxResourceSize)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("DecompressRSCC = %d bytes, %v; want an error with %q", len(got), err, tc.want)
			}
		})
	}
}

// fastLZ2Input is fastlz2.c's input.
func fastLZ2Input() []byte {
	in := make([]byte, 20000)
	x := uint32(1)
	for i := range 9000 {
		x = x*1103515245 + 12345
		in[i] = byte(x >> 16)
	}
	copy(in[9000:], in[:9000])
	return in
}

// FastLZ level 2, which Godot reads but never writes in a compressed file
// (its blocks are 4096 bytes, under the 65536 it switches to level 2 at):
// a match 9000 bytes back and a 2000-byte run.
func TestDecodeFastLZLevel2(t *testing.T) {
	want := fastLZ2Input()
	got := make([]byte, len(want))
	n, err := DecodeFastLZ(got, readTestdata(t, "fastlz2.bin"))
	if err != nil || n != len(want) || !bytes.Equal(got, want) {
		t.Fatalf("DecodeFastLZ = %d, %v; want the %d bytes of fastlz2.c's input", n, err, len(want))
	}
	if n, err := DecodeFastLZ(got[:len(want)-1], readTestdata(t, "fastlz2.bin")); err == nil {
		t.Errorf("DecodeFastLZ into a buffer 1 byte short = %d, nil", n)
	}
}

func FuzzDecompressRSCC(f *testing.F) {
	for _, input := range []string{"resource", "two", "short"} {
		for _, mode := range []string{"fastlz", "deflate", "zstd", "gzip"} {
			f.Add(asRSCC(f, readTestdata(f, input+"."+mode)))
		}
	}
	f.Add(readTestdata(f, "library.res"))
	f.Add(rscc(modeZstd, 1, 1<<28))
	f.Add(rscc(modeFastLZ, 4096, 20, 3, 0x1f, 'a', 'b'))
	f.Add(rscc(modeDeflate, 0, 0, 0))
	const limit = 1 << 20
	f.Fuzz(func(t *testing.T, data []byte) {
		got, err := DecompressRSCC(data, limit)
		if err != nil {
			if got != nil {
				t.Fatalf("%d bytes with the error %v", len(got), err)
			}
			return
		}
		// What it returns is exactly the size the header says.
		if total := binary.LittleEndian.Uint32(data[12:]); uint64(len(got)) != uint64(total) || len(got) > limit {
			t.Fatalf("%d bytes, the header says %d", len(got), total)
		}
		again, err := DecompressRSCC(data, limit)
		if err != nil || !bytes.Equal(again, got) {
			t.Fatalf("a second read differs: %v", err)
		}
	})
}

func FuzzDecodeFastLZ(f *testing.F) {
	f.Add(readTestdata(f, "fastlz2.bin"), 20000)
	for _, input := range []string{"short", "two"} {
		data := readTestdata(f, input+".fastlz")
		f.Add(data[20:], 4096)
	}
	f.Add([]byte{0xe0, 0xff, 0xff}, 64)
	f.Fuzz(func(t *testing.T, src []byte, size int) {
		if size < 0 || size > 1<<16 {
			return
		}
		dst := make([]byte, size)
		n, err := DecodeFastLZ(dst, src)
		if n < 0 || n > size {
			t.Fatalf("wrote %d bytes into %d (err %v)", n, size, err)
		}
	})
}

// TestDecodeFastLZFarMatchAtEnd: a level 2 match from a 16-bit distance
// needs a byte after its two distance bytes, as fastlz2_decompress checks
// (ip < ip_bound); without one, Godot reads nothing, so neither may gdslim.
func TestDecodeFastLZFarMatchAtEnd(t *testing.T) {
	src := []byte{0x20, 'a', 0xe0} // level 2: one literal, then a long match
	for range 32 {
		src = append(src, 255)
	}
	src = append(src, 30, 0)              // 8196 + 3 bytes, 1 back: op = 8200
	far := []byte{0x3f, 0xff, 0x00, 0x00} // 3 bytes from 8192 back
	dst := make([]byte, 8203)
	if n, err := DecodeFastLZ(dst, append(slices.Clone(src), far...)); err == nil {
		t.Errorf("a far match at the very end decoded to %d bytes, want an error", n)
	}
	// With a literal after it, as the compressor always ends, it reads.
	dst = make([]byte, 8204)
	n, err := DecodeFastLZ(dst, append(append(slices.Clone(src), far...), 0, 'b'))
	if err != nil || n != 8204 || dst[8200] != 'a' || dst[8203] != 'b' {
		t.Errorf("DecodeFastLZ = %d, %v", n, err)
	}
}

// TestDecompressRSCCShortHugeBlock: a tiny corrupt RSCC file that claims a
// large block size and total size must fail without allocating that buffer
// up front.
func TestDecompressRSCCShortHugeBlock(t *testing.T) {
	const claim = 64 << 20
	fastlzPad := func(head ...byte) []byte {
		// Enough bytes to pass FastLZ's 255x expansion bound check while
		// still failing immediately on invalid block content.
		src := make([]byte, int((claim-1)/255+1))
		copy(src, head)
		return append(rscc(modeFastLZ, claim, claim, uint32(len(src)), 0), src...)
	}
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"fastlz empty", rscc(modeFastLZ, claim, claim, 0, 0)},
		{"fastlz short", append(rscc(modeFastLZ, claim, claim, 2, 0), 0x20, 'a')},
		{"fastlz bad level past bound", fastlzPad(0x40)},
		{"fastlz bad ref past bound", fastlzPad(0x20, 0x00, 0x20)},
		{"deflate empty", rscc(modeDeflate, claim, claim, 0, 0)},
		{"deflate garbage", append(rscc(modeDeflate, claim, claim, 2, 0), 0x78, 0x9c)},
		{"gzip empty", rscc(modeGzip, claim, claim, 0, 0)},
		{"gzip garbage", append(rscc(modeGzip, claim, claim, 2, 0), 0x1f, 0x8b)},
		{"zstd empty", rscc(modeZstd, claim, claim, 0, 0)},
		{"zstd garbage", append(rscc(modeZstd, claim, claim, 2, 0), 0x28, 0xb5)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			got, err := DecompressRSCC(tc.data, claim)
			runtime.ReadMemStats(&after)
			if err == nil || got != nil {
				t.Fatalf("DecompressRSCC = %d bytes, %v; want error and nil", len(got), err)
			}
			if alloc := after.TotalAlloc - before.TotalAlloc; alloc >= claim/4 {
				t.Fatalf("DecompressRSCC allocated %d bytes for a %d-byte corrupt input claiming %d bytes", alloc, len(tc.data), claim)
			}
		})
	}
}

// TestDecompressRSCCLargeValidBlocks exercises the incremental decode path
// above largeRSCCBlock for valid FastLZ, Deflate, Gzip, and Zstd blocks,
// including rejecting a stream whose decompressed size exceeds the header
// total.
func TestDecompressRSCCLargeValidBlocks(t *testing.T) {
	const size = 128 << 10
	plain := make([]byte, size)
	for i := range plain {
		plain[i] = byte(i*31 + 7)
	}
	fastlzPlain := bytes.Repeat([]byte{'a'}, size)
	compressFastLZRepeat := func(n int) []byte {
		// Level 2: 1 literal 'a', then a long match of n-1 bytes from ref 0.
		src := []byte{0x20, 'a', 0xe0}
		rem := n - 1 - 9
		for rem >= 255 {
			src = append(src, 255)
			rem -= 255
		}
		src = append(src, byte(rem), 0) // offset 0 -> ref op - 1 = 0
		return src
	}
	compress := func(mode uint32) []byte {
		var buf bytes.Buffer
		switch mode {
		case modeDeflate:
			w := zlib.NewWriter(&buf)
			_, _ = w.Write(plain)
			_ = w.Close()
		case modeGzip:
			w := gzip.NewWriter(&buf)
			_, _ = w.Write(plain)
			_ = w.Close()
		case modeZstd:
			w, err := zstd.NewWriter(&buf)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write(plain)
			_ = w.Close()
		}
		return buf.Bytes()
	}
	for _, tc := range []struct {
		name string
		mode uint32
	}{
		{"deflate", modeDeflate},
		{"gzip", modeGzip},
		{"zstd", modeZstd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			block := compress(tc.mode)
			data := append(rscc(tc.mode, size+1, size, uint32(len(block))), block...)
			got, err := DecompressRSCC(data, maxResourceSize)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, plain) {
				t.Fatalf("got %d bytes, want %d matching plain", len(got), len(plain))
			}
			tooShort := append(rscc(tc.mode, size+1, size-1, uint32(len(block))), block...)
			if got, err := DecompressRSCC(tooShort, maxResourceSize); err == nil || !strings.Contains(err.Error(), "more than") {
				t.Fatalf("DecompressRSCC(tooShort) = %d bytes, %v; want overrun error", len(got), err)
			}
			tooLong := append(rscc(tc.mode, size+2, size+1, uint32(len(block))), block...)
			if got, err := DecompressRSCC(tooLong, maxResourceSize); err == nil || !strings.Contains(err.Error(), "want") {
				t.Fatalf("DecompressRSCC(tooLong) = %d bytes, %v; want short error", len(got), err)
			}
		})
	}
	t.Run("fastlz", func(t *testing.T) {
		block := compressFastLZRepeat(size)
		data := append(rscc(modeFastLZ, size+1, size, uint32(len(block))), block...)
		got, err := DecompressRSCC(data, maxResourceSize)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, fastlzPlain) {
			t.Fatalf("got %d bytes, want %d matching fastlzPlain", len(got), len(fastlzPlain))
		}
		tooShort := append(rscc(modeFastLZ, size+1, size-1, uint32(len(block))), block...)
		if got, err := DecompressRSCC(tooShort, maxResourceSize); err == nil || !strings.Contains(err.Error(), "more than") {
			t.Fatalf("DecompressRSCC(tooShort) = %d bytes, %v; want overrun error", len(got), err)
		}
		tooLong := append(rscc(modeFastLZ, size+2, size+1, uint32(len(block))), block...)
		if got, err := DecompressRSCC(tooLong, maxResourceSize); err == nil || !strings.Contains(err.Error(), "want") {
			t.Fatalf("DecompressRSCC(tooLong) = %d bytes, %v; want short error", len(got), err)
		}
	})
}
