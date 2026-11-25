package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/affer-dev/affer/internal/schema"
	"github.com/charmbracelet/lipgloss"
)

// Status dot for tool row states.
const statusDot = "●"

// RenderConversation renders the stitched view model to a string.
// Pure: no terminal access. spinnerFrame is the current spinner glyph.
func RenderConversation(vm *ViewModel, t Theme, width int, spinnerFrame string) string {
	if width < 20 {
		width = 20
	}
	var b strings.Builder
	for _, m := range vm.Messages {
		switch m.Role {
		case schema.RoleUser:
			b.WriteString(t.UserMsg.Copy().Width(width).Render(m.Text))
			b.WriteString("\n")
		case schema.RoleAssistant:
			for _, row := range m.ToolRows {
				b.WriteString(renderToolRow(row, t, spinnerFrame))
				b.WriteString("\n")
			}
			if m.Thinking != nil && m.Thinking.Text != "" {
				b.WriteString(renderThinking(m.Thinking, t))
				b.WriteString("\n")
			}
			if txt := renderAssistantText(m.Text, t, width); txt != "" {
				b.WriteString(txt)
				b.WriteString("\n")
			}
			if m.Interrupt {
				b.WriteString(t.Error.Render("⏹ interrupted"))
				b.WriteString("\n")
			}
		}
	}
	if vm.Notice != "" {
		b.WriteString(t.StatusMsg.Render("• " + vm.Notice))
		b.WriteString("\n")
	}
	if vm.Error != "" {
		b.WriteString(t.Error.Render("error: " + vm.Error))
		b.WriteString("\n")
	}
	return b.String()
}

// renderToolRow renders one tool line in the Claude Code style: a
// status dot (green on success, red on error, dim while pending,
// accent while running), the tool name in the tool color, and the
// argument summary in dim parentheses. The result summary sits on the
// next line indented under a dim tree connector.
func renderToolRow(row *ToolRow, t Theme, spinnerFrame string) string {
	dot := t.Dim.Render(statusDot)
	switch row.State {
	case ToolRunning:
		dot = t.Accent.Render(statusDot)
	case ToolDone:
		dot = t.Success.Render(statusDot)
	case ToolFailed:
		dot = t.Error.Render(statusDot)
	}
	line := dot + " " + t.ToolName.Render(row.Tool)
	if args := fmtToolArgs(row.Args); args != "" {
		line += " " + t.Dim.Render("("+args+")")
	}
	if row.Result == "" {
		return line
	}
	if row.Expanded {
		return line + "\n" + renderResultBody(row, t)
	}
	connector := "  " + t.Dim.Render("└ ")
	if row.IsError {
		return line + "\n" + connector + t.Error.Render(row.Result)
	}
	return line + "\n" + connector + t.Dim.Render(row.Result)
}

// renderResultBody renders an expanded tool result. When the content
// looks like a unified diff it gets a gutter of dim line numbers and
// faint green/red backgrounds on +/- lines; other content is indented
// and dimmed.
func renderResultBody(row *ToolRow, t Theme) string {
	body := strings.TrimSuffix(row.Result, "\n")
	if lines := strings.Split(body, "\n"); isDiff(lines) {
		return renderDiffBlock(lines, t)
	}
	return t.Dim.Render(indent(body, "  "))
}

func isDiff(lines []string) bool {
	marks := 0
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "+"), strings.HasPrefix(l, "-"):
			marks++
		case strings.HasPrefix(l, "@@"), strings.HasPrefix(l, "diff --git"):
			marks += 2
		}
	}
	return marks >= 2
}

// renderDiffBlock renders diff lines with a dim line-number gutter and
// tinted backgrounds for added/removed lines.
func renderDiffBlock(lines []string, t Theme) string {
	var b strings.Builder
	num := 1
	for _, l := range lines {
		gutter := t.DiffNum.Render(fmt.Sprintf("%4d ", num))
		switch {
		case strings.HasPrefix(l, "diff --git"), strings.HasPrefix(l, "@@"):
			b.WriteString(t.Dim.Render(fmt.Sprintf("     %s", l)))
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
			b.WriteString(t.Dim.Render(fmt.Sprintf("     %s", l)))
		case strings.HasPrefix(l, "+"):
			b.WriteString(gutter + t.DiffAdd.Render("  "+l))
			num++
		case strings.HasPrefix(l, "-"):
			b.WriteString(t.DiffNum.Render("     ") + t.DiffDel.Render("  "+l))
		default:
			b.WriteString(gutter + t.Dim.Render("  "+l))
			num++
		}
		b.WriteString("\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func fmtToolArgs(args string) string {
	return args
}

// renderThinking renders the collapsible reasoning block with a
// ✻-prefixed header; the body is dim italic when expanded.
func renderThinking(tb *ThinkingBlock, t Theme) string {
	if !tb.Expanded {
		n := itoa(lineCount(tb.Text))
		word := "lines"
		if n == "1" {
			word = "line"
		}
		return t.Dim.Render("✻ Thought (" + n + " " + word + " · ctrl+o to expand)")
	}
	return t.Dim.Render("✻ Thinking…") + "\n" + t.Thinking.Render(indent(tb.Text, "  "))
}

// renderAssistantText styles final assistant text. A simple renderer:
// headings and inline code are emphasized with lipgloss styles (no
// external markdown dependency). Fenced code blocks are indented and
// dimmed.
func renderAssistantText(text string, t Theme, width int) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	var b strings.Builder
	inFence := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			b.WriteString(t.Dim.Render(trimmed))
			b.WriteString("\n")
			continue
		}
		if inFence {
			b.WriteString(t.Dim.Render("  " + line))
			b.WriteString("\n")
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "### "):
			b.WriteString(t.Accent.Bold(true).Render(trimmed[4:]))
		case strings.HasPrefix(trimmed, "## "):
			b.WriteString(t.Accent.Bold(true).Render(trimmed[3:]))
		case strings.HasPrefix(trimmed, "# "):
			b.WriteString(t.Accent.Bold(true).Render(trimmed[2:]))
		case strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* "):
			b.WriteString(t.Text.Render("  • " + trimmed[2:]))
		default:
			b.WriteString(t.Text.Render(clipLine(line, width)))
		}
		b.WriteString("\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func clipLine(s string, width int) string {
	if width <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= width {
		return s
	}
	return string(r[:width-1]) + "…"
}

func lineCount(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n") + 1
	if strings.HasSuffix(s, "\n") {
		n--
	}
	return n
}

func indent(s, pad string) string {
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = pad + l
	}
	return strings.Join(lines, "\n")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// RenderStatus renders the pulsing activity line while a run is in
// flight: `* Thinking… (2s · ↑ 274 tokens · esc to interrupt)`.
func RenderStatus(vm *ViewModel, t Theme, elapsed time.Duration) string {
	switch vm.Status {
	case schema.PhaseGenerating:
		return statusLine("Generating…", vm, t, elapsed)
	case schema.PhaseThinking:
		return statusLine("Thinking…", vm, t, elapsed)
	case schema.PhaseTool:
		return statusLine("Running tools…", vm, t, elapsed)
	case schema.PhaseWaitingPermission:
		return t.Error.Render("* Waiting for permission…")
	}
	return t.Dim.Render("")
}

func statusLine(label string, vm *ViewModel, t Theme, elapsed time.Duration) string {
	var parts []string
	if secs := int(elapsed.Seconds()); secs > 0 {
		parts = append(parts, itoa(secs)+"s")
	}
	if vm.OutputTokens > 0 {
		parts = append(parts, "↑ "+itoa(int(vm.OutputTokens))+" tokens")
	}
	parts = append(parts, "esc to interrupt")
	return t.Accent.Render("* "+label) + t.Dim.Render(" ("+strings.Join(parts, " · ")+")")
}

// RenderPrompt renders the minimal prompt area: a right-aligned model
// line, a thin rule, the accent ❯ prompt with the current buffer (or a
// dim placeholder), a closing rule, and the mode footer.
func RenderPrompt(input string, t Theme, width int, modelRef, mode string) string {
	if width < 20 {
		width = 20
	}
	var b strings.Builder

	// Right-aligned model line just above the rule.
	modelLine := t.Dim.Render("● " + modelRef + " · /model")
	if pad := width - lipgloss.Width(modelLine); pad > 0 {
		b.WriteString(strings.Repeat(" ", pad))
	}
	b.WriteString(modelLine + "\n")

	b.WriteString(t.Dim.Render(strings.Repeat("─", width)) + "\n")

	prompt := promptLine(input, t)
	b.WriteString(prompt + "\n")

	b.WriteString(t.Dim.Render(strings.Repeat("─", width)) + "\n")

	footer := t.Accent.Render("⏵⏵ "+ModeLabel(mode)) +
		t.Dim.Render(" (shift+tab to cycle) · ← for agents")
	b.WriteString(footer)
	return b.String()
}

func promptLine(input string, t Theme) string {
	caret := t.Accent.Render("❯")
	if input == "" {
		return caret + " " + t.Dim.Render(`try "fix the failing tests"`)
	}
	lines := SplitLines(strings.TrimRight(input, "\n"))
	if len(lines) == 1 {
		return caret + " " + t.Text.Render(lines[0])
	}
	return caret + " " + t.Text.Render(lines[0]) + t.Dim.Render(" … +"+itoa(len(lines)-1)+" lines")
}

// ModeLabel maps a permissions defaultMode value to the footer label.
func ModeLabel(mode string) string {
	switch mode {
	case "acceptEdits":
		return "accept edits on"
	case "plan":
		return "plan mode on"
	case "bypassPermissions":
		return "bypass permissions on"
	default:
		return "auto mode on"
	}
}

var _ = lipgloss.NewStyle // keep lipgloss import stable
