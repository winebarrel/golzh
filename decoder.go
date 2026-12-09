package golzh

import (
	"bufio"
	"errors"
	"io"
)

// ErrCorrupt is returned when compressed data is malformed.
var ErrCorrupt = errors.New("golzh: corrupt compressed data")

// tokenDecoder decodes the next token of an LZ77 stream and passes it to
// the window as a literal or as a copy.
type tokenDecoder interface {
	decodeToken(w *lzWindow) error
}

// lzWindow is the ring buffer (history) shared by all LZ decoders.
type lzWindow struct {
	buf       []byte
	mask      int
	pos       int
	remaining int64 // bytes still to be produced
	copySrc   int   // position in buf to copy from
	copyLen   int   // bytes left in the current copy
	lit       bool  // the last token was a literal (already stored in buf)
	dec       tokenDecoder
	err       error
}

func newLZWindow(dicBits uint, size int64, fill byte, dec tokenDecoder) *lzWindow {
	w := &lzWindow{
		buf:       make([]byte, 1<<dicBits),
		mask:      1<<dicBits - 1,
		remaining: size,
		dec:       dec,
	}
	if fill != 0 {
		for i := range w.buf {
			w.buf[i] = fill
		}
	}
	return w
}

func (w *lzWindow) literal(b byte) {
	w.buf[w.pos] = b
	w.pos = (w.pos + 1) & w.mask
	w.lit = true
}

// startCopy queues a copy of length bytes from absolute ring position src.
func (w *lzWindow) startCopy(src, length int) {
	w.copySrc = src & w.mask
	w.copyLen = length
}

func (w *lzWindow) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		if w.remaining <= 0 {
			if n > 0 {
				return n, nil
			}
			return 0, io.EOF
		}
		if w.err != nil {
			return n, w.err
		}
		if w.copyLen > 0 {
			k := min(w.copyLen, len(p)-n)
			if int64(k) > w.remaining {
				k = int(w.remaining)
			}
			for range k {
				b := w.buf[w.copySrc]
				w.copySrc = (w.copySrc + 1) & w.mask
				w.buf[w.pos] = b
				w.pos = (w.pos + 1) & w.mask
				p[n] = b
				n++
			}
			w.copyLen -= k
			w.remaining -= int64(k)
			continue
		}
		if err := w.dec.decodeToken(w); err != nil {
			w.err = err
			return n, err
		}
		if w.lit {
			w.lit = false
			p[n] = w.buf[(w.pos-1)&w.mask]
			n++
			w.remaining--
		}
	}
	return n, nil
}

// --- -lh4- .. -lh7- (static Huffman) ---

const (
	lhMaxMatch  = 256
	lhThreshold = 3
	lhNC        = 256 + lhMaxMatch - lhThreshold + 1 // 510
	lhCBit      = 9
	lhNT        = maxCodeLen + 3 // 19
	lhTBit      = 5
	lhMaxNP     = 17
)

func lhParams(dicBits uint) (np int, pbit uint) {
	switch {
	case dicBits <= 13:
		return 14, 4
	case dicBits == 16:
		return 17, 5
	default:
		return 16, 5
	}
}

type lhDecoder struct {
	br        *bitReader
	np        int
	pbit      uint
	blockSize int
	tTable    huffDecoder
	cTable    huffDecoder
	pTable    huffDecoder
	lens      [lhNC]uint8
}

func newLHDecoder(r io.Reader, dicBits uint, size int64) io.Reader {
	d := &lhDecoder{br: newBitReader(r)}
	d.np, d.pbit = lhParams(dicBits)
	return newLZWindow(dicBits, size, ' ', d)
}

func (d *lhDecoder) readPtLen(h *huffDecoder, nn int, nbit uint, special int) error {
	br := d.br
	n := int(br.bits(nbit))
	if n == 0 {
		c := int(br.bits(nbit))
		if c >= nn {
			return ErrCorrupt
		}
		h.setSingle(c)
		return nil
	}
	if n > nn {
		return ErrCorrupt
	}
	lens := d.lens[:nn]
	clear(lens)
	i := 0
	for i < n {
		c := br.bits(3)
		if c == 7 {
			for br.bit() == 1 {
				c++
				if c > maxCodeLen {
					return ErrCorrupt
				}
			}
		}
		lens[i] = uint8(c)
		i++
		if i == special {
			z := int(br.bits(2))
			for ; z > 0 && i < nn; z-- {
				lens[i] = 0
				i++
			}
		}
	}
	return h.init(lens)
}

func (d *lhDecoder) readCLen() error {
	br := d.br
	n := int(br.bits(lhCBit))
	if n == 0 {
		c := int(br.bits(lhCBit))
		if c >= lhNC {
			return ErrCorrupt
		}
		d.cTable.setSingle(c)
		return nil
	}
	if n > lhNC {
		return ErrCorrupt
	}
	lens := d.lens[:lhNC]
	clear(lens)
	i := 0
	for i < n {
		c, err := d.tTable.decode(br)
		if err != nil {
			return err
		}
		if c <= 2 {
			var count int
			switch c {
			case 0:
				count = 1
			case 1:
				count = int(br.bits(4)) + 3
			default:
				count = int(br.bits(lhCBit)) + 20
			}
			if i+count > lhNC {
				return ErrCorrupt
			}
			i += count // lens are already zero
		} else {
			lens[i] = uint8(c - 2)
			i++
		}
	}
	return d.cTable.init(lens)
}

func (d *lhDecoder) readBlockHeader() error {
	d.blockSize = int(d.br.bits(16))
	if d.blockSize == 0 {
		d.blockSize = 1 << 16 // LHA's 16-bit counter wraps around
	}
	if err := d.readPtLen(&d.tTable, lhNT, lhTBit, 3); err != nil {
		return err
	}
	if err := d.readCLen(); err != nil {
		return err
	}
	return d.readPtLen(&d.pTable, d.np, d.pbit, -1)
}

func (d *lhDecoder) decodeToken(w *lzWindow) error {
	if d.blockSize == 0 {
		if err := d.readBlockHeader(); err != nil {
			return err
		}
	}
	d.blockSize--
	c, err := d.cTable.decode(d.br)
	if err != nil {
		return err
	}
	if c < 256 {
		w.literal(byte(c))
		return d.br.err
	}
	length := c - 256 + lhThreshold
	j, err := d.pTable.decode(d.br)
	if err != nil {
		return err
	}
	if j > 1 {
		j = 1<<(j-1) + int(d.br.bits(uint(j-1)))
	}
	w.startCopy(w.pos-j-1, length)
	return d.br.err
}

// --- -lh1- (adaptive Huffman, LZHUF) ---

const (
	lh1MaxMatch = 60
	lh1NChar    = 256 - lhThreshold + 1 + lh1MaxMatch // 314
	lh1T        = lh1NChar*2 - 1                      // 627
	lh1R        = lh1T - 1                            // root
	lh1MaxFreq  = 0x8000
)

// lh1 position codes: the upper 6 bits of the offset use a fixed code.
var lh1PosLengths = func() []uint8 {
	l := make([]uint8, 64)
	for i := range l {
		switch {
		case i < 1:
			l[i] = 3
		case i < 4:
			l[i] = 4
		case i < 12:
			l[i] = 5
		case i < 24:
			l[i] = 6
		case i < 48:
			l[i] = 7
		default:
			l[i] = 8
		}
	}
	return l
}()

type lh1Decoder struct {
	br   *bitReader
	freq [lh1T + 1]int
	prnt [lh1T + lh1NChar]int
	son  [lh1T]int
	pos  huffDecoder
}

func newLH1Decoder(r io.Reader, size int64) io.Reader {
	d := &lh1Decoder{br: newBitReader(r)}
	d.startHuff()
	if err := d.pos.init(lh1PosLengths); err != nil {
		panic(err)
	}
	return newLZWindow(12, size, ' ', d)
}

func (d *lh1Decoder) startHuff() {
	for i := range lh1NChar {
		d.freq[i] = 1
		d.son[i] = i + lh1T
		d.prnt[i+lh1T] = i
	}
	i, j := 0, lh1NChar
	for j <= lh1R {
		d.freq[j] = d.freq[i] + d.freq[i+1]
		d.son[j] = i
		d.prnt[i] = j
		d.prnt[i+1] = j
		i += 2
		j++
	}
	d.freq[lh1T] = 0xffff
	d.prnt[lh1R] = 0
}

func (d *lh1Decoder) reconst() {
	j := 0
	for i := range lh1T {
		if d.son[i] >= lh1T {
			d.freq[j] = (d.freq[i] + 1) / 2
			d.son[j] = d.son[i]
			j++
		}
	}
	for i, j := 0, lh1NChar; j < lh1T; i, j = i+2, j+1 {
		f := d.freq[i] + d.freq[i+1]
		d.freq[j] = f
		k := j - 1
		for f < d.freq[k] {
			k--
		}
		k++
		copy(d.freq[k+1:j+1], d.freq[k:j])
		d.freq[k] = f
		copy(d.son[k+1:j+1], d.son[k:j])
		d.son[k] = i
	}
	for i := range lh1T {
		k := d.son[i]
		if k >= lh1T {
			d.prnt[k] = i
		} else {
			d.prnt[k] = i
			d.prnt[k+1] = i
		}
	}
}

func (d *lh1Decoder) update(c int) {
	if d.freq[lh1R] == lh1MaxFreq {
		d.reconst()
	}
	c = d.prnt[c+lh1T]
	for {
		d.freq[c]++
		k := d.freq[c]
		l := c + 1
		if k > d.freq[l] {
			for k > d.freq[l+1] {
				l++
			}
			d.freq[c] = d.freq[l]
			d.freq[l] = k

			i := d.son[c]
			d.prnt[i] = l
			if i < lh1T {
				d.prnt[i+1] = l
			}
			j := d.son[l]
			d.son[l] = i
			d.prnt[j] = c
			if j < lh1T {
				d.prnt[j+1] = c
			}
			d.son[c] = j
			c = l
		}
		c = d.prnt[c]
		if c == 0 {
			break
		}
	}
}

func (d *lh1Decoder) decodeToken(w *lzWindow) error {
	c := d.son[lh1R]
	for c < lh1T {
		c += int(d.br.bit())
		c = d.son[c]
	}
	c -= lh1T
	d.update(c)
	if c < 256 {
		w.literal(byte(c))
		return d.br.err
	}
	length := c - 256 + lhThreshold
	hi, err := d.pos.decode(d.br)
	if err != nil {
		return err
	}
	p := hi<<6 | int(d.br.bits(6))
	w.startCopy(w.pos-p-1, length)
	return d.br.err
}

// --- -lzs- (LArc) ---

type lzsDecoder struct {
	br *bitReader
}

func newLZSDecoder(r io.Reader, size int64) io.Reader {
	w := newLZWindow(11, size, ' ', &lzsDecoder{br: newBitReader(r)})
	w.pos = 2048 - 17
	return w
}

func (d *lzsDecoder) decodeToken(w *lzWindow) error {
	if d.br.bit() == 1 {
		w.literal(byte(d.br.bits(8)))
	} else {
		pos := int(d.br.bits(11))
		length := int(d.br.bits(4)) + 2
		w.startCopy(pos, length)
	}
	return d.br.err
}

// --- -lz5- (LArc) ---

type lz5Decoder struct {
	r      io.ByteReader
	flags  byte
	nflags int
}

func newLZ5Decoder(r io.Reader, size int64) io.Reader {
	br, ok := r.(io.ByteReader)
	if !ok {
		br = bufio.NewReader(r)
	}
	w := newLZWindow(12, size, 0, &lz5Decoder{r: br})
	p := w.buf
	k := 0
	for i := range 256 {
		for range 13 {
			p[k] = byte(i)
			k++
		}
	}
	for i := range 256 {
		p[k] = byte(i)
		k++
	}
	for i := range 256 {
		p[k] = byte(255 - i)
		k++
	}
	k += 128 // zeros
	for range 110 {
		p[k] = ' '
		k++
	}
	// the final 18 bytes stay zero
	w.pos = 4096 - 18
	return w
}

func (d *lz5Decoder) readByte() (byte, error) {
	b, err := d.r.ReadByte()
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return b, err
}

func (d *lz5Decoder) decodeToken(w *lzWindow) error {
	if d.nflags == 0 {
		b, err := d.readByte()
		if err != nil {
			return err
		}
		d.flags = b
		d.nflags = 8
	}
	flag := d.flags & 1
	d.flags >>= 1
	d.nflags--
	b1, err := d.readByte()
	if err != nil {
		return err
	}
	if flag == 1 {
		w.literal(b1)
		return nil
	}
	b2, err := d.readByte()
	if err != nil {
		return err
	}
	pos := int(b1) | int(b2&0xf0)<<4
	length := int(b2&0x0f) + 3
	w.startCopy(pos, length)
	return nil
}
