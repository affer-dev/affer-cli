package tui

import (
	"strings"
	"testing"
)

// fakeController records controller calls for Dispatch tests.
type fakeController struct {
	prints     []string
	submits    []string
	exited     bool
	cleared    bool
	notImpl    []string
	theme      string
	themeSet   bool
	title      string
	titleSet   bool
	model      string
	forked     bool
	compacted  bool
	exportPath string
	customs    []string
}

func (f *fakeController) Print(msg string)           { f.prints = append(f.prints, msg) }
func (f *fakeController) Submit(text string)         { f.submits = append(f.submits, text) }
func (f *fakeController) ClearMessages()             { f.cleared = true }
func (f *fakeController) Exit()                      { f.exited = true }
func (f *fakeController) NotImplemented(name string) { f.notImpl = append(f.notImpl, name) }
func (f *fakeController) SessionID() string          { return "sess_1" }
func (f *fakeController) SetSessionTitle(t string)   { f.title, f.titleSet = t, true }
func (f *fakeController) SessionTitle() string       { return f.title }
func (f *fakeController) ThemeName() string          { return f.theme }
func (f *fakeController) SetTheme(n string) bool     { f.themeSet = true; return n == "gruvbox" }
func (f *fakeController) ModelRef() string           { return f.model }
func (f *fakeController) SetModel(ref string)        { f.model = ref }
func (f *fakeController) CostAndTokens() (float64, int64, int64, int64) {
	return 0.1234, 1000, 200, 50
}
func (f *fakeController) ListSessions() []SessionInfo {
	return []SessionInfo{{ID: "s1", Title: "one"}, {ID: "s2", Title: ""}}
}
func (f *fakeController) ForkSession() error              { f.forked = true; return nil }
func (f *fakeController) NewSession()                     {}
func (f *fakeController) ExportTranscript(p string) error { f.exportPath = p; return nil }
func (f *fakeController) CompactSession() error           { f.compacted = true; return nil }
func (f *fakeController) ToolNames() []string             { return []string{"read", "bash"} }
func (f *fakeController) SubagentNames() []string         { return []string{"task"} }
func (f *fakeController) MCPServerNames() []string        { return nil }
func (f *fakeController) HookDescriptions() []string {
	return []string{"PreToolUse: echo hi"}
}
func (f *fakeController) LSPServerNames() []string { return nil }
func (f *fakeController) ConfigSummary() string    { return "cfg" }
func (f *fakeController) MemorySummary() string    { return "mem" }
func (f *fakeController) CustomCommands() []string { return f.customs }
func (f *fakeController) RunCustomCommand(name, args string) (string, bool) {
	if name == "project:fix" {
		return "expanded: " + args, true
	}
	return "", false
}

func TestCommandRegistryMinimum(t *testing.T) {
	cmds := Commands()
	if len(cmds) < 28 {
		t.Fatalf("want at least 28 builtin commands, got %d", len(cmds))
	}
	want := []string{"help", "exit", "quit", "clear", "new", "resume", "sessions", "fork",
		"title", "model", "models", "permissions", "mcp", "tools", "agent", "subagents",
		"compact", "cost", "tokens", "context", "memory", "config", "doctor", "hooks",
		"lsp", "theme", "export", "raw"}
	for _, w := range want {
		if !IsBuiltin(w) {
			t.Errorf("missing builtin /%s", w)
		}
	}
}

func TestDispatchRouting(t *testing.T) {
	f := &fakeController{theme: "affer", model: "anthropic/claude"}
	cases := []struct {
		input string
		check func(*fakeController) bool
		desc  string
	}{
		{"/help", func(f *fakeController) bool { return len(f.prints) > 0 && strings.Contains(f.prints[0], "/help") }, "help lists commands"},
		{"/exit", func(f *fakeController) bool { return f.exited }, "exit"},
		{"/quit", func(f *fakeController) bool { return f.exited }, "quit"},
		{"/clear", func(f *fakeController) bool { return f.cleared }, "clear"},
		{"/title new name", func(f *fakeController) bool { return f.titleSet && f.title == "new name" }, "title set"},
		{"/title", func(f *fakeController) bool { return len(f.prints) > 0 && strings.Contains(f.prints[0], "title:") }, "title show"},
		{"/theme gruvbox", func(f *fakeController) bool { return f.themeSet }, "theme set"},
		{"/theme bogus", func(f *fakeController) bool { return strings.Contains(f.prints[len(f.prints)-1], "unknown theme") }, "theme bogus"},
		{"/model gpt/gpt-4", func(f *fakeController) bool { return f.model == "gpt/gpt-4" }, "model set"},
		{"/cost", func(f *fakeController) bool { return strings.Contains(f.prints[len(f.prints)-1], "$0.1234") }, "cost"},
		{"/tokens", func(f *fakeController) bool { return strings.Contains(f.prints[len(f.prints)-1], "in 1.0k") }, "tokens"},
		{"/fork", func(f *fakeController) bool { return f.forked }, "fork"},
		{"/compact", func(f *fakeController) bool { return f.compacted }, "compact"},
		{"/export /tmp/x.md", func(f *fakeController) bool { return f.exportPath == "/tmp/x.md" }, "export"},
		{"/sessions", func(f *fakeController) bool { return strings.Contains(f.prints[0], "s1  one") }, "sessions"},
		{"/mcp", func(f *fakeController) bool { return strings.Contains(f.prints[0], "no MCP") }, "mcp empty"},
		{"/hooks", func(f *fakeController) bool { return strings.Contains(f.prints[0], "PreToolUse") }, "hooks"},
		{"/doctor", func(f *fakeController) bool { return len(f.notImpl) == 1 && f.notImpl[0] == "doctor" }, "doctor not implemented"},
		{"/bogus", func(f *fakeController) bool { return strings.Contains(f.prints[0], "unknown command") }, "unknown"},
		{"/project:fix args", func(f *fakeController) bool { return len(f.submits) == 1 && f.submits[0] == "expanded: args" }, "custom command"},
	}
	for _, c := range cases {
		f = &fakeController{}
		Dispatch(ParseInput(c.input), f)
		if !c.check(f) {
			t.Errorf("%s (%s): failed", c.desc, c.input)
		}
	}
}

func TestDispatchNonSlashIsNoop(t *testing.T) {
	f := &fakeController{}
	Dispatch(ParseInput("just a prompt"), f)
	if len(f.prints) != 0 || len(f.submits) != 0 {
		t.Errorf("dispatch must ignore non-slash input")
	}
}

func TestHelpListsCustomCommands(t *testing.T) {
	f := &fakeController{customs: []string{"user:deploy"}}
	Dispatch(ParseInput("/help"), f)
	out := strings.Join(f.prints, "\n")
	if !strings.Contains(out, "/user:deploy") {
		t.Errorf("help missing custom command: %q", out)
	}
}
