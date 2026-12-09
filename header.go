package golzh

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/japanese"
)

// ErrHeader is returned when an archive header is malformed.
var ErrHeader = errors.New("golzh: invalid header")

// OS identifiers stored in headers.
const (
	OSGeneric byte = 0
	OSMSDOS   byte = 'M'
	OSUnix    byte = 'U'
	OSWin32   byte = 'w'
	OSJava    byte = 'J'
	OSMacOS   byte = 'm'
	OSAmiga   byte = 'A'
	OSOS2     byte = '2'
	OSOS9     byte = '9'
	OSOS9_68K byte = 'K'

	osLHark byte = ' '
)

// Extended header types.
const (
	extCommon     = 0x00
	extFilename   = 0x01
	extDirectory  = 0x02
	extComment    = 0x3f
	extDOSAttr    = 0x40
	extWinTime    = 0x41
	extFileSize   = 0x42
	extUnixPerm   = 0x50
	extUnixGIDUID = 0x51
	extUnixGroup  = 0x52
	extUnixUser   = 0x53
	extUnixMtime  = 0x54
)

// Unix file type bits as stored in the permission extended header.
const (
	unixTypeMask = 0o170000
	unixTypeDir  = 0o040000
	unixTypeReg  = 0o100000
	unixTypeLink = 0o120000
)

// Header describes one entry of an LHA archive.
type Header struct {
	// Name is the path of the entry, with '/' as separator.
	// Directory names end with '/'.
	Name string
	// Linkname is the target of a symbolic link.
	Linkname string
	// Method is the compression method, such as "-lh5-".
	Method string
	// Size is the original (uncompressed) size.
	Size int64
	// CompressedSize is the size of the compressed data.
	CompressedSize int64
	// CRC is the CRC-16 of the original data.
	CRC uint16
	// ModTime is the modification time.
	ModTime time.Time
	// Mode holds the permission and type bits. When the archive has no
	// Unix permissions, a default is derived from the entry type.
	Mode fs.FileMode
	// UID and GID are the Unix owner ids, -1 when absent.
	UID, GID int
	// Uname and Gname are the Unix owner names.
	Uname, Gname string
	// Attr holds MS-DOS file attributes.
	Attr byte
	// OS is the identifier of the system that created the entry.
	OS byte
	// Level is the header level (0-3).
	Level int
	// Comment is the entry comment.
	Comment string

	hasUnixMode bool
}

// IsDir reports whether the entry is a directory.
func (h *Header) IsDir() bool {
	return h.Mode.IsDir() || (h.Method == MethodLHD && h.Mode&fs.ModeSymlink == 0)
}

// FileInfo returns an fs.FileInfo for the Header.
func (h *Header) FileInfo() fs.FileInfo {
	return headerFileInfo{h}
}

type headerFileInfo struct{ h *Header }

func (fi headerFileInfo) Name() string {
	return path.Base(strings.TrimSuffix(fi.h.Name, "/"))
}
func (fi headerFileInfo) Size() int64        { return fi.h.Size }
func (fi headerFileInfo) Mode() fs.FileMode  { return fi.h.Mode }
func (fi headerFileInfo) ModTime() time.Time { return fi.h.ModTime }
func (fi headerFileInfo) IsDir() bool        { return fi.h.IsDir() }
func (fi headerFileInfo) Sys() any           { return fi.h }

// FileInfoHeader creates a partially-populated Header from fi.
// For symbolic links, link is used as the link target.
func FileInfoHeader(fi fs.FileInfo, link string) (*Header, error) {
	h := &Header{
		Name:    fi.Name(),
		ModTime: fi.ModTime(),
		Mode:    fi.Mode(),
		UID:     -1,
		GID:     -1,
	}
	switch {
	case fi.Mode().IsRegular():
		h.Size = fi.Size()
	case fi.IsDir():
		h.Name += "/"
		h.Method = MethodLHD
	case fi.Mode()&fs.ModeSymlink != 0:
		h.Method = MethodLHD
		h.Linkname = link
	default:
		return nil, fmt.Errorf("golzh: unsupported file type %v for %s", fi.Mode().Type(), fi.Name())
	}
	return h, nil
}

func unixModeToFileMode(m uint16) fs.FileMode {
	mode := fs.FileMode(m & 0o777)
	if m&0o4000 != 0 {
		mode |= fs.ModeSetuid
	}
	if m&0o2000 != 0 {
		mode |= fs.ModeSetgid
	}
	if m&0o1000 != 0 {
		mode |= fs.ModeSticky
	}
	switch m & unixTypeMask {
	case unixTypeDir:
		mode |= fs.ModeDir
	case unixTypeLink:
		mode |= fs.ModeSymlink
	}
	return mode
}

func fileModeToUnixMode(mode fs.FileMode) uint16 {
	m := uint16(mode.Perm())
	if mode&fs.ModeSetuid != 0 {
		m |= 0o4000
	}
	if mode&fs.ModeSetgid != 0 {
		m |= 0o2000
	}
	if mode&fs.ModeSticky != 0 {
		m |= 0o1000
	}
	switch {
	case mode.IsDir():
		m |= unixTypeDir
	case mode&fs.ModeSymlink != 0:
		m |= unixTypeLink
	default:
		m |= unixTypeReg
	}
	return m
}

// MS-DOS date and time.

func dosTimeToTime(v uint32) time.Time {
	t := v & 0xffff
	d := v >> 16
	return time.Date(int(d>>9)+1980, time.Month(d>>5&15), int(d&31),
		int(t>>11), int(t>>5&63), int(t&31)*2, 0, time.Local)
}

func timeToDOSTime(t time.Time) uint32 {
	t = t.Local()
	y := t.Year()
	if y < 1980 {
		return 1<<5 | 1 // 1980-01-01 00:00:00
	}
	if y > 2107 {
		y = 2107
	}
	d := uint32(y-1980)<<9 | uint32(t.Month())<<5 | uint32(t.Day())
	tm := uint32(t.Hour())<<11 | uint32(t.Minute())<<5 | uint32(t.Second()/2)
	return d<<16 | tm
}

// Windows FILETIME: 100ns intervals since 1601-01-01.
func filetimeToTime(v uint64) time.Time {
	const epochDiff = 116444736000000000 // 1601 to 1970 in 100ns units
	if v < epochDiff {
		return time.Time{}
	}
	v -= epochDiff
	return time.Unix(int64(v/1e7), int64(v%1e7)*100)
}

// rawHeader holds a header as read, before names are decoded.
type rawHeader struct {
	h        Header
	name     []byte
	dir      []byte
	unixTime bool // a Unix or Windows time was found
	unixMode uint16
}

func (r *rawHeader) parseExt(typ byte, data []byte) {
	h := &r.h
	le := binary.LittleEndian
	switch typ {
	case extFilename:
		r.name = append([]byte(nil), data...)
	case extDirectory:
		r.dir = append([]byte(nil), data...)
	case extComment:
		h.Comment = string(data)
	case extDOSAttr:
		if len(data) >= 1 {
			h.Attr = data[0]
		}
	case extWinTime:
		if len(data) >= 24 {
			if t := filetimeToTime(le.Uint64(data[8:])); !t.IsZero() {
				h.ModTime = t
				r.unixTime = true
			}
		}
	case extFileSize:
		if len(data) >= 16 {
			h.CompressedSize = int64(le.Uint64(data))
			h.Size = int64(le.Uint64(data[8:]))
		}
	case extUnixPerm:
		if len(data) >= 2 {
			r.unixMode = le.Uint16(data)
			h.hasUnixMode = true
		}
	case extUnixGIDUID:
		if len(data) >= 4 {
			h.GID = int(le.Uint16(data))
			h.UID = int(le.Uint16(data[2:]))
		}
	case extUnixGroup:
		h.Gname = string(data)
	case extUnixUser:
		h.Uname = string(data)
	case extUnixMtime:
		if len(data) >= 4 && !r.unixTime {
			h.ModTime = time.Unix(int64(le.Uint32(data)), 0)
			r.unixTime = true
		}
	}
}

// parseExtChain parses the chain of extended headers in buf starting at
// off, the first of which has size first; size fields are wordSize (2 or 4)
// bytes. If the chain runs past buf, more is called to read the missing
// bytes (LHa for OS-9/68k writes a header size that is too small).
// It returns the header bytes and the offset of the common header's CRC
// field, or -1.
func (r *rawHeader) parseExtChain(buf []byte, off, first, wordSize int, more func(int) ([]byte, error)) ([]byte, int, error) {
	size := first
	crcOff := -1
	total := 0
	for size != 0 {
		total += size
		if size < 1+wordSize || total > maxExtTotal {
			return nil, -1, ErrHeader
		}
		if off+size > len(buf) {
			m, err := more(off + size - len(buf))
			if err != nil {
				return nil, -1, err
			}
			buf = append(buf[:len(buf):len(buf)], m...)
		}
		b := buf[off : off+size]
		if b[0] == extCommon && size-wordSize >= 3 {
			crcOff = off + 1
		}
		r.parseExt(b[0], b[1:size-wordSize])
		var next int
		if wordSize == 2 {
			next = int(binary.LittleEndian.Uint16(b[size-2:]))
		} else {
			next = int(binary.LittleEndian.Uint32(b[size-4:]))
		}
		off += size
		size = next
	}
	return buf, crcOff, nil
}

// splitPath splits a path stored in an archive into components.
func splitRawPath(b []byte) [][]byte {
	var parts [][]byte
	for _, p := range bytes.Split(b, []byte{0xff}) {
		if len(p) > 0 {
			parts = append(parts, p)
		}
	}
	return parts
}

// os9ToUnixMode converts OS-9 permissions (stored by LHa for OS-9/68k in
// place of Unix permissions) into Unix permissions.
func os9ToUnixMode(p uint16) uint16 {
	bit := func(mask uint16) uint16 {
		if p&mask != 0 {
			return 1
		}
		return 0
	}
	or, ow, oe := bit(0x01), bit(0x02), bit(0x04)
	pr, pw, pe := bit(0x08), bit(0x10), bit(0x20)
	m := or<<8 | ow<<7 | oe<<6 | pr<<5 | pw<<4 | pe<<3 | pr<<2 | pw<<1 | pe
	if p&0x80 != 0 {
		m |= unixTypeDir
	}
	return m
}

// DecodeNameAuto decodes a file name stored in an archive: valid UTF-8 is
// used as is, anything else is decoded as Shift_JIS. It is the default
// Reader.NameDecoder.
func DecodeNameAuto(b []byte) (string, error) {
	if utf8.Valid(b) {
		return string(b), nil
	}
	return DecodeNameShiftJIS(b)
}

// DecodeNameShiftJIS decodes a Shift_JIS file name.
func DecodeNameShiftJIS(b []byte) (string, error) {
	return japanese.ShiftJIS.NewDecoder().String(string(b))
}

// EncodeNameShiftJIS encodes a file name in Shift_JIS. It can be used as
// Writer.NameEncoder for compatibility with Japanese MS-DOS/Windows tools.
func EncodeNameShiftJIS(s string) ([]byte, error) {
	b, err := japanese.ShiftJIS.NewEncoder().Bytes([]byte(s))
	if err != nil {
		return nil, fmt.Errorf("golzh: cannot encode %q in Shift_JIS: %w", s, err)
	}
	return b, nil
}

func decodeComponent(b []byte, dec func([]byte) (string, error)) (string, error) {
	if dec == nil {
		dec = DecodeNameAuto
	}
	s, err := dec(b)
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(s, `\`, "/"), nil
}
