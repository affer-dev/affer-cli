package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func lineCount(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(strings.TrimSuffix(s, "\n"), "\n") + 1
}

func splitLines(s string) []string {
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// fit pads or truncates one rendered line to an exact cell width. ansi-aware
// measurement is essential because most rows contain styled spans.
func fit(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := ansi.StringWidth(s)
	if w > width {
		return ansi.Truncate(s, width, "…")
	}
	if w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return s
}

func centered(s string, width int, st lipgloss.Style) string {
	s = ansi.Truncate(s, width, "…")
	sw := ansi.StringWidth(s)
	if sw >= width {
		return st.Render(s)
	}
	left := (width - sw) / 2
	right := width - sw - left
	return strings.Repeat(" ", left) + st.Render(s) + strings.Repeat(" ", right)
}

func normalizeLines(lines []string, width, height int) []string {
	out := make([]string, 0, height)
	for _, line := range lines {
		if len(out) == height {
			break
		}
		out = append(out, fit(line, width))
	}
	for len(out) < height {
		out = append(out, strings.Repeat(" ", width))
	}
	return out
}

// roundedShell wraps content rows in a rounded border with exact cell widths.
// rows must already fit width-2-(padX*2); the shell contributes the border and
// one blank row of breathing room at the top and bottom.
func roundedShell(title string, rows []string, width, padX int, t Theme, warm bool) []string {
	width = max(20, width)
	innerW := max(8, width-2-padX*2)
	border := t.Border
	if warm {
		border = t.Accent
	}

	topBody := strings.Repeat("─", width-2)
	if title != "" {
		title = ansi.Truncate(title, max(4, width-8), "…")
		prefixW := 4 + ansi.StringWidth(title) // ╭─ + space + title + trailing space
		dashes := max(0, width-prefixW-1)
		top := border.Render("╭─ ") + t.Accent.Render(title) + border.Render(" "+strings.Repeat("─", dashes)+"╮")
		topBody = top
	} else {
		topBody = border.Render("╭" + topBody + "╮")
	}

	side := border.Render("│")
	hPad := strings.Repeat(" ", padX)
	blank := side + strings.Repeat(" ", width-2) + side
	out := []string{topBody, blank}
	for _, row := range rows {
		row = fit(row, innerW)
		out = append(out, side+hPad+row+hPad+side)
	}
	out = append(out, blank, border.Render("╰"+strings.Repeat("─", width-2)+"╯"))
	return out
}

// panelShell is a plain rounded box used for modals and popups. The title is
// inside the content, matching affer's overlay architecture.
func panelShell(rows []string, width, padX int, t Theme) []string {
	width = max(20, width)
	innerW := max(8, width-2-padX*2)
	side := t.Border.Render("│")
	hPad := strings.Repeat(" ", padX)
	out := []string{
		t.Border.Render("╭" + strings.Repeat("─", width-2) + "╮"),
		side + strings.Repeat(" ", width-2) + side,
	}
	for _, row := range rows {
		out = append(out, side+hPad+fit(row, innerW)+hPad+side)
	}
	out = append(out,
		side+strings.Repeat(" ", width-2)+side,
		t.Border.Render("╰"+strings.Repeat("─", width-2)+"╯"),
	)
	return out
}

func joinColumns(left []string, leftW int, divider string, right []string, rightW int) []string {
	h := max(len(left), len(right))
	for len(left) < h {
		left = append(left, strings.Repeat(" ", leftW))
	}
	for len(right) < h {
		right = append(right, strings.Repeat(" ", rightW))
	}
	out := make([]string, h)
	for i := 0; i < h; i++ {
		out[i] = fit(left[i], leftW) + divider + fit(right[i], rightW)
	}
	return out
}

func horizontalRule(width int, t Theme) string {
	return t.Rule.Render(strings.Repeat("─", max(0, width)))
}

func fillBetween(left, right string, width int) string {
	if width <= 0 {
		return ""
	}
	lw := ansi.StringWidth(left)
	rw := ansi.StringWidth(right)
	if lw+2+rw > width {
		remaining := max(4, width-rw-2)
		left = ansi.Truncate(left, remaining, "…")
		lw = ansi.StringWidth(left)
	}
	gap := max(1, width-lw-rw)
	return left + strings.Repeat(" ", gap) + right
}

// renderApp composes the two-region architecture shared with production affer:
// a spacious workspace on top and a persistent bottom composer/status cluster.
func renderApp(m mockModel) string {
	width := max(40, m.width)
	height := max(24, m.height)
	composer := renderComposer(m, width)
	composerH := lineCount(composer)
	workspaceH := max(12, height-composerH)
	workspace := renderWorkspace(m, width, workspaceH)
	return strings.Join(workspace, "\n") + "\n" + composer
}

func renderWorkspace(m mockModel, width, height int) []string {
	switch m.scene {
	case sceneTranscript:
		return normalizeLines(renderTranscriptLines(width, m.theme), width, height)
	case sceneConnect:
		base := normalizeLines(renderTranscriptLines(width, m.theme), width, height)
		return renderConnectWorkspace(base, width, height, m)
	case sceneCommands:
		return renderCommandsWorkspace(width, height, m)
	default:
		return normalizeLines(renderWelcomeLines(width, m.theme), width, height)
	}
}

func renderComposer(m mockModel, width int) string {
	t := m.theme
	width = max(40, width)
	var b strings.Builder

	leftPlain := "context 0 tokens · $0.0000"
	left := t.Dim.Render(leftPlain)
	model := "openrouter/baidu/ernie-5.5-flash-preview:free"
	rightPlain := "● " + model
	right := t.Success.Render("● ") + t.Secondary.Render(model)
	statusWidth := width
	if ansi.StringWidth(leftPlain)+2+ansi.StringWidth(rightPlain) > width {
		availableRight := max(12, width-ansi.StringWidth(leftPlain)-2)
		modelClip := ansi.Truncate(model, max(4, availableRight-2), "…")
		right = t.Success.Render("● ") + t.Secondary.Render(modelClip)
	}
	b.WriteString(fit(fillBetween(left, right, statusWidth), width) + "\n")

	padX := 2
	if width < 56 {
		padX = 1
	}
	innerW := width - 2 - padX*2
	input := composerInputForScene(m.scene)
	var inputRow string
	if input == "" {
		placeholder := `Ask anything...  try "fix the failing tests"`
		inputRow = t.Accent.Render("> ") + t.Apricot.Render("▏") + t.Dim.Render(placeholder)
	} else {
		inputRow = t.Accent.Render("> ") + t.Text.Render(input) + t.Apricot.Render("▏")
	}
	inputRow = fit(inputRow, innerW)

	topBottom := strings.Repeat("─", width-2)
	cardBorder := t.Accent
	b.WriteString(cardBorder.Render("╭"+topBottom+"╮") + "\n")
	hPad := strings.Repeat(" ", padX)
	b.WriteString(cardBorder.Render("│") + hPad + inputRow + hPad + cardBorder.Render("│") + "\n")
	b.WriteString(cardBorder.Render("╰"+topBottom+"╯") + "\n")

	mode := t.Warning.Render("▸▸ bypass permissions on")
	hints := t.Dim.Render(" (") + t.Secondary.Render("shift+tab") + t.Dim.Render(") · ") +
		t.Secondary.Render("/help") + t.Dim.Render(" · ") +
		t.Secondary.Render("/model") + t.Dim.Render(" · ") +
		t.Secondary.Render("/session") + t.Dim.Render(" · ") +
		t.Secondary.Render("ctrl+p")
	scroll := t.Dim.Render(" · ") + t.Secondary.Render("pgup/wheel") + t.Dim.Render(" scroll")
	sceneHint := t.Dim.Render(" · ") + t.Secondary.Render("tab") + t.Dim.Render(" scenes")
	footer := mode + hints
	if ansi.StringWidth(footer+scroll) <= width {
		footer += scroll
	}
	if ansi.StringWidth(footer+sceneHint) <= width {
		footer += sceneHint
	}
	b.WriteString(fit(footer, width))
	return b.String()
}

func composerInputForScene(s scene) string {
	switch s {
	case sceneCommands:
		return "/"
	case sceneConnect:
		return ""
	default:
		return ""
	}
}

func snapshotForScene(sceneName string, width, height int, noColor bool) (string, error) {
	s, err := parseScene(sceneName)
	if err != nil {
		return "", err
	}
	m := newMockModel()
	m.scene = s
	m.width = width
	m.height = height
	if noColor {
		m.theme = NewTheme(emberAtelierPalette, true)
	}
	return renderApp(m), nil
}

func parseScene(name string) (scene, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "welcome", "home":
		return sceneWelcome, nil
	case "transcript", "chat":
		return sceneTranscript, nil
	case "connect", "integrations":
		return sceneConnect, nil
	case "commands", "command", "slash":
		return sceneCommands, nil
	default:
		return sceneWelcome, fmt.Errorf("unknown scene %q (want welcome, transcript, connect, or commands)", name)
	}
}
