package main

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/winebarrel/golzh"
)

type createCmd struct {
	Archive string   `arg:"" help:"Archive file to create."`
	Files   []string `arg:"" help:"Files and directories to add (directories are added recursively)."`
	Method  string   `short:"m" enum:"lh0,lh4,lh5,lh6,lh7" default:"lh5" help:"Compression method (lh0, lh4, lh5, lh6, lh7)."`
	Level   int      `short:"l" enum:"0,1,2" default:"2" help:"Header level (0, 1, 2)."`
	SJIS    bool     `help:"Store file names in Shift_JIS."`
	Quiet   bool     `short:"q" help:"Do not print file names."`
}

func (c *createCmd) Run() (err error) {
	out, err := os.CreateTemp(filepath.Dir(c.Archive), ".golzh-*")
	if err != nil {
		return err
	}
	tmp := out.Name()
	defer func() {
		if err != nil {
			_ = out.Close()
			_ = os.Remove(tmp)
		}
	}()
	archiveAbs, _ := filepath.Abs(c.Archive)
	tmpAbs, _ := filepath.Abs(tmp)

	bw := bufio.NewWriter(out)
	w := golzh.NewWriter(bw)
	w.Level = c.Level
	w.Method = "-" + c.Method + "-"
	if c.SJIS {
		w.NameEncoder = golzh.EncodeNameShiftJIS
	}

	for _, root := range c.Files {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if abs, _ := filepath.Abs(p); abs == archiveAbs || abs == tmpAbs {
				return nil
			}
			return c.add(w, p)
		})
		if err != nil {
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	if err := out.Chmod(0o644); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, c.Archive)
}

func archiveName(p string) string {
	name := filepath.ToSlash(filepath.Clean(p))
	if vol := filepath.VolumeName(p); vol != "" {
		name = strings.TrimPrefix(name, filepath.ToSlash(vol))
	}
	for strings.HasPrefix(name, "../") {
		name = name[3:]
	}
	return strings.TrimLeft(name, "/")
}

func (c *createCmd) add(w *golzh.Writer, p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	name := archiveName(p)
	if name == "" || name == "." || name == ".." {
		return nil
	}
	var link string
	if fi.Mode()&fs.ModeSymlink != 0 {
		if link, err = os.Readlink(p); err != nil {
			return err
		}
	}
	h, err := golzh.FileInfoHeader(fi, link)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: skipped: %v\n", p, err)
		return nil
	}
	h.Name = name
	if fi.IsDir() {
		h.Name += "/"
	}
	setOwner(h, fi)

	fw, err := w.Create(h)
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	if fi.Mode().IsRegular() {
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		_, err = io.Copy(fw, f)
		_ = f.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
	}
	if !c.Quiet {
		fmt.Println(h.Name)
	}
	return nil
}
