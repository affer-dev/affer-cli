package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type surfaceMode int

const (
	surfaceConsole surfaceMode = iota
	surfaceCommands
	surfaceConnect
)

var pulseFrames = []string{"◌", "◍", "●", "◍"}

func clip(s string, width int) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(s, width, "…")
}

func padTo(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if w := ansi.StringWidth(s); w > width {
		return clip(s, width)
	} else if w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return s
}

func centerStyled(s string, width int, st lipgloss.Style) string {
	s = clip(s, width)
	sw := ansi.StringWidth(s)
	if sw >= width {
		return st.Render(s)
	}
	left := (width - sw) / 2
	right := width - sw - left
	return strings.Repeat(" ", left) + st.Render(s) + strings.Repeat(" ", right)
}

func spreadLine(leftPlain, rightPlain string, width int, leftRender, rightRender func(string) string) string {
	if width <= 0 {
		return ""
	}
	left := leftPlain
	right := rightPlain
	rightW := ansi.StringWidth(right)
	if rightW+2 >= width {
		return leftRender(clip(left, width))
	}
	availLeft := width - rightW - 2
	if availLeft < 8 {
		shrink := 8 - availLeft
		right = clip(right, max(4, rightW-shrink))
		rightW = ansi.StringWidth(right)
		availLeft = width - rightW - 2
	}
	left = clip(left, max(1, availLeft))
	gap := max(1, width-ansi.StringWidth(left)-ansi.StringWidth(right))
	return leftRender(left) + strings.Repeat(" ", gap) + rightRender(right)
}

func renderRoundedPanel(lines []string, width, padX, padY int, border lipgloss.Style) string {
	if width < 8 {
		width = 8
	}
	if padX < 0 {
		padX = 0
	}
	innerW := width - 2
	contentW := width - 2 - padX*2
	if contentW < 1 {
		contentW = 1
	}

	var b strings.Builder
	b.WriteString(border.Render("╭" + strings.Repeat("─", innerW) + "╮"))
	blank := strings.Repeat(" ", contentW)
	writeRow := func(row string) {
		b.WriteString("\n")
		b.WriteString(border.Render("│"))
		b.WriteString(strings.Repeat(" ", padX))
		b.WriteString(padTo(row, contentW))
		b.WriteString(strings.Repeat(" ", padX))
		b.WriteString(border.Render("│"))
	}
	for i := 0; i < padY; i++ {
		writeRow(blank)
	}
	for _, row := range lines {
		writeRow(row)
	}
	for i := 0; i < padY; i++ {
		writeRow(blank)
	}
	b.WriteString("\n")
	b.WriteString(border.Render("╰" + strings.Repeat("─", innerW) + "╯"))
	return b.String()
}

func renderTitledPanel(title string, rows []string, width, padX, padY int, t Theme, hot bool) string {
	if width < 20 {
		width = 20
	}
	border := t.Border
	if hot {
		border = t.HotBorder
	}
	innerW := width - 2
	contentW := width - 2 - padX*2
	if contentW < 8 {
		contentW = 8
	}
	titleClip := clip(title, max(4, width-8))
	dashes := max(0, width-5-ansi.StringWidth(titleClip))

	var b strings.Builder
	b.WriteString(border.Render("╭─ ") + t.Title.Render(titleClip) + border.Render(" "+strings.Repeat("─", dashes)+"╮"))
	blank := strings.Repeat(" ", contentW)
	writeRow := func(row string) {
		b.WriteString("\n")
		b.WriteString(border.Render("│"))
		b.WriteString(strings.Repeat(" ", padX))
		b.WriteString(padTo(row, contentW))
		b.WriteString(strings.Repeat(" ", padX))
		b.WriteString(border.Render("│"))
	}
	for i := 0; i < padY; i++ {
		writeRow(blank)
	}
	for _, row := range rows {
		writeRow(row)
	}
	for i := 0; i < padY; i++ {
		writeRow(blank)
	}
	b.WriteString("\n")
	b.WriteString(border.Render("╰" + strings.Repeat("─", innerW) + "╯"))
	return b.String()
}

func indentLines(block string, columns int) string {
	if columns <= 0 {
		return block
	}
	prefix := strings.Repeat(" ", columns)
	lines := strings.Split(block, "\n")
	for i := range lines {
		lines[i] = prefix + lines[i]
	}
	return strings.Join(lines, "\n")
}

type logoTone int

const (
	logoMagenta logoTone = iota
	logoViolet
	logoCyan
	logoDim
)

type logoSegment struct {
	text string
	tone logoTone
}

// neonLogo reinterprets affer's sunrise mark as an angular orbital uplink:
// a signal spire over a hard telemetry horizon.
var neonLogo = [][]logoSegment{
	{{"      ▄▄▄      ", logoMagenta}},
	{{"    ▄▄", logoMagenta}, {"███", logoViolet}, {"▄▄    ", logoMagenta}},
	{{"  ▄▄", logoViolet}, {"███████", logoCyan}, {"▄▄  ", logoViolet}},
	{{"▄▄", logoCyan}, {"███████████", logoViolet}, {"▄▄", logoCyan}},
	{{"▀▀▀▀▀▀▀▀", logoCyan}, {"▀▀▀▀▀▀▀", logoViolet}},
}

func logoStyle(t Theme, tone logoTone) lipgloss.Style {
	if t.NoColor {
		return lipgloss.NewStyle()
	}
	switch tone {
	case logoMagenta:
		return t.Magenta
	case logoViolet:
		return t.Violet
	case logoCyan:
		return t.Cyan
	default:
		return t.Dim
	}
}

func renderLogoLines(width int, t Theme) []string {
	out := make([]string, 0, len(neonLogo))
	for _, segments := range neonLogo {
		var plain strings.Builder
		for _, seg := range segments {
			plain.WriteString(seg.text)
		}
		lineW := ansi.StringWidth(plain.String())
		if lineW >= width {
			out = append(out, centerStyled(plain.String(), width, logoStyle(t, logoCyan)))
			continue
		}
		left := (width - lineW) / 2
		right := width - lineW - left
		var line strings.Builder
		line.WriteString(strings.Repeat(" ", left))
		for _, seg := range segments {
			line.WriteString(logoStyle(t, seg.tone).Render(seg.text))
		}
		line.WriteString(strings.Repeat(" ", right))
		out = append(out, line.String())
	}
	return out
}

func renderOpsLine(key, value string, width int, t Theme) string {
	if width <= 0 {
		return ""
	}
	keyW := 9
	sepW := 2
	if width < 24 {
		keyW = max(5, width/3)
	}
	valueW := max(1, width-keyW-sepW)
	keyPart := padTo(key, keyW)
	valuePart := padTo(clip(value, valueW), valueW)
	return t.Violet.Render(keyPart) + t.Dim.Render(strings.Repeat(" ", sepW)) + t.Secondary.Render(valuePart)
}

func renderBanner(width int, t Theme) string {
	if width < 40 {
		width = 40
	}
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

	welcome := "Welcome back, operator!"
	title := "affer v0.0.3 · neon operations"

	var rows []string
	if width < 80 {
		rows = append(rows, centerStyled(welcome, contentW, t.Text.Bold(true)))
		rows = append(rows, strings.Repeat(" ", contentW))
		rows = append(rows, renderLogoLines(contentW, t)...)
		rows = append(rows, strings.Repeat(" ", contentW))
		rows = append(rows, centerStyled(mockModelRef, contentW, t.Secondary))
		rows = append(rows, centerStyled(mockWorkspace, contentW, t.Dim))
		rows = append(rows, strings.Repeat(" ", contentW))
		rows = append(rows, t.Dim.Render(strings.Repeat("─", contentW)))
		rows = append(rows, strings.Repeat(" ", contentW))
		rows = append(rows, padTo(t.Section.Render("OPS BRIEFING"), contentW))
		rows = append(rows, strings.Repeat(" ", contentW))
		rows = append(rows, renderOpsLine("ROUTE", "Edit files or run commands", contentW, t))
		rows = append(rows, renderOpsLine("KEYS", "/help · /model · /session", contentW, t))
		rows = append(rows, renderOpsLine("CONTROL", "Esc interrupt · Ctrl+C ×2 quit", contentW, t))
		rows = append(rows, renderOpsLine("MODE", "bypass permissions · telemetry live", contentW, t))
	} else {
		divText := " │ "
		if cardW >= 90 {
			divText = "  │  "
		}
		divW := ansi.StringWidth(divText)
		avail := contentW - divW
		leftW := avail * 43 / 100
		if leftW < 22 {
			leftW = 22
		}
		rightW := avail - leftW

		leftLines := []string{
			centerStyled(welcome, leftW, t.Text.Bold(true)),
			strings.Repeat(" ", leftW),
		}
		leftLines = append(leftLines, renderLogoLines(leftW, t)...)
		leftLines = append(leftLines, strings.Repeat(" ", leftW))
		leftLines = append(leftLines, centerStyled(mockModelRef, leftW, t.Secondary))
		leftLines = append(leftLines, centerStyled(mockWorkspace, leftW, t.Dim))

		rightLines := []string{
			padTo(t.Section.Render("OPS BRIEFING"), rightW),
			strings.Repeat(" ", rightW),
			renderOpsLine("ROUTE", "Edit files or run commands", rightW, t),
			renderOpsLine("KEYS", "/help · /model · /session", rightW, t),
			renderOpsLine("CONTROL", "Esc interrupt · Ctrl+C ×2 quit", rightW, t),
			renderOpsLine("MODE", "bypass permissions · telemetry live", rightW, t),
		}

		h := max(len(leftLines), len(rightLines))
		for len(leftLines) < h {
			leftLines = append(leftLines, strings.Repeat(" ", leftW))
		}
		for len(rightLines) < h {
			rightLines = append(rightLines, strings.Repeat(" ", rightW))
		}
		div := t.Dim.Render(divText)
		rows = make([]string, h)
		for i := 0; i < h; i++ {
			rows[i] = leftLines[i] + div + rightLines[i]
		}
	}

	panel := renderTitledPanel(title, rows, cardW, padX, 1, t, false)
	return indentLines(panel, marginLeft)
}

func renderToolLine(name, args, meta string, width int, t Theme, running bool, frame int) string {
	if width <= 0 {
		return ""
	}
	right := meta
	rightW := ansi.StringWidth(right)
	if rightW+2 >= width {
		right = ""
		rightW = 0
	}
	maxLeft := width - rightW
	if right != "" {
		maxLeft -= 2
	}
	nameW := ansi.StringWidth(name)
	availArgs := maxLeft - nameW - 5
	if availArgs < 4 {
		plain := clip("● "+name+" ("+args+")", width)
		return t.Dim.Render(plain)
	}
	args = clip(args, availArgs)
	leftW := nameW + ansi.StringWidth(args) + 5
	gap := width - leftW - rightW
	if right == "" {
		gap = 0
	}
	if gap < 0 {
		gap = 0
	}

	dot := t.Success.Render("●")
	if running {
		dot = t.Cyan.Render(pulseFrames[frame%len(pulseFrames)])
	}
	line := dot + " " + t.Cyan.Bold(true).Render(name) + " " + t.Dim.Render("("+args+")")
	if right != "" {
		line += strings.Repeat(" ", gap) + t.Dim.Render(right)
	}
	return line
}

func renderTranscript(width int, t Theme, frame int) []string {
	user := padTo("  run a preflight audit before the release", width)
	headingPlain := "RELEASE GATE · GREEN"
	bodyPlain := "Preflight is clean. 184 tests passed in 4.8s; telemetry latency is elevated but non-blocking."
	metaPlain := "confidence 0.97 · blast radius low · next action: tag v0.0.3-rc.1"

	heading := t.Success.Bold(true).Render("RELEASE GATE") + t.Dim.Render(" · ") + t.Magenta.Bold(true).Render("GREEN")
	if ansi.StringWidth(headingPlain) > width {
		heading = t.Success.Bold(true).Render(clip(headingPlain, width))
	}

	meta := t.Dim.Render("confidence ") + t.Cyan.Render("0.97") + t.Dim.Render(" · blast radius ") + t.Violet.Render("low") + t.Dim.Render(" · next action: ") + t.Magenta.Render("tag v0.0.3-rc.1")
	if ansi.StringWidth(metaPlain) > width {
		meta = t.Dim.Render(clip(metaPlain, width))
	}

	return []string{
		t.UserBar.Render(user),
		"",
		t.Dim.Italic(true).Render(clip("✻ Thought (6 lines · ctrl+o to expand)", width)),
		renderToolLine("scan.repository", "git status · go vet", "184 files · clean", width, t, false, frame),
		t.Dim.Render(clip("  └ 0 security findings · 3 warnings triaged", width)),
		renderToolLine("test.unit", "go test ./...", "184 passed · 4.8s", width, t, false, frame),
		t.Dim.Render(clip("  └ coverage 81.4% · no flakes", width)),
		heading,
		t.Text.Render(clip(bodyPlain, width)),
		meta,
	}
}

func workspaceLines(width int, t Theme, frame int) []string {
	lines := strings.Split(renderBanner(width, t), "\n")
	if width >= 64 {
		lines = append(lines, "")
		lines = append(lines, renderTranscript(width, t, frame)...)
	}
	return lines
}

func renderStatusRow(width int, t Theme, frame int) string {
	pulse := pulseFrames[frame%len(pulseFrames)]
	left := pulse + " ctx 18.4k/200k (9%) · $0.0312 · p95 84ms"
	right := "● " + mockModelRef
	return spreadLine(left, right, width,
		func(s string) string { return t.Dim.Render(s) },
		func(s string) string {
			if strings.HasPrefix(s, "● ") {
				return t.Cyan.Render("● ") + t.Secondary.Render(strings.TrimPrefix(s, "● "))
			}
			return t.Secondary.Render(s)
		})
}

func renderInputCard(width int, input string, t Theme) string {
	if width < 24 {
		width = 24
	}
	padX := 1
	if width >= 40 {
		padX = 2
	}
	contentW := width - 2 - padX*2
	if contentW < 12 {
		contentW = 12
	}

	var line string
	if input == "" {
		placeholder := `Ask anything...  try "fix the failing tests"`
		avail := max(1, contentW-3)
		ph := clip(placeholder, avail)
		pad := max(0, contentW-3-ansi.StringWidth(ph))
		line = t.Cyan.Bold(true).Render("> ") + t.Cyan.Render("▏") + t.Dim.Render(ph) + strings.Repeat(" ", pad)
	} else {
		avail := max(1, contentW-3)
		text := clip(input, avail)
		pad := max(0, contentW-3-ansi.StringWidth(text))
		line = t.Cyan.Bold(true).Render("> ") + t.Text.Render(text) + t.Cyan.Render("▏") + strings.Repeat(" ", pad)
	}
	return renderRoundedPanel([]string{line}, width, padX, 0, t.HotBorder)
}

func renderHintRow(width int, t Theme) string {
	mode := t.Warning.Bold(true).Render("▸▸ bypass permissions on")
	rest := t.Dim.Render(" (") +
		t.Key.Render("shift+tab") + t.Dim.Render(") · ") +
		t.Key.Render("/help") + t.Dim.Render(" · ") +
		t.Key.Render("/model") + t.Dim.Render(" · ") +
		t.Key.Render("/session") + t.Dim.Render(" · ") +
		t.Key.Render("ctrl+p") + t.Dim.Render(" · ") +
		t.Key.Render("pgup/wheel") + t.Dim.Render(" scroll")
	left := mode + rest
	right := t.Violet.Render("tab surfaces") + t.Dim.Render(" · ") + t.Key.Render("q") + t.Dim.Render(" quit")
	if ansi.StringWidth(left)+2+ansi.StringWidth(right) <= width {
		gap := width - ansi.StringWidth(left) - ansi.StringWidth(right)
		return left + strings.Repeat(" ", gap) + right
	}
	return clip(left, width)
}

func renderComposer(width int, input string, t Theme, frame int) string {
	return strings.Join([]string{
		renderStatusRow(width, t, frame),
		renderInputCard(width, input, t),
		renderHintRow(width, t),
	}, "\n")
}

func renderCommandPopup(width int, t Theme) string {
	if width < 32 {
		width = 32
	}
	innerW := width - 4
	contentW := innerW - 1 // reserve one cell for the scrollbar rail
	if contentW < 20 {
		contentW = 20
	}

	header := spreadLine("COMMANDS", "1/46 · esc", innerW,
		func(s string) string { return t.Section.Render(s) },
		func(s string) string { return t.Dim.Render(s) })
	rows := []string{header}

	nameCol := 23
	if contentW < 62 {
		nameCol = 18
	}
	metaW := 0
	if contentW >= 58 {
		metaW = 8
	}
	descCol := contentW - 2 - nameCol - 1
	if metaW > 0 {
		descCol -= 1 + metaW
	}
	if descCol < 8 {
		descCol = 8
	}

	for i, item := range mockCommands {
		prefix := "  "
		if i == 0 {
			prefix = "● "
		}
		name := padTo(clip(item.Name, nameCol), nameCol)
		desc := padTo(clip(item.Desc, descCol), descCol)
		plain := prefix + name + " " + desc
		if metaW > 0 {
			plain += " " + padTo(clip(item.Meta, metaW), metaW)
		}
		sb := "│"
		if i == 0 {
			sb = "┃"
		}
		if i == 0 {
			rows = append(rows, t.Selection.Render(padTo(plain, contentW))+t.Dim.Render(sb))
			continue
		}
		row := t.Violet.Render(prefix) + t.Cyan.Bold(true).Render(name) + " " + t.Dim.Render(desc)
		if metaW > 0 {
			row += " " + t.Magenta.Render(padTo(clip(item.Meta, metaW), metaW))
		}
		rows = append(rows, row+t.Dim.Render(sb))
	}

	footer := spreadLine("Select enter   Complete tab   Close esc", "46 indexed", innerW,
		func(s string) string { return t.Dim.Render(s) },
		func(s string) string { return t.Violet.Render(s) })
	rows = append(rows, footer)
	return renderRoundedPanel(rows, width, 1, 0, t.Violet)
}

func renderProviderRow(item providerItem, selected bool, width int, t Theme) string {
	badge := clip(item.Badge, min(24, max(10, width/3)))
	badgeW := ansi.StringWidth(badge)
	leftMax := width - badgeW
	if badgeW > 0 {
		leftMax -= 2
	}
	prefix := "  "
	if item.Connected {
		prefix = "✓ "
	}
	leftPlain := clip(prefix+item.Name, max(4, leftMax))
	midPad := strings.Repeat(" ", max(1, width-ansi.StringWidth(leftPlain)-badgeW))
	plain := leftPlain + midPad + badge
	if selected {
		return t.Selection.Render(padTo(plain, width))
	}
	prefixStyle := t.Violet
	if item.Connected {
		prefixStyle = t.Success
	}
	trimmedLeft := strings.TrimPrefix(leftPlain, prefix)
	return prefixStyle.Render(prefix) + t.Text.Render(trimmedLeft) + t.Dim.Render(midPad+badge)
}

func renderConnectModal(width int, t Theme) string {
	boxW := min(68, max(38, width-8))
	if boxW > width {
		boxW = width
	}
	innerW := boxW - 4

	title := spreadLine("Connect an integration", "esc", innerW,
		func(s string) string { return t.Text.Bold(true).Render(s) },
		func(s string) string { return t.Dim.Render(s) })
	rows := []string{
		title,
		"",
		t.Dim.Render("Search"),
		"",
	}

	selectedRow := 1
	for i, item := range mockProviders {
		if item.Header {
			rows = append(rows, padTo(t.Section.Render(item.Name), innerW))
			continue
		}
		rows = append(rows, renderProviderRow(item, i == selectedRow, innerW, t))
	}
	rows = append(rows, "")
	rows = append(rows, padTo(t.Dim.Render("Configure key enter   Back esc"), innerW))
	return renderRoundedPanel(rows, boxW, 1, 1, t.Violet)
}

func renderFooter(width int, surface surfaceMode, t Theme, frame int) string {
	input := ""
	if surface == surfaceCommands {
		input = "/"
	}
	parts := []string{""}
	if surface == surfaceCommands {
		parts = append(parts, strings.Split(renderCommandPopup(width, t), "\n")...)
	}
	parts = append(parts, strings.Split(renderComposer(width, input, t, frame), "\n")...)
	return strings.Join(parts, "\n")
}

func fitLines(lines []string, count int) []string {
	if count < 0 {
		count = 0
	}
	out := append([]string(nil), lines...)
	if len(out) > count {
		out = out[len(out)-count:]
	}
	for len(out) < count {
		out = append(out, "")
	}
	return out
}

func renderBase(width, height int, surface surfaceMode, t Theme, frame int) string {
	footer := renderFooter(width, surface, t, frame)
	footerLines := strings.Split(footer, "\n")
	viewportH := height - len(footerLines)
	if viewportH < 3 {
		viewportH = 3
	}
	body := workspaceLines(width, t, frame)
	if len(body) < viewportH {
		topPad := (viewportH - len(body)) / 2
		padded := make([]string, 0, viewportH)
		for i := 0; i < topPad; i++ {
			padded = append(padded, "")
		}
		padded = append(padded, body...)
		body = padded
	}
	body = fitLines(body, viewportH)

	lines := append(body, footerLines...)
	if len(lines) > height {
		lines = lines[len(lines)-height:]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return strings.Join(lines[:height], "\n")
}

func compositeOverlay(baseView, overlay string, width, height int, t Theme) string {
	if width <= 0 || height <= 0 {
		return overlay
	}
	bgLines := strings.Split(baseView, "\n")
	for len(bgLines) < height {
		bgLines = append(bgLines, "")
	}
	if len(bgLines) > height {
		bgLines = bgLines[:height]
	}

	overlayLines := strings.Split(overlay, "\n")
	overlayH := len(overlayLines)
	overlayW := 0
	for _, line := range overlayLines {
		if w := ansi.StringWidth(line); w > overlayW {
			overlayW = w
		}
	}
	top := max(0, (height-overlayH)/2)
	left := max(0, (width-overlayW)/2)
	rightStart := left + overlayW

	out := make([]string, height)
	for y := 0; y < height; y++ {
		plain := ansi.Strip(bgLines[y])
		if w := ansi.StringWidth(plain); w < width {
			plain += strings.Repeat(" ", width-w)
		} else if w > width {
			plain = ansi.Truncate(plain, width, "")
		}

		if y < top || y >= top+overlayH {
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
		mid := overlayLines[y-top]
		if w := ansi.StringWidth(mid); w < overlayW {
			mid += strings.Repeat(" ", overlayW-w)
		}
		if t.NoColor {
			out[y] = leftPart + mid + rightPart
		} else {
			out[y] = t.Dim.Render(leftPart) + mid + t.Dim.Render(rightPart)
		}
	}
	return strings.Join(out, "\n")
}

func renderFrame(width, height int, surface surfaceMode, t Theme, frame int) string {
	if width < 40 {
		width = 40
	}
	if height < 24 {
		height = 24
	}
	base := renderBase(width, height, surface, t, frame)
	if surface != surfaceConnect {
		return base
	}
	overlay := renderConnectModal(width, t)
	return compositeOverlay(base, overlay, width, height, t)
}

func surfaceName(surface surfaceMode) string {
	switch surface {
	case surfaceCommands:
		return "commands"
	case surfaceConnect:
		return "connect"
	default:
		return "console"
	}
}

func parseSurface(name string) (surfaceMode, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "console", "workspace":
		return surfaceConsole, nil
	case "commands", "command", "slash":
		return surfaceCommands, nil
	case "connect", "integrations", "providers":
		return surfaceConnect, nil
	default:
		return surfaceConsole, fmt.Errorf("unknown surface %q (want console, commands, or connect)", name)
	}
}
