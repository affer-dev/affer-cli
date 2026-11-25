package main

import (
	"github.com/affer-dev/affer/internal/cli"
)

// cliMain is the seam where internal/cli is linked in.
func cliMain(args []string) int { return cli.Main(args) }
