package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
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
	"/help for all commands",
	"Ctrl+C twice to quit",
}

// RenderBanner renders the two-column rounded welcome box with the app
// title embedded in the top border line. Pure: no terminal access.
func RenderBanner(in BannerInfo, t Theme, width int) string {
	if width < 40 {
		width = 40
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

	// Fixed column widths: left ~46%, right the rest minus the single
	// vertical separator column.
	const gap = 1
	leftW := (width - 4 - gap) * 9 / 16
	rightW := width - 4 - gap - leftW

	var leftLines []string
	centered := func(s string, st lipgloss.Style) string {
		return st.Copy().Width(leftW).Align(lipgloss.Center).Render(s)
	}
	leftLines = append(leftLines, centered(welcome, t.Text.Bold(true)))
	leftLines = append(leftLines, "")
	logoStyle := t.Accent.Copy().Width(leftW).Align(lipgloss.Center)
	leftLines = append(leftLines, strings.Split(logoStyle.Render(strings.Join(bannerLogo, "\n")), "\n")...)
	leftLines = append(leftLines, "")
	if meta != "" {
		leftLines = append(leftLines, centered(meta, t.Dim))
	}
	if in.Cwd != "" {
		leftLines = append(leftLines, centered(in.Cwd, t.Dim))
	}

	// --- right column: tips ---
	rightTitle := t.Accent.Render("Tips for getting started")
	var rightLines []string
	rightLines = append(rightLines, rightTitle)
	for i, tip := range bannerTips {
		if i > 0 {
			rightLines = append(rightLines, "")
		}
		tip = truncate(tip, rightW-2)
		rightLines = append(rightLines, t.Dim.Render(tip))
	}

	// Pad both columns to the same height.
	h := len(leftLines)
	if len(rightLines) > h {
		h = len(rightLines)
	}
	for len(leftLines) < h {
		leftLines = append(leftLines, strings.Repeat(" ", leftW))
	}
	for len(rightLines) < h {
		rightLines = append(rightLines, strings.Repeat(" ", rightW))
	}

	sep := strings.TrimSuffix(strings.Repeat(t.Border.Render("│")+"\n", h), "\n")
	leftBlock := lipgloss.NewStyle().Width(leftW).Render(strings.Join(leftLines, "\n"))
	rightBlock := lipgloss.NewStyle().PaddingLeft(1).Width(rightW).Render(strings.Join(rightLines, "\n"))
	body := lipgloss.JoinHorizontal(lipgloss.Top, leftBlock, sep, rightBlock)

	// --- wrap with borders; title embedded in the top line ---
	title := in.AppName
	if in.Version != "" {
		title += " v" + in.Version
	}
	innerW := leftW + gap + rightW
	dashes := maxInt(innerW-3-lipgloss.Width(title), 0)
	top := t.Accent.Render("╭─ " + title + " " + strings.Repeat("─", dashes) + "╮")
	bottom := t.Border.Render("╰" + strings.Repeat("─", innerW) + "╯")

	var b strings.Builder
	b.WriteString(top + "\n")
	side := t.Border.Render("│")
	for _, line := range strings.Split(body, "\n") {
		b.WriteString(side + " " + line + " " + side + "\n")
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
