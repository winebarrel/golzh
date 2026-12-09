package golzh

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"
)

// ErrWriteAfterClose is returned when writing to a closed Writer.
var ErrWriteAfterClose = errors.New("golzh: write after close")

// Writer creates an LHA archive.
//
// Because an LHA header stores the compressed size and CRC before the data,
// the compressed data of each entry is held in memory until the entry is
// finished. If compression does not reduce the size, the entry is stored
// with -lh0- instead.
type Writer struct {
	// Level is the header level to write (0, 1 or 2). The default is 2.
	Level int
	// Method is the default compression method for entries whose Header
	// does not specify one. The default is -lh5-.
	Method string
	// NameEncoder converts names to bytes stored in the archive.
	// If nil, names are stored as UTF-8.
	NameEncoder func(string) ([]byte, error)
	// OS is the OS identifier stored in headers. The default is 'U'.
	OS byte

	w      io.Writer
	cur    *entryWriter
	closed bool
	err    error
}

// NewWriter creates a Writer writing to w.
func NewWriter(w io.Writer) *Writer {
	return &Writer{w: w, Level: 2, Method: MethodLH5, OS: OSUnix}
}

type entryWriter struct {
	w      *Writer
	hdr    Header
	buf    bytes.Buffer
	comp   io.WriteCloser
	crc    crcWriter
	closed bool
}

func (e *entryWriter) Write(p []byte) (int, error) {
	if e.closed {
		return 0, ErrWriteAfterClose
	}
	if e.comp == nil {
		if len(p) == 0 {
			return 0, nil
		}
		return 0, fmt.Errorf("golzh: %s cannot have data", e.hdr.Name)
	}
	n, err := e.comp.Write(p)
	e.crc.update(p[:n])
	return n, err
}

// Create adds an entry described by h and returns a writer for its data.
// The entry is completed by the next call to Create, Flush or Close.
// Name, ModTime and Mode are used from h; Size and CRC are computed.
func (w *Writer) Create(h *Header) (io.Writer, error) {
	if err := w.Flush(); err != nil {
		return nil, err
	}
	if w.closed {
		return nil, ErrWriteAfterClose
	}
	e := &entryWriter{w: w, hdr: *h}
	hd := &e.hdr
	hd.Name = strings.TrimLeft(strings.ReplaceAll(hd.Name, `\`, "/"), "/")
	if hd.Name == "" {
		return nil, errors.New("golzh: empty name")
	}
	if hd.ModTime.IsZero() {
		hd.ModTime = time.Now()
	}
	switch {
	case hd.Mode&fs.ModeSymlink != 0 || hd.Linkname != "":
		hd.Mode |= fs.ModeSymlink
		if hd.Mode.Perm() == 0 {
			hd.Mode |= 0o777
		}
		hd.Method = MethodLHD
	case hd.Mode.IsDir() || strings.HasSuffix(hd.Name, "/") || hd.Method == MethodLHD:
		hd.Mode |= fs.ModeDir
		if hd.Mode.Perm() == 0 {
			hd.Mode |= 0o755
		}
		hd.Method = MethodLHD
		hd.Name = strings.TrimSuffix(hd.Name, "/") + "/"
	default:
		if hd.Mode.Type() != 0 {
			return nil, fmt.Errorf("golzh: unsupported file type %v", hd.Mode.Type())
		}
		if hd.Mode.Perm() == 0 {
			hd.Mode |= 0o644
		}
		if hd.Method == "" {
			hd.Method = w.Method
		}
		comp, err := NewCompressor(&e.buf, hd.Method)
		if err != nil {
			return nil, err
		}
		e.comp = comp
	}
	w.cur = e
	return e, nil
}

// Flush completes the current entry and writes it to the underlying writer.
func (w *Writer) Flush() error {
	if w.err != nil {
		return w.err
	}
	e := w.cur
	if e == nil {
		return nil
	}
	w.cur = nil
	e.closed = true
	if err := w.finish(e); err != nil {
		w.err = err
		return err
	}
	return nil
}

func (w *Writer) finish(e *entryWriter) error {
	h := &e.hdr
	if e.comp != nil {
		if err := e.comp.Close(); err != nil {
			return err
		}
	}
	data := e.buf.Bytes()
	if e.comp != nil {
		h.Size = e.crc.size
		h.CRC = e.crc.crc
		if h.Method != MethodLH0 && int64(len(data)) >= h.Size {
			// Compression did not help: store the original data instead.
			orig, err := decompressAll(data, h.Method, h.Size)
			if err != nil {
				return err
			}
			h.Method = MethodLH0
			data = orig
		}
	} else {
		h.Size, h.CRC = 0, 0
	}
	h.CompressedSize = int64(len(data))
	hdr, err := w.encodeHeader(h)
	if err != nil {
		return err
	}
	if _, err := w.w.Write(hdr); err != nil {
		return err
	}
	_, err = w.w.Write(data)
	return err
}

func decompressAll(data []byte, method string, size int64) ([]byte, error) {
	r, err := NewDecompressor(bytes.NewReader(data), method, size)
	if err != nil {
		return nil, err
	}
	out := make([]byte, size)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Close completes the current entry and writes the end-of-archive marker.
// It does not close the underlying writer.
func (w *Writer) Close() error {
	if w.closed {
		return w.err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	w.closed = true
	if _, err := w.w.Write([]byte{0}); err != nil {
		w.err = err
		return err
	}
	return nil
}

func (w *Writer) encodeName(s string) ([]byte, error) {
	if w.NameEncoder == nil {
		return []byte(s), nil
	}
	return w.NameEncoder(s)
}

// splitName returns the encoded directory components and file name.
//
// A symbolic link is stored as "name|target", split at the last '/' like
// LHa for UNIX does, so a target containing '/' spills into the directory
// components.
func (w *Writer) splitName(h *Header) (dirs [][]byte, name []byte, err error) {
	var parts []string
	for _, c := range strings.Split(h.Name, "/") {
		if c != "" {
			parts = append(parts, c)
		}
	}
	if h.IsDir() {
		// Directories are stored as a directory path with an empty name.
		parts = append(parts, "")
	}
	if h.Linkname != "" {
		target := strings.Split(h.Linkname, "/")
		parts[len(parts)-1] += "|" + target[0]
		parts = append(parts, target[1:]...)
	}
	enc := make([][]byte, len(parts))
	for i, c := range parts {
		if c == "" {
			continue
		}
		if enc[i], err = w.encodeName(c); err != nil {
			return nil, nil, err
		}
	}
	return enc[:len(enc)-1], enc[len(enc)-1], nil
}

type extHeader struct {
	typ  byte
	data []byte
}

func (w *Writer) unixExts(h *Header) []extHeader {
	le := binary.LittleEndian
	perm := le.AppendUint16(nil, fileModeToUnixMode(h.Mode))
	exts := []extHeader{{extUnixPerm, perm}}
	if h.UID >= 0 && h.GID >= 0 && (h.UID > 0 || h.GID > 0) {
		ids := le.AppendUint16(nil, uint16(h.GID))
		ids = le.AppendUint16(ids, uint16(h.UID))
		exts = append(exts, extHeader{extUnixGIDUID, ids})
	}
	if h.Gname != "" {
		exts = append(exts, extHeader{extUnixGroup, []byte(h.Gname)})
	}
	if h.Uname != "" {
		exts = append(exts, extHeader{extUnixUser, []byte(h.Uname)})
	}
	return exts
}

// appendExts appends extended headers, each followed by the size of the
// next one, and returns the size of the first.
func appendExts(b []byte, exts []extHeader) ([]byte, int) {
	le := binary.LittleEndian
	for i, e := range exts {
		b = append(b, e.typ)
		b = append(b, e.data...)
		next := 0
		if i+1 < len(exts) {
			next = len(exts[i+1].data) + 3
		}
		b = le.AppendUint16(b, uint16(next))
	}
	if len(exts) == 0 {
		return b, 0
	}
	return b, len(exts[0].data) + 3
}

func (w *Writer) encodeHeader(h *Header) ([]byte, error) {
	if len(h.Method) != 5 {
		return nil, fmt.Errorf("golzh: invalid method %q", h.Method)
	}
	dirs, name, err := w.splitName(h)
	if err != nil {
		return nil, err
	}
	osID := w.OS
	if h.OS != 0 {
		osID = h.OS
	}
	h.OS = osID
	le := binary.LittleEndian
	fits32 := h.Size <= 0xffffffff && h.CompressedSize <= 0xffffffff

	switch w.Level {
	case 0, 1:
		if !fits32 {
			return nil, fmt.Errorf("golzh: %s is too large for header level %d", h.Name, w.Level)
		}
		var exts []extHeader
		var base []byte
		if w.Level == 0 {
			parts := dirs
			if len(name) > 0 {
				parts = append(parts, name)
			}
			base = bytes.Join(parts, []byte{'\\'})
			if h.IsDir() {
				base = append(base, '\\')
			}
		} else {
			base = name
			if len(dirs) > 0 {
				d := bytes.Join(dirs, []byte{0xff})
				exts = append(exts, extHeader{extDirectory, append(d, 0xff)})
			}
			if len(base) > 230 {
				exts = append(exts, extHeader{extFilename, base})
				base = nil
			}
			exts = append(exts, w.unixExts(h)...)
			mt := le.AppendUint32(nil, uint32(h.ModTime.Unix()))
			exts = append(exts, extHeader{extUnixMtime, mt})
		}
		var extTotal int64
		for _, e := range exts {
			extTotal += int64(len(e.data) + 3)
		}
		if h.CompressedSize+extTotal > 0xffffffff {
			return nil, fmt.Errorf("golzh: %s is too large for header level 1", h.Name)
		}
		b := make([]byte, 22, 64+len(base))
		copy(b[2:], h.Method)
		le.PutUint32(b[7:], uint32(h.CompressedSize+extTotal))
		le.PutUint32(b[11:], uint32(h.Size))
		le.PutUint32(b[15:], timeToDOSTime(h.ModTime))
		if w.Level == 0 {
			b[19] = h.Attr
			if h.IsDir() {
				b[19] |= 0x10
			}
		} else {
			b[19] = 0x20
		}
		b[20] = byte(w.Level)
		b[21] = byte(len(base))
		b = append(b, base...)
		b = le.AppendUint16(b, h.CRC)
		if w.Level == 0 {
			// Unix extended area
			b = append(b, OSUnix, 0)
			b = le.AppendUint32(b, uint32(h.ModTime.Unix()))
			b = le.AppendUint16(b, fileModeToUnixMode(h.Mode))
			b = le.AppendUint16(b, uint16(max(h.UID, 0)))
			b = le.AppendUint16(b, uint16(max(h.GID, 0)))
		} else {
			b = append(b, osID)
			first := 0
			if len(exts) > 0 {
				first = len(exts[0].data) + 3
			}
			b = le.AppendUint16(b, uint16(first))
		}
		if len(b)-2 > 255 {
			return nil, fmt.Errorf("golzh: name too long for header level %d: %s", w.Level, h.Name)
		}
		b[0] = byte(len(b) - 2)
		var sum byte
		for _, c := range b[2:] {
			sum += c
		}
		b[1] = sum
		b, _ = appendExts(b, exts)
		return b, nil

	case 2:
		exts := []extHeader{{extCommon, []byte{0, 0}}}
		if len(name) > 0 {
			exts = append(exts, extHeader{extFilename, name})
		}
		if len(dirs) > 0 {
			d := bytes.Join(dirs, []byte{0xff})
			exts = append(exts, extHeader{extDirectory, append(d, 0xff)})
		}
		if h.Comment != "" {
			exts = append(exts, extHeader{extComment, []byte(h.Comment)})
		}
		if !fits32 {
			sz := le.AppendUint64(nil, uint64(h.CompressedSize))
			sz = le.AppendUint64(sz, uint64(h.Size))
			exts = append(exts, extHeader{extFileSize, sz})
		}
		exts = append(exts, w.unixExts(h)...)
		for _, e := range exts {
			if len(e.data)+3 > 0xffff {
				return nil, fmt.Errorf("golzh: header field too long: %s", h.Name)
			}
		}

		b := make([]byte, 26, 256)
		copy(b[2:], h.Method)
		if fits32 {
			le.PutUint32(b[7:], uint32(h.CompressedSize))
			le.PutUint32(b[11:], uint32(h.Size))
		}
		le.PutUint32(b[15:], uint32(h.ModTime.Unix()))
		b[19] = 0x20
		b[20] = 2
		le.PutUint16(b[21:], h.CRC)
		b[23] = osID
		var first int
		b, first = appendExts(b, exts)
		le.PutUint16(b[24:], uint16(first))
		if len(b)&0xff == 0 {
			// A header size whose low byte is zero would look like the
			// end-of-archive marker to some readers.
			b = append(b, 0)
		}
		if len(b) > 0xffff {
			return nil, fmt.Errorf("golzh: header too long: %s", h.Name)
		}
		le.PutUint16(b, uint16(len(b)))
		// The common header (the first extended header) holds the CRC
		// of the whole header.
		le.PutUint16(b[27:], ChecksumCRC16(b))
		return b, nil
	}
	return nil, fmt.Errorf("golzh: unsupported header level %d", w.Level)
}
