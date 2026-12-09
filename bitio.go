package golzh

import (
	"bufio"
	"io"
)

// bitReader reads an MSB-first bit stream.
// Past the end of the input it supplies zero bits, as LHA does, but it
// records an error once far more padding than any valid stream needs has
// been consumed.
type bitReader struct {
	r   io.ByteReader
	buf uint64 // valid bits are left-aligned
	n   uint   // number of valid bits in buf
	pad int    // number of zero bytes supplied past EOF
	err error
}

func newBitReader(r io.Reader) *bitReader {
	br, ok := r.(io.ByteReader)
	if !ok {
		br = bufio.NewReader(r)
	}
	return &bitReader{r: br}
}

func (b *bitReader) fill() {
	for b.n <= 56 {
		c, err := b.r.ReadByte()
		if err != nil {
			if err != io.EOF {
				if b.err == nil {
					b.err = err
				}
			} else {
				b.pad++
				if b.pad > 64 && b.err == nil {
					b.err = io.ErrUnexpectedEOF
				}
			}
			c = 0
		}
		b.buf |= uint64(c) << (56 - b.n)
		b.n += 8
	}
}

// peek returns the next n bits (n <= 32) without consuming them.
func (b *bitReader) peek(n uint) uint32 {
	if b.n < n {
		b.fill()
	}
	return uint32(b.buf >> (64 - n))
}

func (b *bitReader) skip(n uint) {
	if b.n < n {
		b.fill()
	}
	b.buf <<= n
	b.n -= n
}

// bits reads n bits (n <= 32).
func (b *bitReader) bits(n uint) uint32 {
	if n == 0 {
		return 0
	}
	v := b.peek(n)
	b.skip(n)
	return v
}

func (b *bitReader) bit() uint32 {
	return b.bits(1)
}

// bitWriter writes an MSB-first bit stream.
type bitWriter struct {
	w   io.Writer
	buf uint64
	n   uint
	out []byte
	err error
}

func newBitWriter(w io.Writer) *bitWriter {
	return &bitWriter{w: w, out: make([]byte, 0, 4096)}
}

// putBits writes the low n bits of v (n <= 32).
func (b *bitWriter) putBits(n uint, v uint32) {
	if n == 0 {
		return
	}
	b.buf |= uint64(v&(1<<n-1)) << (64 - b.n - n)
	b.n += n
	for b.n >= 8 {
		b.out = append(b.out, byte(b.buf>>56))
		b.buf <<= 8
		b.n -= 8
	}
	if len(b.out) >= 4096 {
		b.flushOut()
	}
}

func (b *bitWriter) flushOut() {
	if b.err == nil && len(b.out) > 0 {
		_, b.err = b.w.Write(b.out)
	}
	b.out = b.out[:0]
}

// flush pads the last byte with zero bits and writes all pending output.
func (b *bitWriter) flush() error {
	if b.n > 0 {
		b.out = append(b.out, byte(b.buf>>56))
		b.buf = 0
		b.n = 0
	}
	b.flushOut()
	return b.err
}
