package golzh

import (
	"bytes"
	"fmt"
	"io"
	"math/rand/v2"
	"testing"
)

func testInputs() map[string][]byte {
	rnd := rand.New(rand.NewPCG(1, 2))
	random := make([]byte, 200000)
	for i := range random {
		random[i] = byte(rnd.IntN(256))
	}
	text := bytes.Repeat([]byte("The quick brown fox jumps over the lazy dog. いろはにほへと\n"), 5000)
	skewed := make([]byte, 300000)
	for i := range skewed {
		skewed[i] = byte(rnd.ExpFloat64() * 4)
	}
	mixed := make([]byte, 0, 400000)
	for len(mixed) < 400000 {
		if rnd.IntN(3) == 0 && len(mixed) > 70000 {
			off := len(mixed) - 1 - rnd.IntN(70000)
			l := 3 + rnd.IntN(300)
			for k := range l {
				mixed = append(mixed, mixed[off+k])
			}
		} else {
			mixed = append(mixed, byte(rnd.IntN(40)))
		}
	}
	return map[string][]byte{
		"empty":   {},
		"one":     {'a'},
		"two":     {'a', 'b'},
		"same":    bytes.Repeat([]byte{'x'}, 100000),
		"random":  random,
		"text":    text,
		"skewed":  skewed,
		"mixed":   mixed,
		"zeros1M": make([]byte, 1<<20),
	}
}

func TestCompressRoundTrip(t *testing.T) {
	for name, data := range testInputs() {
		for _, m := range []string{MethodLH0, MethodLH4, MethodLH5, MethodLH6, MethodLH7} {
			t.Run(fmt.Sprintf("%s/%s", name, m), func(t *testing.T) {
				var buf bytes.Buffer
				cw, err := NewCompressor(&buf, m)
				if err != nil {
					t.Fatal(err)
				}
				// write in odd-sized chunks
				for p := data; len(p) > 0; {
					k := min(len(p), 7777)
					if _, err := cw.Write(p[:k]); err != nil {
						t.Fatal(err)
					}
					p = p[k:]
				}
				if err := cw.Close(); err != nil {
					t.Fatal(err)
				}
				dr, err := NewDecompressor(bytes.NewReader(buf.Bytes()), m, int64(len(data)))
				if err != nil {
					t.Fatal(err)
				}
				got, err := io.ReadAll(dr)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, data) {
					t.Fatalf("mismatch: got %d bytes, want %d", len(got), len(data))
				}
				t.Logf("%d -> %d", len(data), buf.Len())
			})
		}
	}
}

func TestBuildLengthsLimit(t *testing.T) {
	// Fibonacci frequencies produce a very deep tree.
	freq := make([]int, 40)
	a, b := 1, 1
	for i := range freq {
		freq[i] = a
		a, b = b, a+b
	}
	lens, n := buildLengths(freq, 16)
	if n != 40 {
		t.Fatal(n)
	}
	kraft := 0
	for _, l := range lens {
		if l == 0 || l > 16 {
			t.Fatalf("bad length %d", l)
		}
		kraft += 1 << (16 - l)
	}
	if kraft != 1<<16 {
		t.Fatalf("kraft sum %d", kraft)
	}
}
