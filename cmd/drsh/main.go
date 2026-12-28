package main

import (
	"context"
	"os"

	"github.com/juanhuttemann/deep-research/internal/cli"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// version is stamped at link time by the build:
//
//	go build -ldflags "-X main.version=$(git describe --tags --always --dirty)"
//
// It stays "dev" for a plain `go build`, which is honest: that binary has no
// release identity to report.
var version = "dev"

func main() {
	// Deferred: `init` writes the config files, so it has to run before
	// there is a config to load.
	root := cli.New(cli.LoadDeps)
	root.Version = version
	// Marked as the process's own command: a headless run it starts ends on
	// SIGINT or SIGTERM with a done line (see cli.TopLevel), and then the
	// process ends by that signal, before an error could exit 1 instead.
	ctx := cli.TopLevel(context.Background())
	err := cli.Execute(ctx, root, os.Args[1:])
	// Before either exit below: neither runs a defer.
	ui.RestoreConsole()
	cli.ExitBySignal(ctx)
	if err != nil {
		os.Exit(1)
	}
}
