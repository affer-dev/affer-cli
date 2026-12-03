package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var emberLogo = []string{
	"   ▄▄██████▄▄   ",
	" ▄████████████▄ ",
	" ▀▀▀▀▀▀▀▀▀▀▀▀▀▀ ",
	"▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀",
	"   ▀▀▀▀▀▀▀▀▀▀   ",
}

func logoStyles(t Theme) []lipgloss.Style {
	return []lipgloss.Style{t.LogoCrown, t.LogoMid, t.LogoBase, t.LogoBar1, t.LogoBar2}
}

func renderLogo(width int, t Theme) []string {
	styles := logoStyles(t)
	out := make([]string, len(emberLogo))
	for i, line := range emberLogo {
		out[i] = centered(line, width, styles[i])
	}
	return out
}

func renderTipLine(parts []string, width int) string {
	return fit(strings.Join(parts, ""), width)
}

func renderTips(width int, t Theme) []string {
	accent := func(s string) string { return t.Accent.Render(s) }
	primary := func(s string) string { return t.Text.Render(s) }
	muted := func(s string) string { return t.Dim.Render(s) }
	rows := []string{
		fit(t.TextStrong.Render("Tips for getting started"), width),
		strings.Repeat(" ", width),
		renderTipLine([]string{muted("Ask affer to edit files or run commands")}, width),
		strings.Repeat(" ", width),
		renderTipLine([]string{accent("/help"), muted(" for commands & shortcuts")}, width),
		strings.Repeat(" ", width),
		renderTipLine([]string{accent("/session"), muted(" to switch, rename, or delete chats")}, width),
		strings.Repeat(" ", width),
		renderTipLine([]string{primary("Esc"), muted(" or "), primary("Ctrl+C"), muted(" to interrupt · "), primary("Ctrl+C"), muted(" ×2 to quit")}, width),
	}
	return rows
}

func renderWelcomeLines(width int, t Theme) []string {
	cardW := min(width-4, 100)
	if cardW < 36 {
		cardW = min(36, width)
	}
	marginLeft := max(0, (width-cardW)/2)
	padX := 2
	if cardW >= 90 {
		padX = 3
	}
	contentW := max(20, cardW-2-padX*2)

	var rows []string
	if width < 80 {
		rows = append(rows,
			centered("EMBER ATELIER · MOCK 01", contentW, t.Eyebrow),
			centered("Welcome back, arkyyf!", contentW, t.TextStrong),
			strings.Repeat(" ", contentW),
		)
		rows = append(rows, renderLogo(contentW, t)...)
		rows = append(rows,
			strings.Repeat(" ", contentW),
			centered("openrouter/baidu/ernie-5.5-flash-preview:free · low effort", contentW, t.Secondary),
			centered(`C:\Users\arkyyf`, contentW, t.Dim),
			strings.Repeat(" ", contentW),
			horizontalRule(contentW, t),
			strings.Repeat(" ", contentW),
		)
		rows = append(rows, renderTips(contentW, t)...)
	} else {
		dividerText := " │ "
		if cardW >= 90 {
			dividerText = "  │  "
		}
		divider := t.Faint.Render(dividerText)
		divW := ansi.StringWidth(dividerText)
		avail := contentW - divW
		leftW := max(24, avail*44/100)
		rightW := avail - leftW

		left := []string{
			centered("EMBER ATELIER · MOCK 01", leftW, t.Eyebrow),
			centered("Welcome back, arkyyf!", leftW, t.TextStrong),
			strings.Repeat(" ", leftW),
		}
		left = append(left, renderLogo(leftW, t)...)
		left = append(left,
			strings.Repeat(" ", leftW),
			centered("openrouter/ernie-5.5-flash · low", leftW, t.Secondary),
			centered(`C:\Users\arkyyf`, leftW, t.Dim),
		)
		right := renderTips(rightW, t)
		rows = joinColumns(left, leftW, divider, right, rightW)
	}

	card := roundedShell("affer v0.0.3 · ember atelier", rows, cardW, padX, t, false)
	prefix := strings.Repeat(" ", marginLeft)
	out := []string{"", ""}
	for _, line := range card {
		out = append(out, prefix+line)
	}
	out = append(out,
		"",
		centered("a calm charcoal workspace · warm ember action · editorial measure", width, t.Dim),
	)
	return out
}

func renderUserMessage(text string, width int, t Theme) string {
	innerW := max(4, width-2)
	return t.UserMessage.Render(fit(text, innerW))
}

func appendWrapped(lines []string, text string, width int, st lipgloss.Style, indent string) []string {
	wrapW := max(20, width-ansi.StringWidth(indent))
	for _, line := range strings.Split(ansi.Wrap(text, wrapW, " \t-"), "\n") {
		lines = append(lines, indent+st.Render(line))
	}
	return lines
}

func renderToolLine(state, name, args, result string, t Theme) []string {
	dot := t.Dim.Render("●")
	switch state {
	case "done":
		dot = t.Success.Render("●")
	case "running":
		dot = t.Accent.Render("●")
	case "failed":
		dot = t.Error.Render("●")
	}
	line := dot + " " + t.Tool.Render(name)
	if args != "" {
		line += " " + t.Dim.Render("("+args+")")
	}
	out := []string{line}
	if result != "" {
		out = append(out, "  "+t.Dim.Render("└ "+result))
	}
	return out
}

func renderTranscriptLines(width int, t Theme) []string {
	measure := min(width, 92)
	out := []string{
		"",
		renderUserMessage("fix the failing layout tests", width, t),
		"",
		t.Dim.Render("✻ Thought (4 lines · ctrl+o to expand)"),
		"",
	}
	out = append(out, renderToolLine("done", "read", "internal/tui/theme.go", "mapped the production token roles", t)...)
	out = append(out, renderToolLine("done", "edit", "mock-tui/ember-atelier", "tuned surface, spacing, and focus hierarchy", t)...)
	out = append(out,
		"",
		t.TextStrong.Render("The regression is spacing, not structure."),
		"",
	)
	out = appendWrapped(out,
		"I kept affer's rounded-card architecture intact, then softened the contrast: warm ivory copy, restrained umber borders, and a single ember accent reserved for the active composer, selection, and primary hints.",
		measure, t.Text, "")
	out = append(out, "")
	out = appendWrapped(out,
		"The result should feel quieter and more premium without losing the immediate legibility of the current TUI.",
		measure, t.Secondary, "")
	out = append(out,
		"",
		"  "+t.Accent.Render("▍")+" "+t.Apricot.Render("Design rule — spend ember color only where the user must act."),
		"",
		"  "+t.Accent.Render("diff — visual language"),
		"  "+t.DiffNum.Render("    ")+t.Dim.Render("  surface   charcoal umber, transparent where possible"),
		"  "+t.DiffNum.Render("    ")+t.DiffAdd.Render("+ accent    ember coral for action only"),
		"  "+t.DiffNum.Render("    ")+t.DiffAdd.Render("+ measure   narrower editorial copy blocks"),
		"  "+t.DiffNum.Render("    ")+t.DiffDel.Render("- noise     heavy contrast and dense chrome"),
	)
	return out
}

func pickerRow(prefix, label, badge string, selected bool, width int, t Theme) string {
	leftW := ansi.StringWidth(prefix + label)
	badgeW := ansi.StringWidth(badge)
	if leftW+2+badgeW > width {
		label = ansi.Truncate(label, max(4, width-ansi.StringWidth(prefix)-badgeW-2), "…")
		leftW = ansi.StringWidth(prefix + label)
	}
	gap := max(1, width-leftW-badgeW)
	plain := prefix + label + strings.Repeat(" ", gap) + badge
	if selected {
		return t.Selection.Render(fit(plain, width))
	}
	prefixStyle := t.Accent
	if strings.HasPrefix(prefix, "✓") {
		prefixStyle = t.Success
	}
	return prefixStyle.Render(prefix) + t.Text.Render(label) + strings.Repeat(" ", gap) + t.Dim.Render(badge)
}

func renderConnectModal(width int, m mockModel) []string {
	t := m.theme
	boxW := min(68, max(38, width-8))
	if boxW > width-2 {
		boxW = width - 2
	}
	innerW := boxW - 4
	esc := t.Dim.Render("esc")
	title := fillBetween(t.TextStrong.Render("Connect an integration"), esc, innerW)

	rows := []string{
		title,
		"",
		fit(t.Dim.Render("Search"), innerW),
		"",
		fit(t.Eyebrow.Render("POPULAR"), innerW),
	}
	popular := []struct {
		prefix, label, badge string
	}{
		{"✓ ", "Google Gemini", "connected"},
		{"  ", "Anthropic", "ANTHROPIC_API_KEY"},
		{"  ", "OpenAI", "OPENAI_API_KEY"},
		{"✓ ", "OpenRouter", "connected"},
	}
	rowIndex := 0
	for _, item := range popular {
		rows = append(rows, pickerRow(item.prefix, item.label, item.badge, m.connectIndex == rowIndex, innerW, t))
		rowIndex++
	}
	rows = append(rows, fit(t.Eyebrow.Render("PROVIDERS"), innerW))
	providers := []struct {
		prefix, label, badge string
	}{
		{"  ", "DeepSeek", "DEEPSEEK_API_KEY"},
		{"  ", "Groq", "GROQ_API_KEY"},
		{"✓ ", "Ollama (Local)", "local / no key"},
	}
	for _, item := range providers {
		rows = append(rows, pickerRow(item.prefix, item.label, item.badge, m.connectIndex == rowIndex, innerW, t))
		rowIndex++
	}
	rows = append(rows,
		"",
		fit(t.Dim.Render("Configure key enter   Back esc"), innerW),
	)
	return panelShell(rows, boxW, 1, t)
}

func overlayModal(base []string, modal []string, width, height int, t Theme) []string {
	base = normalizeLines(base, width, height)
	modalW := 0
	for _, line := range modal {
		modalW = max(modalW, ansi.StringWidth(line))
	}
	modalH := len(modal)
	top := max(0, (height-modalH)/2)
	left := max(0, (width-modalW)/2)
	rightStart := left + modalW
	out := make([]string, height)
	for y := 0; y < height; y++ {
		plain := ansi.Strip(base[y])
		plain = fit(plain, width)
		if y < top || y >= top+modalH {
			if t.NoColor {
				out[y] = plain
			} else {
				out[y] = t.Dim.Render(plain)
			}
			continue
		}
		leftPart := ansi.Cut(plain, 0, left)
		rightPart := ""
		if rightStart < width {
			rightPart = ansi.Cut(plain, rightStart, width)
		}
		mline := fit(modal[y-top], modalW)
		if t.NoColor {
			out[y] = leftPart + mline + rightPart
		} else {
			out[y] = t.Dim.Render(leftPart) + mline + t.Dim.Render(rightPart)
		}
	}
	return out
}

func renderConnectWorkspace(base []string, width, height int, m mockModel) []string {
	return overlayModal(base, renderConnectModal(width, m), width, height, m.theme)
}

type commandRow struct {
	name string
	desc string
}

var mockCommands = []commandRow{
	{"/add-dir <dir>", "add an additional directory to session context"},
	{"/agent", "list configured agents and subagents"},
	{"/archive [session-id]", "archive the current session"},
	{"/backfill", "reconcile disk rollouts into SQLite"},
	{"/clear", "clear the conversation view"},
	{"/compact", "compact the session context"},
	{"/config", "show effective config"},
	{"/connect", "connect a provider API key"},
}

func renderCommandPalette(width int, t Theme, selected int) []string {
	innerW := max(24, width-4)
	contentW := innerW - 1 // reserve one cell for the scrollbar
	nameCol := 18
	for _, row := range mockCommands {
		nameCol = max(nameCol, ansi.StringWidth(row.name)+2)
	}
	nameCol = min(nameCol, max(16, min(32, contentW/2)))
	descCol := max(8, contentW-nameCol-3)

	headerRight := fmt.Sprintf("%d/46 · esc", selected+1)
	rows := []string{
		fillBetween(t.Eyebrow.Render("Commands"), t.Dim.Render(headerRight), innerW),
	}
	for i, row := range mockCommands {
		name := fit(row.name, nameCol)
		desc := ansi.Truncate(row.desc, descCol, "…")
		scrollbar := " "
		if len(mockCommands) > 0 {
			if i < 2 {
				scrollbar = "┃"
			} else {
				scrollbar = "│"
			}
		}
		if i == selected {
			plain := "● " + name + " " + desc
			rows = append(rows, t.Selection.Render(fit(plain, contentW))+t.Dim.Render(scrollbar))
			continue
		}
		left := "  " + name + " "
		rightPad := max(0, contentW-ansi.StringWidth(left)-ansi.StringWidth(desc))
		rows = append(rows, t.Text.Render(left)+t.Dim.Render(desc+strings.Repeat(" ", rightPad))+t.Dim.Render(scrollbar))
	}
	rows = append(rows, fit(t.Dim.Render("Select enter   Complete tab   Close esc"), innerW))
	return panelShell(rows, width, 1, t)
}

func renderCommandsWorkspace(width, height int, m mockModel) []string {
	popup := renderCommandPalette(width, m.theme, m.commandIndex)
	popupH := len(popup)
	baseH := max(0, height-popupH)
	base := normalizeLines(renderTranscriptLines(width, m.theme), width, baseH)
	out := append([]string{}, base...)
	for _, line := range popup {
		out = append(out, fit(line, width))
	}
	return normalizeLines(out, width, height)
}
