// Command mockmcpsrv runs the test/mockmcp stdio MCP fixture as a
// standalone server binary for gate tests.
package main

import (
	"os"

	"github.com/affer-dev/affer/test/mockmcp"
)

func main() {
	if err := mockmcp.Serve(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}
