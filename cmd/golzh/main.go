package main

import (
	"github.com/alecthomas/kong"
)

var version string

type cli struct {
	List    listCmd    `cmd:"" aliases:"l" help:"List the contents of an archive."`
	Extract extractCmd `cmd:"" aliases:"x,e" help:"Extract files from an archive."`
	Print   printCmd   `cmd:"" aliases:"p" help:"Print the contents of files in an archive to stdout."`
	Test    testCmd    `cmd:"" aliases:"t" help:"Test the integrity of an archive."`
	Create  createCmd  `cmd:"" aliases:"c,a" help:"Create a new archive."`
	Version kong.VersionFlag
}

func main() {
	var c cli
	ctx := kong.Parse(&c,
		kong.Name("golzh"),
		kong.Description("LHA (.lzh) archiver."),
		kong.Vars{"version": version},
		kong.UsageOnError(),
	)
	ctx.FatalIfErrorf(ctx.Run())
}
