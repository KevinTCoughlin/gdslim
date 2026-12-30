package analyze

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// rsccMagic starts a compressed binary resource: an RSRC resource the editor
// saved through FileAccessCompressed, as it does imported 3D scenes.
var rsccMagic = []byte("RSCC")

// maxResourceSize is the most a compressed resource may decompress to before
// the scan refuses it. Godot's own limit is 4 GiB (the size is a uint32); a
// file this large is far past any real imported scene, and much more likely
// a corrupt or crafted size than a resource.
const maxResourceSize = 512 << 20

// Godot's Compression::Mode values, in a compressed file's header.
const (
	modeFastLZ  = 0
	modeDeflate = 1
	modeZstd    = 2
	modeGzip    = 3
	modeBrotli  = 4
)

// compressionNames are the Compression::Mode names Godot's documentation
// uses.
var compressionNames = map[uint32]string{
	modeFastLZ:  "FastLZ",
	modeDeflate: "Deflate",
	modeZstd:    "Zstd",
	modeGzip:    "Gzip",
	modeBrotli:  "Brotli",
}

// rsccHeaderSize is the magic, the mode, the block size and the total size,
// each 4 bytes.
const rsccHeaderSize = 16

// largeRSCCBlock is the threshold above which DecompressRSCC decodes a block
// incrementally (or validates the mode's expansion bound) rather than
// growing the output buffer to the declared block size up front. Godot
// writes 4096-byte blocks.
const largeRSCCBlock = 64 << 10

// DecompressRSCC returns what a compressed resource holds: a binary resource
// without its "RSRC" magic, which the compressed file's own magic replaces
// (ResourceLoaderBinary::open). It reads the file as Godot 4.8's
// FileAccessCompressed does (core/io/file_access_compressed.cpp):
//
//	"RSCC"                 4 bytes
//	compression mode       uint32, little-endian: 0 FastLZ, 1 Deflate, 2 Zstd, 3 Gzip
//	block size             uint32, not 0 (Godot writes 4096)
//	total size             uint32, the decompressed size
//	compressed block sizes uint32 each, total / block size + 1 of them
//	the blocks             each compressed on its own
//	"RSCC"                 again at the end; not read
//
// Every block but the last decompresses to block size bytes, the last to
// total % block size (which may be 0). Anything else, and a total over limit
// bytes, is an error: the scan cannot say which classes a resource it cannot
// read names, so it must not guess.
//
// Brotli (4) is refused: Godot reads it but cannot write it.
func DecompressRSCC(data []byte, limit uint64) ([]byte, error) {
	if !bytes.HasPrefix(data, rsccMagic) {
		return nil, errors.New("not a compressed resource: it does not start with RSCC")
	}
	if len(data) < rsccHeaderSize {
		return nil, fmt.Errorf("compressed resource header cut short: %d bytes, want %d", len(data), rsccHeaderSize)
	}
	mode := binary.LittleEndian.Uint32(data[4:])
	blockSize := uint64(binary.LittleEndian.Uint32(data[8:]))
	total := uint64(binary.LittleEndian.Uint32(data[12:]))
	decode, err := blockDecoder(mode)
	if err != nil {
		return nil, err
	}
	if blockSize == 0 {
		return nil, errors.New("compressed resource has block size 0")
	}
	if total > limit {
		return nil, fmt.Errorf("compressed resource says it decompresses to %d bytes, more than the %d gdslim reads", total, limit)
	}
	count := total/blockSize + 1
	offset := rsccHeaderSize + count*4
	if offset > uint64(len(data)) {
		return nil, fmt.Errorf("compressed resource cut short: its %d blocks' sizes need %d bytes, the file has %d", count, offset, len(data))
	}
	// Grow with the blocks, not to total at once: a short file can claim any
	// total up to limit.
	out := make([]byte, 0, min(total, uint64(len(data))))
	for i := range count {
		csize := uint64(binary.LittleEndian.Uint32(data[rsccHeaderSize+4*i:]))
		if csize > uint64(len(data))-offset {
			return nil, fmt.Errorf("compressed resource cut short: block %d of %d is %d bytes at offset %d, the file has %d", i+1, count, csize, offset, len(data))
		}
		want := blockSize
		if i == count-1 {
			want = total % blockSize
		}
		if want > 0 && csize == 0 {
			return nil, fmt.Errorf("compressed resource block %d of %d (%s): compressed block is empty, want %d bytes", i+1, count, compressionNames[mode], want)
		}
		src := data[offset : offset+csize]
		if want > largeRSCCBlock {
			out, err = appendDecodedLarge(out, mode, want, src)
			if err != nil {
				return nil, fmt.Errorf("compressed resource block %d of %d (%s): %w", i+1, count, compressionNames[mode], err)
			}
			offset += csize
			continue
		}
		out = slices.Grow(out, int(want))
		n := len(out)
		if err := decode(out[n:n+int(want)], src); err != nil {
			return nil, fmt.Errorf("compressed resource block %d of %d (%s): %w", i+1, count, compressionNames[mode], err)
		}
		out = out[:n+int(want)]
		offset += csize
	}
	return out, nil
}

// appendDecodedLarge appends a decoded block larger than largeRSCCBlock to
// out without allocating want bytes before decoding starts.
func appendDecodedLarge(out []byte, mode uint32, want uint64, src []byte) ([]byte, error) {
	switch mode {
	case modeFastLZ:
		// FastLZ level 1 and 2 expand at most 255 output bytes per input byte
		// (long matches add 255 bytes per 0xff extension byte).
		if uint64(len(src)) < (want-1)/255+1 {
			return nil, fmt.Errorf("FastLZ block of %d bytes cannot decompress to %d bytes", len(src), want)
		}
		return decodeFastLZGrow(out, src, want)
	case modeDeflate:
		r, err := zlib.NewReader(bytes.NewReader(src))
		if err != nil {
			return nil, err
		}
		defer func() { _ = r.Close() }()
		return readExactlyGrow(out, r, want, uint64(len(src))*4)
	case modeGzip:
		r, err := gzip.NewReader(bytes.NewReader(src))
		if err != nil {
			return nil, err
		}
		defer func() { _ = r.Close() }()
		r.Multistream(false)
		return readExactlyGrow(out, r, want, uint64(len(src))*4)
	case modeZstd:
		dec, err := zstd.NewReader(bytes.NewReader(src),
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderLowmem(true),
			zstd.WithDecoderMaxMemory(maxResourceSize))
		if err != nil {
			return nil, err
		}
		defer dec.Close()
		return readExactlyGrow(out, dec, want, uint64(len(src))*4)
	}
	return nil, fmt.Errorf("compressed resource has unknown compression mode %d", mode)
}

// readExactlyGrow appends exactly want bytes from r to out, growing out
// incrementally as bytes arrive so a short corrupt block claiming a huge size
// fails without allocating want bytes up front.
func readExactlyGrow(out []byte, r io.Reader, want, hint uint64) ([]byte, error) {
	var read uint64
	chunk := min(want, max(hint, 4096))
	for read < want {
		need := min(chunk, want-read)
		out = slices.Grow(out, int(need))
		buf := out[len(out) : len(out)+int(need)]
		n, err := io.ReadFull(r, buf)
		read += uint64(n)
		out = out[:len(out)+n]
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, fmt.Errorf("decompresses to %d bytes, want %d", read, want)
			}
			return nil, err
		}
		rem := want - read
		if chunk < rem/2 {
			chunk *= 2
		} else {
			chunk = rem
		}
	}
	extra, err := io.Copy(io.Discard, io.LimitReader(r, 1))
	if err != nil {
		return nil, err
	}
	if extra > 0 {
		return nil, fmt.Errorf("decompresses to more than %d bytes", want)
	}
	return out, nil
}

// blockDecoder returns the function that decompresses one block of a mode
// into dst, which it must fill exactly.
func blockDecoder(mode uint32) (func(dst, src []byte) error, error) {
	switch mode {
	case modeFastLZ:
		return decodeFastLZBlock, nil
	case modeDeflate:
		return func(dst, src []byte) error {
			r, err := zlib.NewReader(bytes.NewReader(src))
			if err != nil {
				return err
			}
			return readExactly(r, dst)
		}, nil
	case modeGzip:
		return func(dst, src []byte) error {
			r, err := gzip.NewReader(bytes.NewReader(src))
			if err != nil {
				return err
			}
			// One member, as zlib's inflate reads it.
			r.Multistream(false)
			return readExactly(r, dst)
		}, nil
	case modeZstd:
		return decodeZstdBlock, nil
	case modeBrotli:
		return nil, errors.New("compressed resource uses Brotli (mode 4), which Godot cannot write and gdslim does not read")
	}
	return nil, fmt.Errorf("compressed resource has unknown compression mode %d", mode)
}

// readExactly fills dst from r, which must then be at its end: a stream
// that holds more or less than dst, or fails its checksum, is corrupt.
func readExactly(r io.Reader, dst []byte) error {
	if n, err := io.ReadFull(r, dst); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return fmt.Errorf("decompresses to %d bytes, want %d", n, len(dst))
		}
		return err
	}
	extra, err := io.Copy(io.Discard, io.LimitReader(r, 1))
	if err != nil {
		return err
	}
	if extra > 0 {
		return fmt.Errorf("decompresses to more than %d bytes", len(dst))
	}
	return nil
}

// zstdDecoder decodes whole frames into a buffer it never grows past its
// capacity, so a block decompresses to at most the size it should have.
var zstdDecoder = sync.OnceValues(func() (*zstd.Decoder, error) {
	return zstd.NewReader(nil,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecodeAllCapLimit(true),
		zstd.WithDecoderMaxMemory(maxResourceSize))
})

func decodeZstdBlock(dst, src []byte) error {
	dec, err := zstdDecoder()
	if err != nil {
		return err
	}
	got, err := dec.DecodeAll(src, dst[:0:len(dst)])
	if errors.Is(err, zstd.ErrDecoderSizeExceeded) {
		return fmt.Errorf("decompresses to more than %d bytes", len(dst))
	}
	if err != nil {
		return err
	}
	if len(got) != len(dst) {
		return fmt.Errorf("decompresses to %d bytes, want %d", len(got), len(dst))
	}
	if len(got) > 0 && &got[0] != &dst[0] {
		copy(dst, got)
	}
	return nil
}

// fastLZMin is the smallest block Godot's FastLZ compresses: a shorter one
// is padded with zeros to 16 bytes first (Compression::compress).
const fastLZMin = 16

func decodeFastLZBlock(dst, src []byte) error {
	out := dst
	if len(dst) < fastLZMin {
		out = make([]byte, fastLZMin)
	}
	n, err := DecodeFastLZ(out, src)
	if err != nil {
		return err
	}
	if n != len(out) {
		return fmt.Errorf("decompresses to %d bytes, want %d", n, len(out))
	}
	copy(dst, out)
	return nil
}

// decodeFastLZGrow appends a FastLZ block of expected size want to out,
// growing out incrementally as bytes are decoded so a corrupt block claiming
// a huge size fails without allocating want bytes up front.
func decodeFastLZGrow(out, src []byte, want uint64) ([]byte, error) {
	if want > uint64(math.MaxInt) {
		return nil, fmt.Errorf("decompresses to more than %d bytes", math.MaxInt)
	}
	out, n, err := decodeFastLZ(out, src, len(out), int(want), true)
	if err != nil {
		return nil, err
	}
	if uint64(n) != want {
		return nil, fmt.Errorf("decompresses to %d bytes, want %d", n, want)
	}
	return out, nil
}

// DecodeFastLZ decompresses a FastLZ block, level 1 or 2 as its first byte
// says, into dst, and returns how many bytes it wrote. It follows FastLZ
// 0.5.0 (Godot's thirdparty/misc/fastlz.c) and checks every read and write
// against the bounds of src and dst; where the C code would return 0, it
// returns an error.
func DecodeFastLZ(dst, src []byte) (int, error) {
	_, n, err := decodeFastLZ(dst, src, 0, len(dst), false)
	return n, err
}

func decodeFastLZ(out, src []byte, base, limit int, grow bool) ([]byte, int, error) {
	if len(src) == 0 {
		return out, 0, errors.New("FastLZ block is empty")
	}
	level := src[0]>>5 + 1
	if level > 2 {
		return out, 0, fmt.Errorf("FastLZ block has unknown level %d", level)
	}
	ensure := func(op, need int) {
		end := base + op + need
		if !grow || end <= len(out) {
			return
		}
		if end > cap(out) {
			cur := len(out) - base
			rem := limit - cur
			add := max(cur, 4096)
			if add > rem/2 {
				add = rem
			}
			if needMore := op + need - cur; add < needMore {
				add = needMore
			}
			out = slices.Grow(out, add)
		}
		out = out[:end]
	}
	errShort := errors.New("FastLZ block cut short")
	ip, op := 1, 0
	ctrl := int(src[0] & 31)
	for {
		if ctrl >= 32 {
			length := ctrl>>5 - 1
			ofs := (ctrl & 31) << 8
			if length == 7-1 {
				for {
					if ip >= len(src) {
						return out, op, errShort
					}
					code := int(src[ip])
					ip++
					if code > limit-op-length-3 {
						return out, op, fmt.Errorf("FastLZ block decompresses to more than %d bytes", limit)
					}
					length += code
					if level == 1 || code != 255 {
						break
					}
				}
			}
			if ip >= len(src) {
				return out, op, errShort
			}
			code := int(src[ip])
			ip++
			ref := op - ofs - 1 - code
			length += 3
			if level == 2 && code == 255 && ofs == 31<<8 {
				// A match from a 16-bit distance.
				if ip+2 >= len(src) {
					return out, op, errShort
				}
				ofs = int(src[ip])<<8 | int(src[ip+1])
				ip += 2
				ref = op - ofs - 8191 - 1
			}
			if length > limit-op {
				return out, op, fmt.Errorf("FastLZ block decompresses to more than %d bytes", limit)
			}
			if ref < 0 {
				return out, op, fmt.Errorf("FastLZ block refers %d bytes before its start", -ref)
			}
			ensure(op, length)
			// Byte by byte: a match may overlap the bytes it writes.
			for i := range length {
				out[base+op+i] = out[base+ref+i]
			}
			op += length
		} else {
			length := ctrl + 1
			if length > limit-op {
				return out, op, fmt.Errorf("FastLZ block decompresses to more than %d bytes", limit)
			}
			if length > len(src)-ip {
				return out, op, errShort
			}
			ensure(op, length)
			copy(out[base+op:], src[ip:ip+length])
			ip += length
			op += length
		}
		// Level 1 stops with fewer than 2 bytes left, level 2 with none.
		if level == 1 && ip > len(src)-2 || level == 2 && ip >= len(src) {
			return out, op, nil
		}
		ctrl = int(src[ip])
		ip++
	}
}
