package tui

import (
	"fmt"
	"sort"
	"strings"
)

// CommandDef is one registered slash command.
type CommandDef struct {
	Name string
	Desc string
	// NotPlumbed marks commands awaiting plumbing that does not exist
	// yet; executing them renders "not implemented yet" instead of
	// crashing.
	NotPlumbed bool
}

// builtins is the closed set of built-in slash commands.
var builtins = []CommandDef{
	{"help", "show available commands", false},
	{"exit", "quit affer", false},
	{"quit", "quit affer", false},
	{"clear", "clear the conversation view", false},
	{"new", "start a new session", false},
	{"resume", "pick a previous session", false},
	{"sessions", "list sessions", false},
	{"fork", "fork the current session", false},
	{"title", "show or set the session title", false},
	{"model", "show or switch the model", false},
	{"models", "list configured models", true},
	{"permissions", "show permission settings", true},
	{"mcp", "list configured MCP servers", false},
	{"tools", "list available tools", false},
	{"agent", "show the current agent config", true},
	{"subagents", "list subagent definitions", false},
	{"compact", "compact the session context", false},
	{"cost", "show accumulated cost", false},
	{"tokens", "show token usage", false},
	{"context", "show context/memory info", true},
	{"memory", "show loaded memory files", false},
	{"config", "show effective config", false},
	{"doctor", "diagnose configuration issues", true},
	{"hooks", "list configured hooks", false},
	{"lsp", "list configured LSP servers", false},
	{"theme", "show or switch the theme", false},
	{"export", "export the transcript", false},
	{"raw", "toggle raw (unstyled) output", true},
}

// Commands returns the built-in command table sorted by name.
func Commands() []CommandDef {
	out := append([]CommandDef(nil), builtins...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// IsBuiltin reports whether name is a built-in command.
func IsBuiltin(name string) bool {
	for _, c := range builtins {
		if c.Name == name {
			return true
		}
	}
	return false
}

// Controller is the seam between pure command parsing and the live UI.
// The Bubble Tea model implements it; tests can use a fake.
type Controller interface {
	// Print shows a notice line in the conversation view.
	Print(msg string)
	// Submit sends text as a user prompt to the agent.
	Submit(text string)
	// ClearMessages clears the conversation view.
	ClearMessages()
	// Exit requests program shutdown.
	Exit()
	// NotImplemented renders the standard not-implemented message.
	NotImplemented(name string)
	// Dynamic accessors/actions used by plumbed commands.
	SessionID() string
	SetSessionTitle(title string)
	SessionTitle() string
	ThemeName() string
	SetTheme(name string) bool
	ModelRef() string
	SetModel(ref string)
	CostAndTokens() (cost float64, in, out, cache int64)
	ListSessions() []SessionInfo
	ForkSession() error
	// NewSession starts a fresh empty session in place.
	NewSession()
	ExportTranscript(path string) error
	CompactSession() error
	ToolNames() []string
	SubagentNames() []string
	MCPServerNames() []string
	HookDescriptions() []string
	LSPServerNames() []string
	ConfigSummary() string
	MemorySummary() string
	CustomCommands() []string
	RunCustomCommand(name, args string) (string, bool)
}

// SessionInfo is one row for /sessions and the resume picker.
type SessionInfo struct {
	ID    string
	Title string
}

// Dispatch runs a parsed slash command against the controller. Custom
// commands (from internal/commands.Load) take precedence over builtins
// when the name is not builtin.
func Dispatch(p ParsedInput, c Controller) {
	if p.Kind != InputSlash {
		return
	}
	switch p.Name {
	case "help":
		var b strings.Builder
		b.WriteString("Commands:\n")
		for _, cmd := range Commands() {
			fmt.Fprintf(&b, "  /%-12s %s\n", cmd.Name, cmd.Desc)
		}
		for _, name := range c.CustomCommands() {
			fmt.Fprintf(&b, "  /%-12s custom command\n", name)
		}
		b.WriteString("Ctrl+C interrupts generation (twice to quit), Ctrl+D quits.")
		c.Print(strings.TrimSuffix(b.String(), "\n"))
	case "exit", "quit":
		c.Exit()
	case "clear":
		c.ClearMessages()
	case "new":
		c.NewSession()
	case "resume", "sessions":
		sessions := c.ListSessions()
		if len(sessions) == 0 {
			c.Print("no sessions found")
			return
		}
		var b strings.Builder
		b.WriteString("Sessions:\n")
		for _, s := range sessions {
			title := s.Title
			if title == "" {
				title = "(untitled)"
			}
			fmt.Fprintf(&b, "  %s  %s\n", s.ID, title)
		}
		c.Print(strings.TrimSuffix(b.String(), "\n"))
		if p.Name == "resume" {
			c.Print("(resume picker: not implemented yet — copy the session ID and restart)")
		}
	case "fork":
		if err := c.ForkSession(); err != nil {
			c.Print("fork failed: " + err.Error())
		}
	case "title":
		if p.Args == "" {
			c.Print("title: " + c.SessionTitle())
		} else {
			c.SetSessionTitle(p.Args)
			c.Print("title set")
		}
	case "model":
		if p.Args == "" {
			c.Print("model: " + c.ModelRef())
		} else {
			c.SetModel(p.Args)
			c.Print("model set (applies to the next session run)")
		}
	case "models":
		c.Print("model: " + c.ModelRef() + "\n(/models listing: not implemented yet)")
	case "theme":
		if p.Args == "" {
			c.Print("theme: " + c.ThemeName())
		} else if c.SetTheme(strings.ToLower(p.Args)) {
			c.Print("theme set to " + strings.ToLower(p.Args))
		} else {
			c.Print("unknown theme (built-ins: affer, catppuccin, gruvbox, tokyonight)")
		}
	case "compact":
		if err := c.CompactSession(); err != nil {
			c.Print("compact failed: " + err.Error())
		} else {
			c.Print("context compacted: older turns replaced with a summary")
		}
	case "cost":
		cost, in, out, cache := c.CostAndTokens()
		c.Print(fmt.Sprintf("cost $%.4f  in %s  out %s  cache %s",
			cost, humanTokens(in), humanTokens(out), humanTokens(cache)))
	case "tokens":
		_, in, out, cache := c.CostAndTokens()
		c.Print(fmt.Sprintf("tokens  in %s  out %s  cache %s", humanTokens(in), humanTokens(out), humanTokens(cache)))
	case "tools":
		c.Print("tools: " + strings.Join(c.ToolNames(), ", "))
	case "subagents":
		names := c.SubagentNames()
		if len(names) == 0 {
			c.Print("no subagents")
		} else {
			c.Print("subagents: " + strings.Join(names, ", "))
		}
	case "mcp":
		names := c.MCPServerNames()
		if len(names) == 0 {
			c.Print("no MCP servers configured")
		} else {
			c.Print("mcp servers: " + strings.Join(names, ", "))
		}
	case "hooks":
		hs := c.HookDescriptions()
		if len(hs) == 0 {
			c.Print("no hooks configured")
		} else {
			c.Print("hooks:\n  " + strings.Join(hs, "\n  "))
		}
	case "lsp":
		names := c.LSPServerNames()
		if len(names) == 0 {
			c.Print("no LSP servers configured")
		} else {
			c.Print("lsp servers: " + strings.Join(names, ", "))
		}
	case "memory":
		c.Print(c.MemorySummary())
	case "config":
		c.Print(c.ConfigSummary())
	case "export":
		path := p.Args
		if path == "" {
			path = fmt.Sprintf("affer-transcript-%s.md", strings.TrimPrefix(c.SessionID(), "sess_"))
		}
		if err := c.ExportTranscript(path); err != nil {
			c.Print("export failed: " + err.Error())
		} else {
			c.Print("exported to " + path)
		}
	case "raw", "permissions", "context", "doctor", "agent":
		c.NotImplemented(p.Name)
	default:
		// Custom commands expand to a prompt.
		if out, ok := c.RunCustomCommand(p.Name, p.Args); ok {
			c.Submit(out)
			return
		}
		c.Print("unknown command: /" + p.Name)
	}
}
