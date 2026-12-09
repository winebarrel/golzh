package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/winebarrel/golzh"
)

type readOptions struct {
	Archive  string   `arg:"" type:"existingfile" help:"Archive file."`
	Patterns []string `arg:"" optional:"" help:"Only process entries matching these names or glob patterns."`
	Encoding string   `short:"E" enum:"auto,sjis,utf8" default:"auto" help:"File name encoding in the archive (auto, sjis, utf8)."`
}

func (o *readOptions) match(name string) bool {
	if len(o.Patterns) == 0 {
		return true
	}
	name = strings.TrimSuffix(name, "/")
	for _, p := range o.Patterns {
		p = strings.TrimSuffix(p, "/")
		if name == p || strings.HasPrefix(name, p+"/") {
			return true
		}
		if ok, _ := path.Match(p, name); ok {
			return true
		}
	}
	return false
}

// each calls fn for every matching entry of the archive.
func (o *readOptions) each(fn func(r *golzh.Reader, h *golzh.Header) error) error {
	f, err := os.Open(o.Archive)
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck
	r := golzh.NewReader(f)
	switch o.Encoding {
	case "sjis":
		r.NameDecoder = golzh.DecodeNameShiftJIS
	case "utf8":
		r.NameDecoder = func(b []byte) (string, error) { return string(b), nil }
	}
	for {
		h, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", o.Archive, err)
		}
		if !o.match(h.Name) {
			continue
		}
		if err := fn(r, h); err != nil {
			return err
		}
	}
}

// --- list ---

type listCmd struct {
	readOptions
	Verbose bool `short:"v" help:"Show the compression method, CRC and header level."`
}

func ratio(h *golzh.Header) string {
	if h.Size == 0 {
		return "******"
	}
	return fmt.Sprintf("%5.1f%%", float64(h.CompressedSize)*100/float64(h.Size))
}

func (c *listCmd) Run() error {
	var files int
	var packed, size int64
	if c.Verbose {
		fmt.Println(" PERMISSION  UID   GID     PACKED       SIZE  RATIO METHOD  CRC  LV STAMP               NAME")
	} else {
		fmt.Println(" PERMISSION        SIZE  RATIO STAMP               NAME")
	}
	err := c.each(func(_ *golzh.Reader, h *golzh.Header) error {
		files++
		packed += h.CompressedSize
		size += h.Size
		name := h.Name
		if h.Linkname != "" {
			name += " -> " + h.Linkname
		}
		stamp := h.ModTime.Format(time.DateTime)
		if c.Verbose {
			ids := "    -/-    "
			if h.UID >= 0 {
				ids = fmt.Sprintf("%5d/%-5d", h.UID, h.GID)
			}
			fmt.Printf("%-11s %s %10d %10d %s %s %04x %2d %s %s\n",
				h.Mode, ids, h.CompressedSize, h.Size, ratio(h), h.Method, h.CRC, h.Level, stamp, name)
		} else {
			fmt.Printf("%-11s %10d %s %s %s\n", h.Mode, h.Size, ratio(h), stamp, name)
		}
		return nil
	})
	if err != nil {
		return err
	}
	r := "******"
	if size > 0 {
		r = fmt.Sprintf("%5.1f%%", float64(packed)*100/float64(size))
	}
	fmt.Printf(" Total %d files, %d bytes (packed %d bytes, %s)\n", files, size, packed, r)
	return nil
}

// --- test ---

type testCmd struct {
	readOptions
	Quiet bool `short:"q" help:"Only report errors."`
}

func (c *testCmd) Run() error {
	failed := 0
	err := c.each(func(r *golzh.Reader, h *golzh.Header) error {
		if _, err := io.Copy(io.Discard, r); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", h.Name, err)
			failed++
			if !errors.Is(err, golzh.ErrChecksum) && !errors.Is(err, golzh.ErrUnsupportedMethod) {
				return err
			}
			return nil
		}
		if !c.Quiet {
			fmt.Printf("%s\tOK\n", h.Name)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d file(s) failed", failed)
	}
	return nil
}

// --- print ---

type printCmd struct {
	readOptions
}

func (c *printCmd) Run() error {
	return c.each(func(r *golzh.Reader, h *golzh.Header) error {
		if h.IsDir() || h.Linkname != "" {
			return nil
		}
		if _, err := io.Copy(os.Stdout, r); err != nil {
			return fmt.Errorf("%s: %w", h.Name, err)
		}
		return nil
	})
}

// --- extract ---

type extractCmd struct {
	readOptions
	Dir       string `short:"C" default:"." help:"Extract into this directory."`
	Force     bool   `short:"f" help:"Overwrite existing files."`
	Junk      bool   `short:"j" help:"Ignore directory names in the archive."`
	NoSymlink bool   `help:"Do not create symbolic links."`
	Quiet     bool   `short:"q" help:"Do not print file names."`
}

// safeName turns an archive path into a clean relative path,
// or "" if it cannot be extracted safely.
func safeName(name string) string {
	name = strings.TrimLeft(name, "/")
	// Strip Windows drive letters.
	if len(name) >= 2 && name[1] == ':' {
		name = strings.TrimLeft(name[2:], "/")
	}
	if name == "" {
		return ""
	}
	name = path.Clean(name)
	if name == "." || name == ".." || strings.HasPrefix(name, "../") {
		return ""
	}
	return name
}

type dirTime struct {
	name  string
	mtime time.Time
	mode  fs.FileMode
}

func (c *extractCmd) Run() error {
	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(c.Dir)
	if err != nil {
		return err
	}
	defer root.Close() //nolint:errcheck

	var dirs []dirTime
	failed := 0
	err = c.each(func(r *golzh.Reader, h *golzh.Header) error {
		name := safeName(h.Name)
		if name == "" {
			if strings.Trim(h.Name, "/") != "" {
				fmt.Fprintf(os.Stderr, "%s: skipped (unsafe path)\n", h.Name)
			}
			return nil
		}
		if c.Junk {
			if h.IsDir() {
				return nil
			}
			name = path.Base(name)
		}
		if err := c.extract(root, r, h, name, &dirs); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", h.Name, err)
			failed++
			return nil
		}
		if !c.Quiet {
			fmt.Println(name)
		}
		return nil
	})
	// Set directory attributes last, deepest first, so that extracting
	// their contents does not change them.
	slices.SortFunc(dirs, func(a, b dirTime) int { return strings.Compare(b.name, a.name) })
	for _, d := range dirs {
		_ = root.Chmod(d.name, d.mode.Perm())
		_ = root.Chtimes(d.name, d.mtime, d.mtime)
	}
	if err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d file(s) failed", failed)
	}
	return nil
}

func (c *extractCmd) extract(root *os.Root, r *golzh.Reader, h *golzh.Header, name string, dirs *[]dirTime) error {
	if dir := path.Dir(name); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if h.IsDir() {
		if err := root.MkdirAll(name, 0o755); err != nil {
			return err
		}
		*dirs = append(*dirs, dirTime{name, h.ModTime, h.Mode | 0o700})
		return nil
	}

	if _, err := root.Lstat(name); err == nil {
		if !c.Force {
			return errors.New("already exists (use -f to overwrite)")
		}
		if err := root.Remove(name); err != nil {
			return err
		}
	}

	if h.Mode&fs.ModeSymlink != 0 {
		if c.NoSymlink {
			return nil
		}
		return root.Symlink(h.Linkname, name)
	}

	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = root.Remove(name)
		return err
	}
	if err := root.Chmod(name, h.Mode.Perm()); err != nil {
		return err
	}
	return root.Chtimes(name, h.ModTime, h.ModTime)
}
