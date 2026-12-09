package golzh

import (
	"errors"
	"fmt"
	"io"
)

// Compression methods.
const (
	MethodLH0 = "-lh0-" // stored
	MethodLH1 = "-lh1-" // 4KiB window, adaptive Huffman (decompression only)
	MethodLH4 = "-lh4-" // 4KiB window, static Huffman
	MethodLH5 = "-lh5-" // 8KiB window, static Huffman
	MethodLH6 = "-lh6-" // 32KiB window, static Huffman
	MethodLH7 = "-lh7-" // 64KiB window, static Huffman
	MethodLHD = "-lhd-" // directory (no data)
	MethodLZS = "-lzs-" // LArc, 2KiB window (decompression only)
	MethodLZ4 = "-lz4-" // LArc, stored
	MethodLZ5 = "-lz5-" // LArc, 4KiB window (decompression only)

	methodLK7 = "-lk7-" // LHark's variant of -lh7- (unsupported)
)

// ErrUnsupportedMethod is returned for compression methods this package
// cannot handle.
var ErrUnsupportedMethod = errors.New("golzh: unsupported compression method")

func lhDicBits(method string) (uint, bool) {
	switch method {
	case MethodLH4:
		return 12, true
	case MethodLH5:
		return 13, true
	case MethodLH6:
		return 15, true
	case MethodLH7:
		return 16, true
	}
	return 0, false
}

// NewDecompressor returns a reader that decompresses the data read from r,
// which was compressed with method. size is the original (uncompressed)
// size; the returned reader yields exactly size bytes followed by io.EOF.
func NewDecompressor(r io.Reader, method string, size int64) (io.Reader, error) {
	if size < 0 {
		return nil, errors.New("golzh: negative size")
	}
	if bits, ok := lhDicBits(method); ok {
		return newLHDecoder(r, bits, size), nil
	}
	switch method {
	case MethodLH0, MethodLZ4:
		return &exactReader{r: r, n: size}, nil
	case MethodLHD:
		return &exactReader{r: r, n: 0}, nil
	case MethodLH1:
		return newLH1Decoder(r, size), nil
	case MethodLZS:
		return newLZSDecoder(r, size), nil
	case MethodLZ5:
		return newLZ5Decoder(r, size), nil
	}
	return nil, fmt.Errorf("%w: %q", ErrUnsupportedMethod, method)
}

// NewCompressor returns a WriteCloser that compresses data with method and
// writes it to w. Close must be called to flush the remaining data; it does
// not close w. Supported methods are -lh0-, -lh4-, -lh5-, -lh6- and -lh7-.
func NewCompressor(w io.Writer, method string) (io.WriteCloser, error) {
	if bits, ok := lhDicBits(method); ok {
		return newLHEncoder(w, bits), nil
	}
	if method == MethodLH0 {
		return nopWriteCloser{w}, nil
	}
	return nil, fmt.Errorf("%w for compression: %q", ErrUnsupportedMethod, method)
}

// IsCompressionSupported reports whether NewCompressor supports method.
func IsCompressionSupported(method string) bool {
	_, ok := lhDicBits(method)
	return ok || method == MethodLH0
}

// IsDecompressionSupported reports whether NewDecompressor supports method.
func IsDecompressionSupported(method string) bool {
	if _, ok := lhDicBits(method); ok {
		return true
	}
	switch method {
	case MethodLH0, MethodLH1, MethodLHD, MethodLZS, MethodLZ4, MethodLZ5:
		return true
	}
	return false
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// exactReader reads exactly n bytes and reports io.ErrUnexpectedEOF if the
// underlying reader ends early.
type exactReader struct {
	r io.Reader
	n int64
}

func (e *exactReader) Read(p []byte) (int, error) {
	if e.n <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > e.n {
		p = p[:e.n]
	}
	n, err := e.r.Read(p)
	e.n -= int64(n)
	if err == io.EOF {
		if e.n > 0 {
			err = io.ErrUnexpectedEOF
		} else if n > 0 {
			err = nil
		}
	}
	return n, err
}
