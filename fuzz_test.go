package golzh

import (
	"bytes"
	"io"
	"testing"
)

func FuzzReader(f *testing.F) {
	for level := range 3 {
		for _, m := range []string{MethodLH0, MethodLH5, MethodLH7} {
			var buf bytes.Buffer
			w := NewWriter(&buf)
			w.Level = level
			w.Method = m
			fw, _ := w.Create(&Header{Name: "dir/file.txt"})
			_, _ = fw.Write(bytes.Repeat([]byte("abcabcabd"), 50))
			_ = w.Close()
			f.Add(buf.Bytes())
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		r := NewReader(bytes.NewReader(data))
		for range 100 {
			if _, err := r.Next(); err != nil {
				return
			}
			_, _ = io.CopyN(io.Discard, r, 1<<20)
		}
	})
}

func FuzzDecompress(f *testing.F) {
	for _, m := range []string{MethodLH5, MethodLH7} {
		var buf bytes.Buffer
		cw, _ := NewCompressor(&buf, m)
		_, _ = cw.Write(bytes.Repeat([]byte("hello hello world "), 100))
		_ = cw.Close()
		f.Add(buf.Bytes(), uint8(0))
	}
	methods := []string{MethodLH1, MethodLH4, MethodLH5, MethodLH6, MethodLH7, MethodLZS, MethodLZ5}
	f.Fuzz(func(t *testing.T, data []byte, m uint8) {
		r, err := NewDecompressor(bytes.NewReader(data), methods[int(m)%len(methods)], 100000)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, r)
	})
}
