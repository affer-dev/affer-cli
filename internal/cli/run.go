package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/affer-dev/affer/internal/agent"
	"github.com/affer-dev/affer/internal/ai"
	"github.com/affer-dev/affer/internal/config"
	"github.com/affer-dev/affer/internal/eventbus"
	"github.com/affer-dev/affer/internal/permissions"
	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/store"
	"github.com/affer-dev/affer/internal/tools"
)

// RunFlags holds the parsed flags for `affer run`.
type RunFlags struct {
	Prompt       string
	Resume       string
	Fork         string
	Continue     bool
	SessionID    string
	Print        bool
	Quiet        bool
	Usage        bool
	OutputFormat string // text | json | stream-json
	InputFormat  string
	MaxTurns     int
	Model        string
	PermMode     string
	SkipPerms    bool
}

// parseRunFlags parses `affer run` arguments. Unknown flags are usage errors.
func parseRunFlags(args []string) (*RunFlags, int) {
	f := &RunFlags{OutputFormat: "text", InputFormat: "text"}
	var positional []string
	bad := func(format string, a any) int {
		fmt.Fprintf(os.Stderr, "affer run: "+format+"\n", a)
		return ExitUsage
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		val := func(what string) (string, bool) {
			if i+1 >= len(args) {
				return "", false
			}
			i++
			return args[i], true
		}
		switch {
		case a == "--resume":
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				f.Resume = args[i]
			} else {
				f.Resume = "latest"
			}
		case strings.HasPrefix(a, "--resume="):
			f.Resume = strings.TrimPrefix(a, "--resume=")
		case a == "--fork":
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				f.Fork = args[i]
			}
		case a == "--continue" || a == "-c":
			f.Continue = true
		case a == "--session-id":
			v, ok := val("--session-id")
			if !ok {
				return nil, bad("--session-id requires a value", nil)
			}
			f.SessionID = v
		case a == "--print" || a == "-p":
			f.Print = true
		case a == "--quiet":
			f.Quiet = true
		case a == "--usage":
			f.Usage = true
		case a == "--output-format":
			v, ok := val("--output-format")
			if !ok {
				return nil, bad("--output-format requires a value", nil)
			}
			switch v {
			case "text", "json", "stream-json":
				f.OutputFormat = v
			default:
				return nil, bad("invalid --output-format %q", v)
			}
		case a == "--input-format":
			v, ok := val("--input-format")
			if !ok {
				return nil, bad("--input-format requires a value", nil)
			}
			f.InputFormat = v
		case a == "--max-turns":
			v, ok := val("--max-turns")
			if !ok {
				return nil, bad("--max-turns requires a value", nil)
			}
			n := 0
			if _, err := fmt.Sscanf(v, "%d", &n); err != nil || n <= 0 {
				return nil, bad("invalid --max-turns %q", v)
			}
			f.MaxTurns = n
		case a == "--model":
			v, ok := val("--model")
			if !ok {
				return nil, bad("--model requires a value", nil)
			}
			f.Model = v
		case a == "--permission-mode":
			v, ok := val("--permission-mode")
			if !ok {
				return nil, bad("--permission-mode requires a value", nil)
			}
			f.PermMode = v
		case a == "--dangerously-skip-permissions":
			f.SkipPerms = true
		case a == "--include-partial-messages":
			// accepted; deltas are always emitted in stream-json mode
		case a == "--allowed-tools", a == "--disallowed-tools", a == "--add-dir",
			a == "--append-system-prompt", a == "--system-prompt", a == "--mcp-config",
			a == "--config":
			if _, ok := val(a); !ok {
				return nil, bad("%s requires a value", a)
			}
		case a == "--help" || a == "-h":
			fmt.Fprint(os.Stdout, "usage: affer run [flags] [prompt]\n")
			return nil, ExitOK
		default:
			if strings.HasPrefix(a, "-") && len(a) > 1 {
				return nil, bad("unknown flag %q", a)
			}
			positional = append(positional, a)
		}
	}
	if len(positional) > 0 {
		f.Prompt = strings.Join(positional, " ")
	}
	return f, -1
}

// RunResult reports the outcome of a one-shot run.
type RunResult struct {
	SessionID string
	Text      string
	Reason    string
	Usage     *schema.Usage
}

// RunOnce executes a single-turn agent run, writing output per format.
// The returned int is the process exit code.
func (c *CLI) RunOnce(ctx context.Context, cfg *config.Config, flags *RunFlags) (RunResult, int) {
	st, err := store.Open(dbPath(cfg))
	if err != nil {
		fmt.Fprintf(c.err(), "affer: cannot open database: %v\n", err)
		return RunResult{}, ExitError
	}
	defer st.Close()

	model := cfg.Model.String()
	if flags.Model != "" {
		model = flags.Model
	}
	prov, price, err := c.resolveProvider(cfg, model)
	if err != nil {
		fmt.Fprintf(c.err(), "affer: %v\n", err)
		return RunResult{}, ExitError
	}
	defer prov.Close()

	titleModel := cfg.Agents["title"].Model.String()
	if titleModel != "" && titleModel != model {
		if tp, _, terr := c.resolveProvider(cfg, titleModel); terr == nil {
			defer tp.Close()
		}
	}

	perm := buildPermissionEngine(cfg, flags)
	bus := eventbus.NewBus()
	resolver := func(modelRef string) (ai.Provider, schema.ModelPrice, error) {
		if modelRef == "" || modelRef == model {
			return prov, price, nil
		}
		return c.resolveProvider(cfg, modelRef)
	}
	ag := agent.New(agent.Options{
		Model:           model,
		TitleModel:      titleModel,
		MaxRounds:       flags.MaxTurns,
		ProjectDir:      projectDir(),
		Store:           st,
		Bus:             bus,
		Perm:            perm,
		Registry:        tools.NewRegistry(),
		AutoCompact:     cfg.AutoCompact,
		ResolveProvider: resolver,
	})

	sessionID := flags.SessionID
	if sessionID == "" {
		sessionID = newSessionID()
	}
	resuming := false
	if flags.Resume == "latest" || flags.Continue {
		if last := latestSessionID(st, projectDir()); last != "" {
			sessionID = last
			resuming = true
		}
	}
	// Ensure a session row exists; the agent loop touches it.
	if !resuming {
		now := time.Now().UnixMilli()
		if _, err := st.CreateSession(&schema.Session{ID: sessionID, ProjectDir: projectDir(), TimeCreated: now, TimeUpdated: now}); err != nil {
			fmt.Fprintf(c.err(), "affer: %v\n", err)
			return RunResult{}, ExitError
		}
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGINT)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		select {
		case <-sig:
			cancel()
		case <-done:
		}
	}()
	defer close(done)

	evs, err := ag.RunSession(ctx, sessionID, flags.Prompt, nil)
	if err != nil {
		fmt.Fprintf(c.err(), "affer: %v\n", err)
		return RunResult{SessionID: sessionID}, ExitError
	}

	res := c.consumeEvents(c.out(), c.err(), evs, flags)
	res.SessionID = sessionID
	if res.Reason == string(schema.CompleteAborted) || ctx.Err() != nil {
		return res, ExitAborted
	}
	if res.Reason == string(schema.CompleteError) {
		return res, ExitError
	}
	return res, ExitOK
}

// buildPermissionEngine maps config permissions onto the engine.
func buildPermissionEngine(cfg *config.Config, flags *RunFlags) *permissions.Engine {
	pc := permissions.Config{ToolModes: map[string]permissions.Mode{}}
	switch {
	case flags != nil && flags.SkipPerms:
		pc.Mode = permissions.ModeBypass
	case flags != nil && flags.PermMode != "":
		pc.Mode = permissions.Mode(flags.PermMode)
	case cfg.Permissions.DefaultMode != "":
		pc.Mode = permissions.Mode(cfg.Permissions.DefaultMode)
	default:
		pc.Mode = permissions.ModeDefault
	}
	pc.Rules = permissions.Rules{
		Allow: cfg.Permissions.Rules.Allow,
		Ask:   cfg.Permissions.Rules.Ask,
		Deny:  cfg.Permissions.Rules.Deny,
	}
	pc.BashAllow = cfg.Permissions.BashAllow
	for tool, mode := range cfg.Permissions.Modes {
		pc.ToolModes[tool] = permissions.Mode(mode)
	}
	return &permissions.Engine{Cfg: pc, Session: &permissions.Session{Allowed: map[string]bool{}}}
}

// consumeEvents drains the agent event channel and renders output.
func (c *CLI) consumeEvents(out, errW io.Writer, evs <-chan schema.AgentEvent, flags *RunFlags) RunResult {
	var res RunResult
	format := flags.OutputFormat
	enc := json.NewEncoder(out)
	for ev := range evs {
		switch ev.Type {
		case "session":
			res.SessionID = ev.SessionID
			if format == "stream-json" {
				_ = enc.Encode(ev)
			}
		case "text_delta":
			res.Text += ev.Text
			switch format {
			case "stream-json":
				_ = enc.Encode(ev)
			case "json":
				// text accumulated; emitted at the end
			default:
				if !flags.Quiet {
					fmt.Fprint(out, ev.Text)
				}
			}
		case "complete":
			res.Reason = string(ev.Reason)
			res.Usage = ev.Usage
			if format == "stream-json" {
				_ = enc.Encode(ev)
			}
		case "error":
			if format == "stream-json" {
				_ = enc.Encode(ev)
			} else if !flags.Quiet {
				fmt.Fprintf(errW, "affer: %s\n", ev.Message)
			}
		default:
			if format == "stream-json" {
				_ = enc.Encode(ev)
			}
		}
	}
	switch format {
	case "json":
		_ = enc.Encode(map[string]any{
			"session_id": res.SessionID,
			"reason":     res.Reason,
			"result":     res.Text,
		})
	case "text":
		if !flags.Quiet {
			fmt.Fprintln(out)
		}
		if flags.Usage && res.Usage != nil {
			fmt.Fprintf(out, "usage: input=%d output=%d cache_read=%d cost=$%.6f\n",
				res.Usage.Input, res.Usage.Output, res.Usage.CacheRead, res.Usage.Cost)
		}
	}
	return res
}

// newSessionID mints a random session id.
func newSessionID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("sess_%x", b)
}

// latestSessionID returns the most recent session for the project.
func latestSessionID(st *store.Store, project string) string {
	sess, err := st.ListSessions(project, 1, true)
	if err != nil || len(sess) == 0 {
		return ""
	}
	return sess[0].ID
}
