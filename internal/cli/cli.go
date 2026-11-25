// Package cli implements the affer command-line surface (SPEC §8/§11).
package cli

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// Exit codes (SPEC §11.1).
const (
	ExitOK      = 0
	ExitError   = 1
	ExitUsage   = 2
	ExitAborted = 130
)

// Version is the released affer version.
const Version = "0.2.0"

// IO holds the streams Main writes to; injectable for tests.
type IO struct {
	Stdout io.Writer
	Stderr io.Writer
	Stdin  io.Reader
}

func (io IO) out() io.Writer {
	if io.Stdout != nil {
		return io.Stdout
	}
	return os.Stdout
}

func (io IO) err() io.Writer {
	if io.Stderr != nil {
		return io.Stderr
	}
	return os.Stderr
}

func (io IO) in() io.Reader {
	if io.Stdin != nil {
		return io.Stdin
	}
	return os.Stdin
}

// Main is the entrypoint: every exit path returns one of 0/1/2/130.
func Main(args []string) int { return New(IO{}, args).Run() }

// Env abstracts environment access for tests.
type Env map[string]string

func (e Env) Get(k string) string {
	if e == nil {
		return ""
	}
	return e[k]
}

// CLI carries parsed global state for one invocation.
type CLI struct {
	IO
	Env      Env
	Args     []string
	Config   string // --config
	DataDir  string // --data-dir
	NoColor  bool
	helpOnly bool
}

// New constructs a CLI invocation.
func New(io IO, args []string) *CLI {
	return &CLI{IO: io, Env: Env{}, Args: args}
}

const usageText = `affer 0.2.0 — coding agent CLI

Usage: affer <command> [flags]

Commands:
  tui        interactive terminal UI (bare "affer" also starts it)
  run        one-shot agent run (accepts piped stdin)
  serve      HTTP API server (NDJSON /run endpoint)
  sessions   list/show/fork/delete sessions
  models     list models from the catalog
  mcp        list/add/remove MCP servers; serve-proxy a stdio server
  auth       login/logout/status for provider API keys
  config     get/set/list configuration
  doctor     environment health checks
  upgrade    check for a newer release
  completion bash/zsh/fish completion scripts
  version    print the version

Global flags:
  --config <path>   extra affer.json layer
  --data-dir <dir>  override the data directory (AFFER_DATA_DIR)
  --version         print version and exit
  --help            print this help

Exit codes: 0 ok · 1 error · 2 usage · 130 aborted (SIGINT)
`

// Run parses global flags and dispatches to the subcommand.
func (c *CLI) Run() int {
	var positional []string
	for i := 0; i < len(c.Args); i++ {
		a := c.Args[i]
		// Global flags apply before the subcommand token; everything
		// after the first positional is the subcommand's business.
		if len(positional) > 0 {
			positional = append(positional, c.Args[i:]...)
			break
		}
		switch {
		case a == "--version" || a == "-V":
			fmt.Fprintf(c.out(), "affer %s\n", Version)
			return ExitOK
		case a == "--help" || a == "-h" || a == "help":
			c.helpOnly = true
		case a == "--config":
			if i+1 >= len(c.Args) {
				fmt.Fprintln(c.err(), "affer: --config requires a value")
				return ExitUsage
			}
			i++
			c.Config = c.Args[i]
		case strings.HasPrefix(a, "--config="):
			c.Config = strings.TrimPrefix(a, "--config=")
		case a == "--data-dir":
			if i+1 >= len(c.Args) {
				fmt.Fprintln(c.err(), "affer: --data-dir requires a value")
				return ExitUsage
			}
			i++
			c.DataDir = c.Args[i]
		case strings.HasPrefix(a, "--data-dir="):
			c.DataDir = strings.TrimPrefix(a, "--data-dir=")
		case a == "--":
			positional = append(positional, c.Args[i+1:]...)
			i = len(c.Args)
		case strings.HasPrefix(a, "-") && len(a) > 1 && a != "-":
			fmt.Fprintf(c.err(), "affer: unknown flag %q\n\n%s", a, usageText)
			return ExitUsage
		default:
			positional = append(positional, a)
		}
	}
	if c.DataDir != "" {
		if c.Env == nil {
			os.Setenv("AFFER_DATA_DIR", c.DataDir)
		} else {
			c.Env["AFFER_DATA_DIR"] = c.DataDir
		}
	}
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		c.NoColor = true
	}

	if len(positional) == 0 || c.helpOnly && len(positional) == 0 {
		// Bare invocation on a terminal launches the interactive UI;
		// otherwise (scripts, pipes) print usage.
		if !c.helpOnly && isTTY(stdinOrNil()) {
			return c.cmdTUI(nil)
		}
		fmt.Fprint(c.out(), usageText)
		return ExitOK
	}

	cmd, rest := positional[0], positional[1:]
	if c.helpOnly {
		fmt.Fprint(c.out(), usageText)
		return ExitOK
	}
	switch cmd {
	case "run":
		return c.cmdRun(rest)
	case "tui":
		return c.cmdTUI(rest)
	case "sessions":
		return c.cmdSessions(rest)
	case "models":
		return c.cmdModels(rest)
	case "mcp":
		return c.cmdMCP(rest)
	case "auth":
		return c.cmdAuth(rest)
	case "config":
		return c.cmdConfig(rest)
	case "doctor":
		return c.cmdDoctor(rest)
	case "serve":
		return c.cmdServe(rest)
	case "upgrade":
		return c.cmdUpgrade(rest)
	case "completion":
		return c.cmdCompletion(rest)
	case "version":
		fmt.Fprintf(c.out(), "affer %s\n", Version)
		return ExitOK
	default:
		fmt.Fprintf(c.err(), "affer: unknown command %q\n\n%s", cmd, usageText)
		return ExitUsage
	}
}

// noColor reports whether color output is suppressed.
func noColor() bool {
	_, ok := os.LookupEnv("NO_COLOR")
	return ok
}

// sortedKeys returns map keys sorted ascending.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
