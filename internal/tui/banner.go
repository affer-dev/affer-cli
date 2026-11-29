package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// BannerInfo carries everything the welcome banner displays.
type BannerInfo struct {
	AppName string // e.g. "affer"
	Version string // e.g. "0.2.0"
	User    string // username; empty shows "Welcome to affer"
	Model   string // model ref from config
	Effort  string // reasoning effort; may be empty
	Cwd     string // project directory
}

// bannerLogo is a tiny ASCII creature glyph, Claude-Code-style.
var bannerLogo = []string{
	"╭─────╮",
	"│ ◉ ◉ │",
	"│  ▽  │",
	"╰┬───┬╯",
	" ╰───╯ ",
}

// bannerTips is the right-hand column content.
var bannerTips = []string{
	"Ask affer to edit files or run commands",
	"/help for commands & shortcuts",
	"/session to switch, rename, or delete chats",
	"Esc or Ctrl+C to interrupt · Ctrl+C ×2 to quit",
}

// RenderBanner renders the two-column rounded welcome card in the unified
// affer model-selector surface theme. Pure: no terminal access.
func RenderBanner(in BannerInfo, t Theme, width int) string {
	if width < 40 {
		width = 40
	}

	surfaceBg := t.surfaceBg()
	bgStyle := lipgloss.NewStyle()
	if !t.NoColor {
		bgStyle = bgStyle.Background(surfaceBg)
	}

	// --- left column: welcome, logo, meta ---
	welcome := "Welcome to " + in.AppName
	if in.User != "" {
		welcome = "Welcome back, " + in.User + "!"
	}
	meta := in.Model
	if in.Effort != "" {
		meta = in.Model + " · " + in.Effort
	}

	const gap = 1
	leftW := (width - 4 - gap) * 9 / 16
	rightW := width - 4 - gap - leftW

	centerCell := func(s string, st lipgloss.Style) string {
		s = ansi.Truncate(s, leftW, "…")
		w := ansi.StringWidth(s)
		if w >= leftW {
			return st.Render(s)
		}
		lpad := (leftW - w) / 2
		rpad := leftW - w - lpad
		return bgStyle.Render(strings.Repeat(" ", lpad)) + st.Render(s) + bgStyle.Render(strings.Repeat(" ", rpad))
	}

	welcomeStyle := t.Text.Copy()
	if !t.NoColor {
		welcomeStyle = welcomeStyle.Background(surfaceBg).Bold(true)
	}
	logoStyle := t.Accent.Copy()
	if !t.NoColor {
		logoStyle = logoStyle.Background(surfaceBg)
	}
	dimSurf := t.Dim.Copy()
	if !t.NoColor {
		dimSurf = dimSurf.Background(surfaceBg)
	}
	borderSurf := t.Border.Copy()
	if !t.NoColor {
		borderSurf = borderSurf.Background(surfaceBg)
	}

	var leftLines []string
	leftLines = append(leftLines, centerCell(welcome, welcomeStyle))
	leftLines = append(leftLines, bgStyle.Render(strings.Repeat(" ", leftW)))
	for _, ll := range bannerLogo {
		leftLines = append(leftLines, centerCell(ll, logoStyle))
	}
	leftLines = append(leftLines, bgStyle.Render(strings.Repeat(" ", leftW)))
	if meta != "" {
		leftLines = append(leftLines, centerCell(meta, dimSurf))
	}
	if in.Cwd != "" {
		leftLines = append(leftLines, centerCell(in.Cwd, dimSurf))
	}

	// --- right column: tips ---
	rightCell := func(s string, st lipgloss.Style) string {
		avail := maxInt(1, rightW-1)
		s = ansi.Truncate(s, avail, "…")
		pad := maxInt(0, avail-ansi.StringWidth(s))
		return bgStyle.Render(" ") + st.Render(s) + bgStyle.Render(strings.Repeat(" ", pad))
	}
	rightTitleStyle := t.ToolName.Copy()
	if !t.NoColor {
		rightTitleStyle = rightTitleStyle.Background(surfaceBg).Bold(true)
	}
	var rightLines []string
	rightLines = append(rightLines, rightCell("Tips for getting started", rightTitleStyle))
	for i, tip := range bannerTips {
		if i > 0 {
			rightLines = append(rightLines, bgStyle.Render(strings.Repeat(" ", rightW)))
		}
		rightLines = append(rightLines, rightCell(tip, dimSurf))
	}

	// Pad both columns to the same height.
	h := len(leftLines)
	if len(rightLines) > h {
		h = len(rightLines)
	}
	for len(leftLines) < h {
		leftLines = append(leftLines, bgStyle.Render(strings.Repeat(" ", leftW)))
	}
	for len(rightLines) < h {
		rightLines = append(rightLines, bgStyle.Render(strings.Repeat(" ", rightW)))
	}

	// --- wrap with rounded borders on the elevated card surface ---
	title := in.AppName
	if in.Version != "" {
		title += " v" + in.Version
	}
	innerW := leftW + gap + rightW
	dashes := maxInt(innerW+2-3-ansi.StringWidth(title), 0)

	titleStyle := t.Accent.Copy()
	if !t.NoColor {
		titleStyle = titleStyle.Background(surfaceBg).Bold(true)
	}
	top := borderSurf.Render("╭─ ") + titleStyle.Render(title) + borderSurf.Render(" "+strings.Repeat("─", dashes)+"╮")
	bottom := borderSurf.Render("╰" + strings.Repeat("─", innerW+2) + "╯")
	side := borderSurf.Render("│")
	sep := borderSurf.Render("│")
	sp := bgStyle.Render(" ")

	var b strings.Builder
	b.WriteString(top + "\n")
	for i := 0; i < h; i++ {
		b.WriteString(side + sp + leftLines[i] + sep + rightLines[i] + sp + side + "\n")
	}
	b.WriteString(bottom)
	return b.String()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
