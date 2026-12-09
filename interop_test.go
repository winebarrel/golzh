package golzh

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestInteropArchives extracts archives created by other LHA
// implementations and verifies their CRCs.
// Set LZH_TEST_ARCHIVES to a directory such as lhasa's test/archives:
//
//	git clone https://github.com/fragglet/lhasa
//	LZH_TEST_ARCHIVES=$PWD/lhasa/test/archives go test -run Interop .
func TestInteropArchives(t *testing.T) {
	dir := os.Getenv("LZH_TEST_ARCHIVES")
	if dir == "" {
		t.Skip("LZH_TEST_ARCHIVES is not set")
	}
	var files []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".lzh", ".lha", ".lzs", ".exe", ".com":
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		t.Run(strings.TrimPrefix(f, dir), func(t *testing.T) {
			fp, err := os.Open(f)
			if err != nil {
				t.Fatal(err)
			}
			defer fp.Close() //nolint:errcheck
			r := NewReader(fp)
			for {
				h, err := r.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					if filepath.Base(f) == "truncated.lzh" {
						return // expected
					}
					t.Skipf("not readable: %v", err)
				}
				if _, err := io.Copy(io.Discard, r); err != nil {
					if errors.Is(err, ErrUnsupportedMethod) {
						t.Logf("%s: %v", h.Name, err)
						continue
					}
					if filepath.Base(f) == "truncated.lzh" {
						continue // expected
					}
					t.Errorf("%s (%s, level %d): %v", h.Name, h.Method, h.Level, err)
				}
			}
		})
	}
}

// TestInteropExternalLHA checks archives written by this package with an
// external "lha" command (lhasa or LHa for UNIX), if one is installed.
func TestInteropExternalLHA(t *testing.T) {
	lha, err := exec.LookPath("lha")
	if err != nil {
		t.Skip("lha command not found")
	}
	rnd := rand.New(rand.NewPCG(5, 6))
	mixed := make([]byte, 0, 1<<20)
	for len(mixed) < 1<<20 {
		if rnd.IntN(3) == 0 && len(mixed) > 70000 {
			off := len(mixed) - 1 - rnd.IntN(65535)
			for k := range 3 + rnd.IntN(300) {
				mixed = append(mixed, mixed[off+k])
			}
		} else {
			mixed = append(mixed, byte(rnd.IntN(50)))
		}
	}
	random := make([]byte, 100000)
	for i := range random {
		random[i] = byte(rnd.Uint32())
	}
	files := map[string][]byte{
		"dir/mixed.bin":  mixed,
		"dir/random.bin": random,
		"text.txt":       bytes.Repeat([]byte("LHA interoperability test\n"), 2000),
		"empty.txt":      {},
	}
	names := slices.Sorted(maps.Keys(files))

	for _, level := range []int{0, 1, 2} {
		for _, method := range []string{MethodLH0, MethodLH4, MethodLH5, MethodLH6, MethodLH7} {
			t.Run(fmt.Sprintf("level%d/%s", level, method), func(t *testing.T) {
				dir := t.TempDir()
				var buf bytes.Buffer
				w := NewWriter(&buf)
				w.Level = level
				w.Method = method
				if _, err := w.Create(&Header{Name: "dir/"}); err != nil {
					t.Fatal(err)
				}
				for _, name := range names {
					fw, err := w.Create(&Header{Name: name})
					if err != nil {
						t.Fatal(err)
					}
					if _, err := fw.Write(files[name]); err != nil {
						t.Fatal(err)
					}
				}
				if err := w.Close(); err != nil {
					t.Fatal(err)
				}
				arc := filepath.Join(dir, "test.lzh")
				if err := os.WriteFile(arc, buf.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
				out := filepath.Join(dir, "out")
				if err := os.Mkdir(out, 0o755); err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(lha, "xq", arc)
				cmd.Dir = out
				if b, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("lha x: %v\n%s", err, b)
				}
				for _, name := range names {
					got, err := os.ReadFile(filepath.Join(out, name))
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(got, files[name]) {
						t.Errorf("%s: extracted data differs", name)
					}
				}
			})
		}
	}
}
