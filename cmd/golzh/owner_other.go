//go:build !unix

package main

import (
	"io/fs"

	"github.com/winebarrel/golzh"
)

func setOwner(*golzh.Header, fs.FileInfo) {}
