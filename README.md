# golzh

[![CI](https://github.com/winebarrel/golzh/actions/workflows/ci.yml/badge.svg)](https://github.com/winebarrel/golzh/actions/workflows/ci.yml)
<!-- [![codecov](https://codecov.io/gh/winebarrel/golzh/graph/badge.svg)](https://codecov.io/gh/winebarrel/golzh) -->

A pure Go implementation of the LHA (.lzh) archive format, usable both as a library and as a command-line tool.

## Features

| Method | Description | Decompress | Compress |
|---|---|:-:|:-:|
| `-lh0-` | stored | ✓ | ✓ |
| `-lh1-` | 4KiB window, adaptive Huffman | ✓ | |
| `-lh4-` | 4KiB window, static Huffman | ✓ | ✓ |
| `-lh5-` | 8KiB window, static Huffman | ✓ | ✓ |
| `-lh6-` | 32KiB window, static Huffman | ✓ | ✓ |
| `-lh7-` | 64KiB window, static Huffman | ✓ | ✓ |
| `-lhd-` | directory / symbolic link | ✓ | ✓ |
| `-lzs-`, `-lz4-`, `-lz5-` | LArc | ✓ | |

* Header levels 0, 1, 2 and 3 can be read; levels 0, 1 and 2 can be written (level 2 by default).
* Unix permissions, owner, symbolic links, comments and 64-bit file sizes (files over 4GiB) are supported.
* File names in Shift_JIS are detected and decoded automatically. Names can also be written in Shift_JIS.
  With header levels 0 and 1, tools that are not Shift_JIS-aware (such as lhasa) may mistake the second byte of characters like `ソ` or `表` (0x5C) for a path separator; level 2 does not have this problem.
* Self-extracting archives (SFX) can be read: data before the first header is skipped.
* CRCs of file data and of level 2/3 headers are verified.

## Library

```sh
go get github.com/winebarrel/golzh
```

### Reading

The API follows `archive/tar`.

```go
f, _ := os.Open("archive.lzh")
defer f.Close()

r := golzh.NewReader(f)

for {
	h, err := r.Next()
	if err == io.EOF {
		break
	}
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(h.Name, h.Method, h.Size)

	if !h.IsDir() {
		// Read returns golzh.ErrChecksum when the CRC does not match
		if _, err := io.Copy(os.Stdout, r); err != nil {
			log.Fatal(err)
		}
	}
}
```

Set `r.NameDecoder` to change how names are decoded (the default is `golzh.DecodeNameAuto`: UTF-8, or else Shift_JIS).

### Writing

```go
f, _ := os.Create("archive.lzh")
defer f.Close()

w := golzh.NewWriter(f)
w.Method = golzh.MethodLH7 // default: -lh5-
w.Level = 2                // default: 2
// w.NameEncoder = golzh.EncodeNameShiftJIS

fw, _ := w.Create(&golzh.Header{Name: "hello.txt", Mode: 0o644, ModTime: time.Now()})
fw.Write([]byte("hello, world\n"))

w.Create(&golzh.Header{Name: "dir/"}) // directory

if err := w.Close(); err != nil { // writes the end-of-archive marker
	log.Fatal(err)
}
```

`golzh.FileInfoHeader` creates a `Header` from an `fs.FileInfo`.

Because an LHA header stores the compressed size and CRC before the data, the compressed data of each entry is kept in memory until the entry is finished. When compression does not reduce the size, the entry is stored with `-lh0-`.

### Compressing raw streams

```go
cw, _ := golzh.NewCompressor(w, golzh.MethodLH5)
cw.Write(data)
cw.Close()

dr, _ := golzh.NewDecompressor(r, golzh.MethodLH5, originalSize)
io.Copy(dst, dr)
```

## CLI

```sh
go install github.com/winebarrel/golzh/cmd/golzh@latest
```

```
Usage: golzh <command> [flags]

Commands:
  list (l) <archive> [<patterns> ...]      List the contents of an archive.
  extract (x,e) <archive> [<patterns> ...] Extract files from an archive.
  print (p) <archive> [<patterns> ...]     Print the contents of files in an archive to stdout.
  test (t) <archive> [<patterns> ...]      Test the integrity of an archive.
  create (c,a) <archive> <files> ...       Create a new archive.
```

```sh
# create (-m lh0|lh4|lh5|lh6|lh7, -l 0|1|2, --sjis)
golzh c -m lh7 archive.lzh dir/ file.txt

# list (-v for method, CRC and header level)
golzh l -v archive.lzh

# extract into a directory (-f overwrites existing files)
golzh x -C out archive.lzh

# test CRCs
golzh t archive.lzh
```

Extraction keeps every file inside the target directory: absolute paths and `..` components are rejected, and writes cannot go through symbolic links that point outside it.

## Testing against archives made by other tools

The test suite can also check archives created by many other LHA implementations, such as the ones in the [lhasa](https://github.com/fragglet/lhasa) test suite:

```sh
git clone https://github.com/fragglet/lhasa
LZH_TEST_ARCHIVES=$PWD/lhasa/test/archives go test -run Interop .
```

If an `lha` command ([lhasa](https://github.com/fragglet/lhasa) or LHa for UNIX) is in `PATH`, `go test` also checks that it can extract archives written by this package.
