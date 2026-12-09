package golzh

import (
	"bytes"
	"io"
	"os"
	"testing"
)

func benchData(b *testing.B) []byte {
	var data []byte
	for _, f := range []string{"decoder.go", "encoder.go", "header.go", "reader.go", "writer.go"} {
		d, err := os.ReadFile(f)
		if err != nil {
			b.Fatal(err)
		}
		data = append(data, d...)
	}
	for len(data) < 4<<20 {
		data = append(data, data...)
	}
	return data
}

func BenchmarkCompressLH5(b *testing.B) {
	data := benchData(b)
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		cw, _ := NewCompressor(io.Discard, MethodLH5)
		_, _ = cw.Write(data)
		_ = cw.Close()
	}
}

func BenchmarkDecompressLH5(b *testing.B) {
	data := benchData(b)
	var buf bytes.Buffer
	cw, _ := NewCompressor(&buf, MethodLH5)
	_, _ = cw.Write(data)
	_ = cw.Close()
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		r, _ := NewDecompressor(bytes.NewReader(buf.Bytes()), MethodLH5, int64(len(data)))
		_, _ = io.Copy(io.Discard, r)
	}
}

func BenchmarkCRC16(b *testing.B) {
	data := make([]byte, 1<<20)
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		ChecksumCRC16(data)
	}
}
