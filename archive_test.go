package golzh

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

type testEntry struct {
	name, link string
	mode       fs.FileMode
	data       []byte
}

func writeArchive(t *testing.T, level int, method string, enc func(string) ([]byte, error), entries []testEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := NewWriter(&buf)
	w.Level = level
	w.Method = method
	w.NameEncoder = enc
	mtime := time.Date(2024, 5, 6, 7, 8, 10, 0, time.Local)
	for _, e := range entries {
		fw, err := w.Create(&Header{Name: e.name, Linkname: e.link, Mode: e.mode, ModTime: mtime, UID: 1000, GID: 100})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestArchiveRoundTrip(t *testing.T) {
	text := bytes.Repeat([]byte("hello, LHA world! "), 3000)
	random := make([]byte, 5000)
	rnd := rand.New(rand.NewPCG(3, 4))
	for i := range random {
		random[i] = byte(rnd.Uint32())
	}
	entries := []testEntry{
		{name: "dir/", mode: fs.ModeDir | 0o750},
		{name: "dir/sub/", mode: fs.ModeDir | 0o755},
		{name: "dir/sub/text.txt", mode: 0o640, data: text},
		{name: "random.bin", mode: 0o600, data: random},
		{name: "empty.txt", mode: 0o644},
		{name: "日本語/ソース.txt", mode: 0o644, data: []byte("ソ表能")},
		{name: "link", link: "dir/sub/text.txt", mode: fs.ModeSymlink | 0o777},
		{name: "dir/up", link: "../random.bin", mode: fs.ModeSymlink | 0o777},
		{name: "dir/abs", link: "/etc/hosts", mode: fs.ModeSymlink | 0o777},
	}
	for _, level := range []int{0, 1, 2} {
		for _, method := range []string{MethodLH0, MethodLH5, MethodLH6, MethodLH7} {
			for _, sjis := range []bool{false, true} {
				t.Run(fmt.Sprintf("level%d/%s/sjis=%v", level, method, sjis), func(t *testing.T) {
					var enc func(string) ([]byte, error)
					if sjis {
						enc = EncodeNameShiftJIS
					}
					arc := writeArchive(t, level, method, enc, entries)
					r := NewReader(bytes.NewReader(arc))
					for _, e := range entries {
						h, err := r.Next()
						if err != nil {
							t.Fatal(err)
						}
						if h.Name != e.name || h.Linkname != e.link {
							t.Errorf("name %q link %q, want %q %q", h.Name, h.Linkname, e.name, e.link)
						}
						if h.Mode != e.mode {
							t.Errorf("%s: mode %v, want %v", e.name, h.Mode, e.mode)
						}
						if h.Level != level {
							t.Errorf("level %d", h.Level)
						}
						want := time.Date(2024, 5, 6, 7, 8, 10, 0, time.Local)
						if !h.ModTime.Equal(want) {
							t.Errorf("%s: mtime %v, want %v", e.name, h.ModTime, want)
						}
						if h.UID != 1000 || h.GID != 100 {
							t.Errorf("%s: uid/gid %d/%d", e.name, h.UID, h.GID)
						}
						got, err := io.ReadAll(r)
						if err != nil {
							t.Fatalf("%s: %v", e.name, err)
						}
						if !bytes.Equal(got, e.data) {
							t.Errorf("%s: data mismatch", e.name)
						}
						if h.Size != int64(len(e.data)) {
							t.Errorf("%s: size %d", e.name, h.Size)
						}
						if e.name == "random.bin" && h.Method != MethodLH0 {
							t.Errorf("incompressible data stored with %s", h.Method)
						}
						if e.name == "dir/sub/text.txt" && h.Method != method {
							t.Errorf("method %s, want %s", h.Method, method)
						}
					}
					if _, err := r.Next(); err != io.EOF {
						t.Fatalf("expected EOF, got %v", err)
					}
				})
			}
		}
	}
}

func TestSkipUnreadData(t *testing.T) {
	arc := writeArchive(t, 2, MethodLH5, nil, []testEntry{
		{name: "a", data: bytes.Repeat([]byte("a"), 10000)},
		{name: "b", data: []byte("bbb")},
	})
	r := NewReader(bytes.NewReader(arc))
	if _, err := r.Next(); err != nil {
		t.Fatal(err)
	}
	h, err := r.Next()
	if err != nil || h.Name != "b" {
		t.Fatal(h, err)
	}
	b, err := io.ReadAll(r)
	if err != nil || string(b) != "bbb" {
		t.Fatal(string(b), err)
	}
}

func TestChecksumError(t *testing.T) {
	arc := writeArchive(t, 2, MethodLH0, nil, []testEntry{{name: "a", data: []byte("hello world")}})
	i := bytes.Index(arc, []byte("hello"))
	arc[i] = 'j'
	r := NewReader(bytes.NewReader(arc))
	if _, err := r.Next(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(r); !errors.Is(err, ErrChecksum) {
		t.Fatalf("expected checksum error, got %v", err)
	}
}

func TestHeaderCorruption(t *testing.T) {
	arc := writeArchive(t, 2, MethodLH0, nil, []testEntry{{name: "abc", data: []byte("x")}})
	i := bytes.Index(arc, []byte("abc"))
	arc[i] = 'X'
	if _, err := NewReader(bytes.NewReader(arc)).Next(); !errors.Is(err, ErrHeader) {
		t.Fatalf("expected header error, got %v", err)
	}
}

func TestSFXPrefix(t *testing.T) {
	arc := writeArchive(t, 1, MethodLH5, nil, []testEntry{{name: "a.txt", data: []byte("data data data data")}})
	prefix := append([]byte("MZ"), bytes.Repeat([]byte{0x90, '-', 'l'}, 40000)...)
	r := NewReader(io.MultiReader(bytes.NewReader(prefix), bytes.NewReader(arc)))
	h, err := r.Next()
	if err != nil || h.Name != "a.txt" {
		t.Fatal(h, err)
	}
}

func TestEmptyArchive(t *testing.T) {
	for _, in := range [][]byte{{}, {0}} {
		if _, err := NewReader(bytes.NewReader(in)).Next(); err != io.EOF {
			t.Fatalf("%v: %v", in, err)
		}
	}
	if _, err := NewReader(strings.NewReader("not an archive")).Next(); !errors.Is(err, ErrHeader) {
		t.Fatal(err)
	}
}

func TestLevel2PaddingAndLongNames(t *testing.T) {
	// Try many name lengths so that some header sizes are multiples of 256.
	var entries []testEntry
	for n := 200; n < 520; n++ {
		entries = append(entries, testEntry{name: strings.Repeat("n", n), data: []byte{byte(n)}})
	}
	arc := writeArchive(t, 2, MethodLH5, nil, entries)
	r := NewReader(bytes.NewReader(arc))
	for _, e := range entries {
		h, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		if h.Name != e.name {
			t.Fatalf("name length %d, want %d", len(h.Name), len(e.name))
		}
	}
}

func TestLargeSize64(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	// 4GiB+ of zeros, compressed with -lh7-, needs the 64-bit size header.
	const size = 1<<32 + 123
	var buf bytes.Buffer
	w := NewWriter(&buf)
	w.Method = MethodLH7
	fw, err := w.Create(&Header{Name: "big"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(fw, zeroReader{}, size); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r := NewReader(&buf)
	h, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if h.Size != size {
		t.Fatalf("size %d", h.Size)
	}
	n, err := io.Copy(io.Discard, r)
	if err != nil || n != size {
		t.Fatal(n, err)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
