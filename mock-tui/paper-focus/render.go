package main

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type sceneKind int

const (
	sceneWelcome sceneKind = iota
	sceneTranscript
)

type overlayKind int

const (
	overlayNone overlayKind = iota
	overlayConnect
	overlayCommands
)

type mockState struct {
	scene   sceneKind
	overlay overlayKind
	input   string
	user    string
	model   string
	cwd     string
}

type panelRow struct {
	spans    []textSpan
	selected bool
	raised   bool
}

func sp(text string, tone spanTone) textSpan {
	return textSpan{text: text, tone: tone}
}

func line(spans ...textSpan) []textSpan {
	return spans
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func panelChrome(width, maxW int) (panelW, margin, padX, contentW int) {
	maxPanel := width - 4
	if maxPanel < 20 {
		maxPanel = width
	}
	panelW = minInt(maxW, maxPanel)
	if panelW < 12 {
		panelW = maxInt(1, width)
	}
	margin = maxInt(0, (width-panelW)/2)
	padX = 2
	if panelW >= 90 {
		padX = 3
	}
	contentW = panelW - 2 - padX*2
	if contentW < 4 {
		contentW = 4
	}
	return panelW, margin, padX, contentW
}

func edgePanelChrome(width int) (panelW, margin, padX, contentW int) {
	panelW = width - 2
	if panelW < 20 {
		panelW = width
	}
	margin = maxInt(0, (width-panelW)/2)
	padX = 1
	contentW = panelW - 2 - padX*2
	if contentW < 4 {
		contentW = 4
	}
	return panelW, margin, padX, contentW
}

func paperPadding(width int, t theme) string {
	if width <= 0 {
		return ""
	}
	return t.paperFill().Render(strings.Repeat(" ", width))
}

func renderSelectedSpans(spans []textSpan, width int, t theme) string {
	fit := fitSpans(spans, width, tonePaper)
	var b strings.Builder
	for _, part := range fit {
		b.WriteString(t.selection().Render(part.text))
	}
	return b.String()
}

func renderPanelTop(title string, panelW, margin int, t theme) string {
	prefix := strings.Repeat(" ", margin)
	if panelW < 4 {
		return prefix + t.paperRule().Render(strings.Repeat("─", maxInt(1, panelW)))
	}
	if title == "" {
		return prefix + t.paperRule().Render("╭"+strings.Repeat("─", panelW-2)+"╮")
	}
	left := "╭─ "
	right := "╮"
	avail := panelW - ansi.StringWidth(left) - ansi.StringWidth(right)
	title = ansi.Truncate(title, maxInt(1, avail-1), "…")
	fillW := panelW - ansi.StringWidth(left) - ansi.StringWidth(title) - ansi.StringWidth(right)
	if fillW < 2 {
		fillW = 2
	}
	return prefix +
		t.paperRule().Render(left) +
		t.paperTone(toneAccent).Render(title) +
		t.paperRule().Render(" "+strings.Repeat("─", fillW-1)+right)
}

func renderPaperPanel(title string, rows []panelRow, panelW, margin, padX int, t theme) []string {
	contentW := panelW - 2 - padX*2
	if contentW < 4 {
		contentW = 4
	}
	prefix := strings.Repeat(" ", margin)
	border := t.paperRule().Render("│")
	hPad := paperPadding(padX, t)
	blankInside := paperPadding(panelW-2, t)

	lines := []string{renderPanelTop(title, panelW, margin, t)}
	lines = append(lines, prefix+border+blankInside+border)
	for _, row := range rows {
		var content string
		rowPad := hPad
		switch {
		case row.selected:
			content = renderSelectedSpans(row.spans, contentW, t)
		case row.raised:
			content = renderRaisedPaperSpans(row.spans, contentW, t)
			if padX > 0 {
				rowPad = t.paperRaisedFill().Render(strings.Repeat(" ", padX))
			}
		default:
			content = renderSpans(row.spans, contentW, true, t)
		}
		lines = append(lines, prefix+border+rowPad+content+rowPad+border)
	}
	lines = append(lines, prefix+border+blankInside+border)
	lines = append(lines, prefix+t.paperRule().Render("╰"+strings.Repeat("─", maxInt(0, panelW-2))+"╯"))
	return lines
}

func centerSpans(spans []textSpan, width int) []textSpan {
	spans = truncateSpans(spans, width)
	used := spansWidth(spans)
	if used >= width {
		return spans
	}
	left := (width - used) / 2
	right := width - used - left
	out := []textSpan{sp(strings.Repeat(" ", left), tonePaper)}
	out = append(out, spans...)
	out = append(out, sp(strings.Repeat(" ", right), tonePaper))
	return out
}

func concatSpans(parts ...[]textSpan) []textSpan {
	var out []textSpan
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

func rowWithBadge(left []textSpan, badge string, width int) []textSpan {
	badgeW := ansi.StringWidth(badge)
	if badgeW >= width {
		return line(sp(ansi.Truncate(badge, width, "…"), toneFaint))
	}
	leftMax := width - badgeW - 1
	left = fitSpans(left, leftMax, tonePaper)
	used := spansWidth(left) + badgeW
	gap := maxInt(1, width-used)
	out := append([]textSpan{}, left...)
	out = append(out, sp(strings.Repeat(" ", gap), tonePaper))
	out = append(out, sp(badge, toneFaint))
	return out
}

func composeColumns(leftRows, rightRows [][]textSpan, leftW, rightW int, divider string) []panelRow {
	h := maxInt(len(leftRows), len(rightRows))
	divW := ansi.StringWidth(divider)
	divSpans := fitSpans(line(sp(divider, toneRule)), divW, tonePaper)
	rows := make([]panelRow, 0, h)
	for i := 0; i < h; i++ {
		var left, right []textSpan
		if i < len(leftRows) {
			left = leftRows[i]
		}
		if i < len(rightRows) {
			right = rightRows[i]
		}
		row := concatSpans(
			fitSpans(left, leftW, tonePaper),
			divSpans,
			fitSpans(right, rightW, tonePaper),
		)
		rows = append(rows, panelRow{spans: row})
	}
	return rows
}

func renderWelcomeLines(width int, st mockState, t theme) []string {
	panelW, margin, padX, contentW := panelChrome(width, 94)
	welcome := "Welcome back, " + st.user + "!"
	if st.user == "" {
		welcome = "Welcome to affer"
	}

	brandRowsFor := func(w int) [][]textSpan {
		return [][]textSpan{
			centerSpans(line(sp(welcome, toneBold)), w),
			nil,
			centerSpans(line(sp("A", toneBold)), w),
			centerSpans(line(sp("━━━━━━━", toneAccent)), w),
			centerSpans(line(sp("PAPER / FOCUS", toneFaint)), w),
			nil,
			centerSpans(line(sp(st.model, toneMuted)), w),
			centerSpans(line(sp(st.cwd, toneFaint)), w),
		}
	}

	notesRows := [][]textSpan{
		line(sp("Focus notes", toneBold)),
		nil,
		line(sp("Ask affer to edit files or run commands", toneMuted)),
		nil,
		line(sp("/help", toneAccent), sp(" for commands & shortcuts", toneMuted)),
		nil,
		line(sp("/session", toneAccent), sp(" to switch, rename, or delete chats", toneMuted)),
		nil,
		line(sp("Esc", toneInk), sp(" or ", toneMuted), sp("Ctrl+C", toneInk), sp(" to interrupt · ", toneMuted), sp("Ctrl+C ×2", toneInk), sp(" to quit", toneMuted)),
		nil,
	}

	var rows []panelRow
	if width >= 76 {
		divider := "  │  "
		if contentW < 70 {
			divider = " │ "
		}
		divW := ansi.StringWidth(divider)
		avail := contentW - divW
		leftW := avail * 43 / 100
		if leftW < 24 {
			leftW = 24
		}
		rightW := avail - leftW
		if rightW < 24 {
			rightW = 24
			leftW = avail - rightW
		}

		rows = composeColumns(brandRowsFor(leftW), notesRows, leftW, rightW, divider)
	} else {
		brandRows := brandRowsFor(contentW)
		rows = make([]panelRow, 0, len(brandRows)+len(notesRows)+3)
		for _, r := range brandRows {
			rows = append(rows, panelRow{spans: r})
		}
		rows = append(rows, panelRow{spans: line(sp(strings.Repeat("─", contentW), toneRule))})
		rows = append(rows, panelRow{})
		for _, r := range notesRows {
			rows = append(rows, panelRow{spans: r})
		}
	}
	return renderPaperPanel("affer v0.0.3", rows, panelW, margin, padX, t)
}

func workspaceLine(spans []textSpan, width int, t theme) string {
	return renderSpans(spans, width, false, t)
}

func renderUserBar(text string, width int, t theme) string {
	content := "  " + text
	content = ansi.Truncate(content, maxInt(1, width), "…")
	if w := ansi.StringWidth(content); w < width {
		content += strings.Repeat(" ", width-w)
	}
	return t.userBar().Render(content)
}

func renderTranscriptLines(width int, st mockState, t theme) []string {
	measure := minInt(86, width-8)
	if measure < 36 {
		measure = maxInt(20, width-2)
	}
	margin := maxInt(0, (width-measure)/2)
	prefix := strings.Repeat(" ", margin)
	add := func(lines *[]string, spans []textSpan) {
		*lines = append(*lines, prefix+workspaceLine(spans, measure, t))
	}

	var lines []string
	add(&lines, centerSpans(line(sp("affer v0.0.3", toneAccent), sp("  ·  paper focus", toneFaint)), measure))
	lines = append(lines, "")
	lines = append(lines, prefix+renderUserBar("Tighten the empty-state layout without losing the composer architecture.", measure, t))
	lines = append(lines, "")
	add(&lines, line(sp("● ", toneAccent), sp("read", toneBold), sp(" internal/tui/render.go", toneMuted)))
	add(&lines, line(sp("  └ 42 lines inspected", toneFaint)))
	add(&lines, line(sp("● ", toneAccent), sp("write", toneBold), sp(" mock-tui/paper-focus/theme.go", toneMuted)))
	add(&lines, line(sp("  └ editorial tokens drafted", toneFaint)))
	lines = append(lines, "")
	add(&lines, line(sp("The calm answer is already here: keep the workspace almost empty,", toneInk)))
	add(&lines, line(sp("let the composer stay bottom-docked, and reserve moss for the next action.", toneInk)))
	lines = append(lines, "")
	add(&lines, line(sp("Design decisions", toneBold)))
	add(&lines, line(sp("  • one measure, centered like a page", toneMuted)))
	add(&lines, line(sp("  • paper only for elevated cards and the composer", toneMuted)))
	add(&lines, line(sp("  • no decorative chrome beyond hairline rules", toneMuted)))
	return lines
}

func commandRow(name, desc string, width int) []textSpan {
	nameW := minInt(24, maxInt(16, width/3))
	name = ansi.Truncate(name, nameW, "…")
	if w := ansi.StringWidth(name); w < nameW {
		name += strings.Repeat(" ", nameW-w)
	}
	descW := maxInt(4, width-nameW-1)
	return line(sp(name, toneInk), sp(" ", tonePaper), sp(ansi.Truncate(desc, descW, "…"), toneMuted))
}

func renderCommandPalette(width int, t theme) []string {
	panelW, margin, padX, contentW := edgePanelChrome(width)
	rows := []panelRow{
		{spans: rowWithBadge(line(sp("Commands", toneBold)), "1/46 · esc", contentW)},
		{},
		{spans: commandRow("/add-dir <dir>", "add an additional directory to session context", contentW), selected: true},
		{spans: commandRow("/agent", "list configured agents and subagents", contentW)},
		{spans: commandRow("/archive [session-id]", "archive the current session", contentW)},
		{spans: commandRow("/backfill", "reconcile disk rollouts into SQLite", contentW)},
		{spans: commandRow("/clear", "clear the conversation view", contentW)},
		{spans: commandRow("/compact", "compact the session context", contentW)},
		{spans: commandRow("/config", "show effective config", contentW)},
		{spans: commandRow("/connect", "connect a provider API key", contentW)},
		{},
		{spans: line(sp("Select enter   Complete tab   Close esc", toneFaint))},
	}
	return renderPaperPanel("", rows, panelW, margin, padX, t)
}

func providerSpans(prefixText, name, badge string, width int, connected bool) []textSpan {
	prefixTone := toneFaint
	if connected {
		prefixTone = toneAccent
	}
	left := line(sp(prefixText, prefixTone), sp(name, toneInk))
	return rowWithBadge(left, badge, width)
}

func renderConnectLines(width int, t theme) []string {
	panelW := minInt(68, width-8)
	if panelW < 34 {
		panelW = maxInt(24, width-2)
	}
	padX := 2
	contentW := panelW - 2 - padX*2
	rows := []panelRow{
		{spans: rowWithBadge(line(sp("Connect an integration", toneBold)), "esc", contentW)},
		{},
		{spans: line(sp("Search", toneFaint)), raised: true},
		{},
		{spans: line(sp("Popular", toneAccent))},
		{spans: rowWithBadge(line(sp("✓ Google Gemini", toneInk)), "connected", contentW), selected: true},
		{spans: providerSpans("  ", "Anthropic", "ANTHROPIC_API_KEY", contentW, false)},
		{spans: providerSpans("  ", "OpenAI", "OPENAI_API_KEY", contentW, false)},
		{spans: providerSpans("✓ ", "OpenRouter", "connected", contentW, true)},
		{spans: line(sp("Providers", toneAccent))},
		{spans: providerSpans("  ", "DeepSeek", "DEEPSEEK_API_KEY", contentW, false)},
		{spans: providerSpans("  ", "Groq", "GROQ_API_KEY", contentW, false)},
		{spans: providerSpans("✓ ", "Ollama (Local)", "local / no key", contentW, true)},
		{},
		{spans: line(sp("Configure key enter   Back esc", toneFaint))},
	}
	return renderPaperPanel("", rows, panelW, 0, padX, t)
}

func renderInputCard(input string, width int, t theme) []string {
	padX := 2
	if width < 54 {
		padX = 1
	}
	contentW := width - 2 - padX*2
	if contentW < 4 {
		contentW = 4
	}
	border := t.paperRule().Render("│")
	hPad := paperPadding(padX, t)

	var contentSpans []textSpan
	if input == "" {
		contentSpans = line(
			sp("> ", toneAccent),
			sp("▏ ", toneAccent),
			sp(`Ask anything...  try "fix the failing tests"`, toneFaint),
		)
	} else {
		contentSpans = line(
			sp("> ", toneAccent),
			sp(input, toneInk),
			sp("▏", toneAccent),
		)
	}

	return []string{
		t.paperRule().Render("╭" + strings.Repeat("─", maxInt(0, width-2)) + "╮"),
		border + hPad + renderSpans(contentSpans, contentW, true, t) + hPad + border,
		t.paperRule().Render("╰" + strings.Repeat("─", maxInt(0, width-2)) + "╯"),
	}
}

func renderStatusLine(width int, st mockState, t theme) string {
	left := "context 0 tokens · $0.0000"
	model := st.model
	rightPlain := "● " + model
	if ansi.StringWidth(left)+2+ansi.StringWidth(rightPlain) > width {
		avail := maxInt(6, width-ansi.StringWidth(left)-4)
		model = ansi.Truncate(model, avail, "…")
		rightPlain = "● " + model
	}
	gap := maxInt(1, width-ansi.StringWidth(left)-ansi.StringWidth(rightPlain))
	return t.workspaceTone(toneMuted).Render(left) +
		strings.Repeat(" ", gap) +
		t.workspaceTone(toneAccent).Render("● ") +
		t.workspaceTone(toneMuted).Render(model)
}

func renderHintLine(width int, t theme) string {
	spans := line(
		sp("▸▸ bypass permissions on", toneAccent),
		sp(" (", toneFaint), sp("shift+tab", toneMuted), sp(") · ", toneFaint),
		sp("/help", toneMuted), sp(" · ", toneFaint),
		sp("/model", toneMuted), sp(" · ", toneFaint),
		sp("/session", toneMuted), sp(" · ", toneFaint),
		sp("ctrl+p", toneMuted), sp(" · ", toneFaint),
		sp("pgup/wheel", toneMuted), sp(" scroll", toneFaint),
	)
	return workspaceLine(spans, width, t)
}

func renderFooter(width int, st mockState, t theme) string {
	var parts []string
	parts = append(parts, "")
	if st.overlay == overlayCommands {
		parts = append(parts, renderCommandPalette(width, t)...)
		parts = append(parts, "")
	}
	parts = append(parts, renderStatusLine(width, st, t))
	parts = append(parts, renderInputCard(st.input, width, t)...)
	parts = append(parts, renderHintLine(width, t))
	return strings.Join(parts, "\n")
}

func renderBody(width, bodyH int, st mockState, t theme) string {
	var content []string
	centerVertically := false
	if st.scene == sceneTranscript {
		content = renderTranscriptLines(width, st, t)
	} else {
		content = renderWelcomeLines(width, st, t)
		centerVertically = true
	}

	out := make([]string, 0, bodyH)
	if len(content) > bodyH {
		content = content[:bodyH]
	}
	topPad := 0
	if centerVertically && len(content) < bodyH {
		topPad = (bodyH - len(content)) / 2
	}
	for i := 0; i < topPad; i++ {
		out = append(out, "")
	}
	out = append(out, content...)
	for len(out) < bodyH {
		out = append(out, "")
	}
	return strings.Join(out[:bodyH], "\n")
}

func compositeOverlay(base, modal string, width, height int, t theme) string {
	bgLines := strings.Split(normalizeCanvas(base, width, height), "\n")
	mLines := strings.Split(modal, "\n")
	mW := 0
	for _, ml := range mLines {
		if w := ansi.StringWidth(ml); w > mW {
			mW = w
		}
	}
	mH := len(mLines)
	top := maxInt(0, (height-mH)/2)
	left := maxInt(0, (width-mW)/2)
	rightStart := left + mW

	out := make([]string, height)
	for y := 0; y < height; y++ {
		plain := ansi.Strip(bgLines[y])
		if w := ansi.StringWidth(plain); w < width {
			plain += strings.Repeat(" ", width-w)
		} else if w > width {
			plain = ansi.Truncate(plain, width, "")
		}
		if y < top || y >= top+mH {
			out[y] = t.workspaceTone(toneFaint).Render(plain)
			continue
		}
		leftPart := ansi.Cut(plain, 0, left)
		rightPart := ""
		if rightStart < width {
			rightPart = ansi.Cut(plain, rightStart, width)
		}
		ml := mLines[y-top]
		if w := ansi.StringWidth(ml); w < mW {
			ml += strings.Repeat(" ", mW-w)
		}
		out[y] = t.workspaceTone(toneFaint).Render(leftPart) + ml + t.workspaceTone(toneFaint).Render(rightPart)
	}
	return strings.Join(out, "\n")
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func normalizeCanvas(s string, width, height int) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	for i, ln := range lines {
		w := ansi.StringWidth(ln)
		if w > width {
			ln = ansi.Truncate(ln, width, "")
		} else if w < width {
			ln += strings.Repeat(" ", width-w)
		}
		lines[i] = ln
	}
	return strings.Join(lines, "\n")
}

func renderMock(st mockState, width, height int, t theme) string {
	if width < 24 {
		width = 24
	}
	if height < 10 {
		height = 10
	}
	footer := renderFooter(width, st, t)
	footH := countLines(footer)
	bodyH := maxInt(1, height-footH)
	body := renderBody(width, bodyH, st, t)
	base := body + "\n" + footer
	if st.overlay == overlayConnect {
		modal := strings.Join(renderConnectLines(width, t), "\n")
		base = compositeOverlay(base, modal, width, height, t)
	}
	return normalizeCanvas(base, width, height)
}
