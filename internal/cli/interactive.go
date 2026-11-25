package cli

import (
	"fmt"
	"os"

	"github.com/affer-dev/affer/internal/tui"
)

// cmdTUI implements the bare `affer tui` command; it wires the loaded
// config into internal/tui.RunInteractive.
func (c *CLI) cmdTUI(args []string) int {
	cfg, err := c.loadConfig()
	if err != nil {
		fmt.Fprintf(c.err(), "affer: %v\n", err)
		return ExitError
	}
	opts := tui.Options{
		Config:  cfg,
		DataDir: c.DataDir,
	}
	if err := tui.RunInteractive(opts); err != nil {
		fmt.Fprintf(os.Stderr, "affer: %v\n", err)
		return ExitError
	}
	return ExitOK
}
