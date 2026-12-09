package golzh

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"
)

// ErrChecksum is returned when the CRC of extracted data does not match.
var ErrChecksum = errors.New("golzh: checksum error")

const maxExtTotal = 1 << 20

// Reader provides sequential access to the entries of an LHA archive.
// Like archive/tar, call Next to advance to an entry, then read its
// contents from the Reader.
type Reader struct {
	// NameDecoder converts file names stored in the archive to strings.
	// If nil, DecodeNameAuto is used (UTF-8, or else Shift_JIS).
	NameDecoder func([]byte) (string, error)

	r       *bufio.Reader
	started bool
	err     error

	hdr  *Header
	lim  *io.LimitedReader // compressed data of the current entry
	data io.Reader         // decompressed data of the current entry
	crc  uint16
	n    int64
}

// NewReader creates a Reader reading from r. Data preceding the first
// header, such as a self-extracting stub, is skipped.
func NewReader(r io.Reader) *Reader {
	return &Reader{r: bufio.NewReaderSize(r, 64<<10)}
}

// Next advances to the next entry. It returns io.EOF at the end of the
// archive.
func (r *Reader) Next() (*Header, error) {
	if r.err != nil {
		return nil, r.err
	}
	h, err := r.next()
	if err != nil {
		r.err = err
		return nil, err
	}
	return h, nil
}

func (r *Reader) next() (*Header, error) {
	if r.lim != nil {
		if _, err := io.Copy(io.Discard, r.lim); err != nil {
			return nil, err
		}
		if r.lim.N > 0 {
			return nil, io.ErrUnexpectedEOF
		}
	}
	r.hdr, r.lim, r.data = nil, nil, nil
	if !r.started {
		r.started = true
		if err := r.skipToHeader(); err != nil {
			return nil, err
		}
	}
	raw, err := r.readHeader()
	if err != nil {
		return nil, err
	}
	h, err := r.finishHeader(raw)
	if err != nil {
		return nil, err
	}
	r.hdr = h
	r.lim = &io.LimitedReader{R: r.r, N: h.CompressedSize}
	r.crc, r.n = 0, 0
	if h.Method == MethodLHD {
		r.data = eofReader{}
	} else if d, err := NewDecompressor(r.lim, h.Method, h.Size); err != nil {
		r.data = errReader{err}
	} else {
		r.data = d
	}
	return h, nil
}

// Read reads the decompressed data of the current entry. At the end of
// the entry it verifies the CRC and returns ErrChecksum on mismatch.
func (r *Reader) Read(p []byte) (int, error) {
	if r.data == nil {
		if r.err != nil {
			return 0, r.err
		}
		return 0, io.EOF
	}
	n, err := r.data.Read(p)
	r.crc = UpdateCRC16(r.crc, p[:n])
	r.n += int64(n)
	if err == io.EOF {
		if r.n != r.hdr.Size {
			err = io.ErrUnexpectedEOF
		} else if r.hdr.Method != MethodLHD && r.crc != r.hdr.CRC {
			err = fmt.Errorf("%w: %s", ErrChecksum, r.hdr.Name)
		}
	}
	if err != nil && err != io.EOF && r.lim != nil {
		r.data = errReader{err}
	}
	return n, err
}

type eofReader struct{}

func (eofReader) Read([]byte) (int, error) { return 0, io.EOF }

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// validHeaderAt reports whether b plausibly starts with a header.
// complete is false when more bytes are needed to decide.
func validHeaderAt(b []byte) (valid, complete bool) {
	if len(b) < 22 {
		return false, false
	}
	if b[2] != '-' || b[3] != 'l' || b[6] != '-' {
		return false, true
	}
	switch b[20] {
	case 0, 1:
		size := int(b[0]) + 2
		if size < 24 {
			return false, true
		}
		if len(b) < size {
			return false, false
		}
		var sum byte
		for _, c := range b[2:size] {
			sum += c
		}
		return sum == b[1], true
	case 2:
		return binary.LittleEndian.Uint16(b) >= 26, true
	case 3:
		return binary.LittleEndian.Uint16(b) == 4, true
	}
	return false, true
}

// skipToHeader skips data (such as a self-extractor) before the first header.
func (r *Reader) skipToHeader() error {
	for {
		buf, err := r.r.Peek(r.r.Size())
		if err != nil && err != io.EOF {
			return err
		}
		atEOF := err == io.EOF
		if len(buf) == 0 || buf[0] == 0 {
			return nil // empty archive; readHeader reports io.EOF
		}
		skip := len(buf)
		found := false
		for i := range buf {
			valid, complete := validHeaderAt(buf[i:])
			if valid {
				skip, found = i, true
				break
			}
			if !complete && !atEOF {
				skip = i
				break
			}
		}
		if found {
			_, err := r.r.Discard(skip)
			return err
		}
		if atEOF {
			return fmt.Errorf("%w: no LHA header found", ErrHeader)
		}
		if _, err := r.r.Discard(skip); err != nil {
			return err
		}
	}
}

func (r *Reader) readFull(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(r.r, b); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return b, nil
}

func (r *Reader) readHeader() (*rawHeader, error) {
	first, err := r.r.Peek(1)
	if len(first) == 0 {
		if err == io.EOF {
			return nil, io.EOF
		}
		return nil, err
	}
	if first[0] == 0 {
		return nil, io.EOF // end-of-archive marker
	}
	base, err := r.r.Peek(22)
	if err != nil {
		if err == io.EOF {
			return nil, fmt.Errorf("%w: truncated", ErrHeader)
		}
		return nil, err
	}
	le := binary.LittleEndian
	level := int(base[20])
	var buf []byte
	switch level {
	case 0, 1:
		size := int(base[0]) + 2
		if size < 24 {
			return nil, ErrHeader
		}
		if buf, err = r.readFull(size); err != nil {
			return nil, err
		}
		var sum byte
		for _, c := range buf[2:] {
			sum += c
		}
		if sum != buf[1] {
			return nil, fmt.Errorf("%w: header checksum mismatch", ErrHeader)
		}
	case 2:
		size := int(le.Uint16(base))
		if size < 26 {
			return nil, ErrHeader
		}
		if buf, err = r.readFull(size); err != nil {
			return nil, err
		}
	case 3:
		if le.Uint16(base) != 4 {
			return nil, ErrHeader
		}
		b, err := r.r.Peek(32)
		if err != nil {
			return nil, fmt.Errorf("%w: truncated", ErrHeader)
		}
		size := le.Uint32(b[24:])
		if size < 32 || size > maxExtTotal {
			return nil, ErrHeader
		}
		if buf, err = r.readFull(int(size)); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: unknown header level %d", ErrHeader, level)
	}

	raw := &rawHeader{}
	h := &raw.h
	h.Level = level
	h.Method = string(buf[2:7])
	h.CompressedSize = int64(le.Uint32(buf[7:]))
	h.Size = int64(le.Uint32(buf[11:]))
	h.UID, h.GID = -1, -1
	hasSize64 := false

	switch level {
	case 0, 1:
		h.ModTime = dosTimeToTime(le.Uint32(buf[15:]))
		if level == 0 {
			h.Attr = buf[19]
		}
		nl := int(buf[21])
		if 24+nl > len(buf) {
			return nil, ErrHeader
		}
		raw.name = buf[22 : 22+nl]
		h.CRC = le.Uint16(buf[22+nl:])
		ext := buf[24+nl:]
		if level == 0 {
			if len(ext) >= 1 {
				h.OS = ext[0]
			}
			if len(ext) >= 12 && (ext[0] == OSUnix || ext[0] == OSOS9_68K) {
				h.ModTime = time.Unix(int64(le.Uint32(ext[2:])), 0)
				raw.unixMode = le.Uint16(ext[6:])
				h.hasUnixMode = true
				h.UID = int(le.Uint16(ext[8:]))
				h.GID = int(le.Uint16(ext[10:]))
			}
			break
		}
		if len(ext) < 3 {
			return nil, ErrHeader
		}
		h.OS = ext[0]
		next := int(le.Uint16(buf[len(buf)-2:]))
		var total int64
		for next != 0 {
			if next < 3 || total+int64(next) > maxExtTotal {
				return nil, ErrHeader
			}
			e, err := r.readFull(next)
			if err != nil {
				return nil, err
			}
			raw.parseExt(e[0], e[1:next-2])
			if e[0] == extFileSize {
				hasSize64 = true
			}
			total += int64(next)
			next = int(le.Uint16(e[next-2:]))
		}
		if !hasSize64 {
			h.CompressedSize -= total
			if h.CompressedSize < 0 {
				return nil, ErrHeader
			}
		}
	case 2, 3:
		h.ModTime = time.Unix(int64(le.Uint32(buf[15:])), 0)
		h.CRC = le.Uint16(buf[21:])
		h.OS = buf[23]
		var err error
		var crcOff int
		if level == 2 {
			buf, crcOff, err = raw.parseExtChain(buf, 26, int(le.Uint16(buf[24:])), 2, r.readFull)
		} else {
			buf, crcOff, err = raw.parseExtChain(buf, 32, int(le.Uint32(buf[28:])), 4, r.readFull)
		}
		if err != nil {
			return nil, err
		}
		if crcOff >= 0 {
			want := le.Uint16(buf[crcOff:])
			buf[crcOff], buf[crcOff+1] = 0, 0
			if ChecksumCRC16(buf) != want {
				return nil, fmt.Errorf("%w: header CRC mismatch", ErrHeader)
			}
		}
	}
	if h.Size < 0 || h.CompressedSize < 0 {
		return nil, ErrHeader
	}
	// LHark (DOS) writes its own, incompatible format as -lh7-.
	if level == 1 && h.OS == osLHark && h.Method == MethodLH7 {
		h.Method = methodLK7
	}
	return raw, nil
}

func (r *Reader) finishHeader(raw *rawHeader) (*Header, error) {
	h := raw.h
	if h.hasUnixMode {
		m := raw.unixMode
		if h.OS == OSOS9_68K {
			m = os9ToUnixMode(m)
		}
		h.Mode = unixModeToFileMode(m)
	}
	var parts []string
	for _, src := range [][]byte{raw.dir, raw.name} {
		for _, c := range splitRawPath(src) {
			s, err := decodeComponent(c, r.NameDecoder)
			if err != nil {
				return nil, err
			}
			parts = append(parts, s)
		}
	}
	name := strings.Join(parts, "/")

	if h.Mode&fs.ModeSymlink != 0 {
		if i := strings.IndexByte(name, '|'); i >= 0 {
			name, h.Linkname = name[:i], name[i+1:]
		}
	}
	if !h.hasUnixMode {
		switch {
		case h.Method == MethodLHD || h.Attr&0x10 != 0:
			h.Mode = fs.ModeDir | 0o755
		case h.Attr&0x01 != 0:
			h.Mode = 0o444
		default:
			h.Mode = 0o644
		}
	}
	if h.Method == MethodLHD && h.Mode&fs.ModeSymlink == 0 {
		h.Mode |= fs.ModeDir
	}
	if h.IsDir() {
		name = strings.TrimSuffix(name, "/") + "/"
	}
	h.Name = name
	return &h, nil
}
