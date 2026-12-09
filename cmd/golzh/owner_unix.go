//go:build unix

package main

import (
	"io/fs"
	"syscall"

	"github.com/winebarrel/golzh"
)

func setOwner(h *golzh.Header, fi fs.FileInfo) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		h.UID = int(st.Uid)
		h.GID = int(st.Gid)
	}
}
