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

// bannerLogo is Blink: a small terminal companion with cat ears, a smile,
// and a live prompt block in its belly. Only two inks are used: the palette's
// orange accent and a grey panel, with NO_COLOR falling back to plain glyphs.
type logoTone int

const (
	logoOutline logoTone = iota // orange line work
	logoFill                    // orange features on the grey panel
	logoCursor                  // solid orange block, dark glyph
	logoMuted                   // grey feet
)

type logoSegment struct {
	text string
	tone logoTone
}

var bannerLogo = [][]logoSegment{
	{{"   ╭╮  ╭╮   ", logoOutline}},
	{{" ╭─┴┴──┴┴─╮ ", logoOutline}},
	{{" ││", logoOutline}, {" ●  ● ", logoFill}, {"││ ", logoOutline}},
	{{" ││", logoOutline}, {" ╰──╯ ", logoFill}, {"││ ", logoOutline}},
	{{" ╰┤", logoOutline}, {"  ", logoFill}, {"█", logoCursor}, {"   ", logoFill}, {"├╯ ", logoOutline}},
	{{" ╰──┬──┬──╯ ", logoOutline}},
	{{"    ╰─╯╰─╯  ", logoMuted}},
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
	logoTones := bannerLogoTones(t)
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
	for _, ll := range bannerLogo {
		w := 0
		for _, seg := range ll {
			w += ansi.StringWidth(seg.text)
		}
		if w >= leftW {
			var plain strings.Builder
			for _, seg := range ll {
				plain.WriteString(seg.text)
			}
			leftLines = append(leftLines, centerCell(plain.String(), logoTones[logoOutline]))
			continue
		}
		lpad := (leftW - w) / 2
		var line strings.Builder
		line.WriteString(bgStyle.Render(strings.Repeat(" ", lpad)))
		for _, seg := range ll {
			line.WriteString(logoTones[seg.tone].Render(seg.text))
		}
		line.WriteString(bgStyle.Render(strings.Repeat(" ", leftW-w-lpad)))
		leftLines = append(leftLines, line.String())
	}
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

// bannerLogoTones keeps Blink to two inks: accent orange and a grey panel.
// Every built-in palette supplies both; NO_COLOR returns plain styles.
func bannerLogoTones(t Theme) map[logoTone]lipgloss.Style {
	plain := lipgloss.NewStyle()
	tones := map[logoTone]lipgloss.Style{
		logoOutline: plain,
		logoFill:    plain,
		logoCursor:  plain,
		logoMuted:   plain,
	}
	if t.NoColor {
		return tones
	}
	colorOr := func(s, fallback string) lipgloss.Color {
		if s == "" {
			s = fallback
		}
		return lipgloss.Color(s)
	}
	accent := colorOr(t.Palette.Accent, "#D97757")
	greyPanel := colorOr(t.Palette.UserBar, "#2A2A2E")
	darkInk := colorOr(t.Palette.SelectFg, "#141414")
	withSurface := func(st lipgloss.Style) lipgloss.Style {
		return st.Background(t.surfaceBg())
	}
	return map[logoTone]lipgloss.Style{
		logoOutline: withSurface(t.Accent),
		logoFill:    lipgloss.NewStyle().Foreground(accent).Background(greyPanel),
		logoCursor:  lipgloss.NewStyle().Foreground(darkInk).Background(accent),
		logoMuted:   withSurface(t.Dim),
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
