package gates

import (
	"strings"
	"testing"

	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/tui"
)

// TestGate5ThemeRegistry verifies exactly 4 built-in themes with
// mutually distinct palettes.
func TestGate5ThemeRegistry(t *testing.T) {
	// Palette completeness is a registry check; NO_COLOR intentionally zeros
	// palette fields for rendering and is covered by the next test.
	t.Setenv("NO_COLOR", "0")
	names := tui.ThemeNames()
	if len(names) != 4 {
		t.Fatalf("ThemeNames() = %v, want exactly 4 themes", names)
	}
	want := map[string]bool{"affer": true, "catppuccin": true, "gruvbox": true, "tokyonight": true}
	for _, n := range names {
		if !want[n] {
			t.Errorf("unexpected theme %q", n)
		}
	}
	pals := map[string]tui.Palette{}
	for _, n := range names {
		th := tui.GetTheme(n)
		if th.Palette.Name != n {
			t.Errorf("GetTheme(%q).Palette.Name = %q", n, th.Palette.Name)
		}
		if th.Palette.Accent == "" || th.Palette.Bg == "" || th.Palette.Error == "" || th.Palette.Success == "" {
			t.Errorf("theme %q palette incomplete: %+v", n, th.Palette)
		}
		for other, op := range pals {
			if op == th.Palette {
				t.Errorf("themes %q and %q have identical palettes", other, n)
			}
		}
		pals[n] = th.Palette
	}
	// Unknown theme falls back to affer, not panic.
	if th := tui.GetTheme("nope"); th.Palette.Name != "affer" {
		t.Errorf("unknown theme fallback = %q", th.Palette.Name)
	}
}

// TestGate5NoColorZeroColor verifies NO_COLOR yields zero-color rendering.
func TestGate5NoColorZeroColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	if !tui.NoColor() {
		t.Fatal("NoColor() = false with NO_COLOR=1")
	}
	th := tui.GetTheme("affer")
	styles := []struct {
		name string
		out  string
	}{
		{"Text", th.Text.Render("hello")},
		{"Accent", th.Accent.Render("hello")},
		{"Error", th.Error.Render("hello")},
		{"Success", th.Success.Render("hello")},
		{"UserMsg", th.UserMsg.Render("hello")},
		{"Dim", th.Dim.Render("hello")},
	}
	for _, s := range styles {
		out := s.out
		if strings.ContainsRune(out, '\x1b') {
			t.Errorf("style %s with NO_COLOR renders ANSI escape: %q", s.name, out)
		}
		if !strings.Contains(out, "hello") {
			t.Errorf("style %s lost text: %q", s.name, out)
		}
	}
	// NO_COLOR=0 is not a request to disable colors.
	t.Setenv("NO_COLOR", "0")
	if tui.NoColor() {
		t.Fatal("NoColor() = true with NO_COLOR=0")
	}
}

// TestGate5StitchScriptedEvents folds a scripted []schema.AgentEvent
// sequence through the pure Stitch function and checks the view model.
func TestGate5StitchScriptedEvents(t *testing.T) {
	events := []schema.AgentEvent{
		{Type: "user_message", Text: "list the files"},
		{Type: "text_delta", Text: "Sure, "},
		{Type: "text_delta", Text: "checking."},
		{Type: "tool_start", CallID: "c1", Tool: "ls", Args: map[string]any{"path": "."}},
		{Type: "tool_result", CallID: "c1", Tool: "ls", Output: "a.txt\nb.txt"},
		{Type: "round_end", MessageID: "m1", Usage: &schema.Usage{Input: 120, Output: 30}},
		{Type: "text_delta", Text: "Found 2 files."},
		{Type: "complete", Reason: schema.CompleteDone},
	}
	vm := tui.Stitch(events)

	if !vm.Done {
		t.Fatal("vm.Done = false, want true after complete")
	}
	if vm.CompleteReason != schema.CompleteDone {
		t.Errorf("CompleteReason = %v, want %v", vm.CompleteReason, schema.CompleteDone)
	}
	if len(vm.Messages) != 4 { // user, pre-tool text, tool round (usage), final text
		t.Fatalf("messages = %d, want 4", len(vm.Messages))
	}
	if vm.Messages[0].Role != schema.RoleUser || vm.Messages[0].Text != "list the files" {
		t.Errorf("user message wrong: %+v", vm.Messages[0])
	}
	assistant := vm.Messages[1]
	if assistant.Text != "Sure, checking." {
		t.Errorf("assistant stitched text = %q, want %q", assistant.Text, "Sure, checking.")
	}
	toolMsg := vm.Messages[2]
	if len(toolMsg.ToolRows) != 1 {
		t.Fatalf("tool rows = %d, want 1", len(toolMsg.ToolRows))
	}
	row := toolMsg.ToolRows[0]
	if row.CallID != "c1" || row.Tool != "ls" || row.State != tui.ToolDone || row.IsError {
		t.Errorf("tool row wrong: %+v", row)
	}
	if !strings.Contains(row.Result, "a.txt") {
		t.Errorf("tool result preview = %q", row.Result)
	}
	if toolMsg.Usage == nil || toolMsg.Usage.Input != 120 || toolMsg.Usage.Output != 30 {
		t.Errorf("round_end usage not attached to tool message: %+v", toolMsg.Usage)
	}
	if vm.InputTokens != 120 || vm.OutputTokens != 30 {
		t.Errorf("usage not accumulated: in=%d out=%d", vm.InputTokens, vm.OutputTokens)
	}
	final := vm.Messages[len(vm.Messages)-1]
	if final.Text != "Found 2 files." {
		t.Errorf("final assistant text = %q", final.Text)
	}
	if got := vm.LatestAssistantText(); got != "Found 2 files." {
		t.Errorf("LatestAssistantText = %q", got)
	}

	// Error + interrupt path.
	vm2 := tui.Stitch([]schema.AgentEvent{
		{Type: "user_message", Text: "x"},
		{Type: "text_delta", Text: "partial"},
		{Type: "complete", Reason: schema.CompleteAborted},
	})
	if !vm2.Done || vm2.Messages[len(vm2.Messages)-1].Interrupt != true {
		t.Errorf("aborted completion not reflected: %+v", vm2.Messages[len(vm2.Messages)-1])
	}

	// Failed tool result.
	vm3 := tui.Stitch([]schema.AgentEvent{
		{Type: "tool_start", CallID: "e1", Tool: "bash", Args: map[string]any{"command": "false"}},
		{Type: "tool_result", CallID: "e1", Tool: "bash", Output: "boom", IsError: true},
	})
	if vm3.Messages[0].ToolRows[0].State != tui.ToolFailed || !vm3.Messages[0].ToolRows[0].IsError {
		t.Errorf("failed tool row wrong: %+v", vm3.Messages[0].ToolRows[0])
	}
}

// TestGate5SlashParseRouting verifies ParseInput routes 5 commands with
// arguments correctly.
func TestGate5SlashParseRouting(t *testing.T) {
	cases := []struct {
		raw  string
		name string
		args string
	}{
		{"/theme catppuccin", "theme", "catppuccin"},
		{"/model anthropic/claude-sonnet-5-5", "model", "anthropic/claude-sonnet-5-5"},
		{"/title   My Session Title ", "title", "My Session Title"},
		{"/FORK extra args here", "fork", "extra args here"}, // lowercased, args preserved
		{"/mcp list", "mcp", "list"},
	}
	for _, tc := range cases {
		p := tui.ParseInput(tc.raw)
		if p.Kind != tui.InputSlash {
			t.Errorf("ParseInput(%q).Kind = %v, want InputSlash", tc.raw, p.Kind)
			continue
		}
		if p.Name != tc.name {
			t.Errorf("ParseInput(%q).Name = %q, want %q", tc.raw, p.Name, tc.name)
		}
		if p.Args != tc.args {
			t.Errorf("ParseInput(%q).Args = %q, want %q", tc.raw, p.Args, tc.args)
		}
	}
	// Non-slash input is a prompt; bare slash command with no args.
	if p := tui.ParseInput("/help"); p.Kind != tui.InputSlash || p.Name != "help" || p.Args != "" {
		t.Errorf("bare /help = %+v", p)
	}
	if p := tui.ParseInput("just a prompt"); p.Kind != tui.InputPrompt {
		t.Errorf("plain prompt classified as %+v", p)
	}
	if p := tui.ParseInput("line1\nline2"); p.Kind != tui.InputMultiline {
		t.Errorf("multiline classified as %+v", p)
	}
	// The 5 routed names must all be builtins.
	for _, name := range []string{"theme", "model", "title", "fork", "mcp"} {
		if !tui.IsBuiltin(name) {
			t.Errorf("%q not a builtin command", name)
		}
	}
}
