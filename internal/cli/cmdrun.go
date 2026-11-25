package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
)

// cmdRun implements `affer run`: one-shot or piped-stdin agent run.
func (c *CLI) cmdRun(args []string) int {
	flags, code := parseRunFlags(args)
	if code >= 0 {
		return code
	}
	// Piped-stdin one-shot mode: non-TTY stdin with content becomes the
	// prompt (or is appended to the positional prompt).
	if flags.Prompt == "" && !isTTY(stdinOrNil()) {
		var sb strings.Builder
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 0, 64*1024), 16<<20)
		for sc.Scan() {
			sb.WriteString(sc.Text())
			sb.WriteByte('\n')
		}
		flags.Prompt = strings.TrimSpace(sb.String())
	}
	if flags.Prompt == "" {
		fmt.Fprintln(c.err(), "affer run: no prompt given (pass it, or pipe stdin)")
		return ExitUsage
	}
	cfg, err := c.loadConfig()
	if err != nil {
		fmt.Fprintf(c.err(), "affer: %v\n", err)
		return ExitError
	}
	_, code = c.RunOnce(context.Background(), cfg, flags)
	return code
}

func stdinOrNil() *os.File { return os.Stdin }
