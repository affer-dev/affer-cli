package main

import (
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// palette is the complete paper-focus color system. The workspace remains
// terminal-native and quiet; elevated editorial surfaces use warm paper with
// ink typography. Moss is the single confident action color.
type palette struct {
	name string

	workspaceText  string
	workspaceDim   string
	workspaceFaint string

	paper       string
	paperRaised string
	ink         string
	inkSoft     string
	inkMuted    string
	rule        string

	moss        string
	mossDeep    string
	mossMist    string
	selection   string
	selectionFg string
}

func paperFocusPalette() palette {
	return palette{
		name: "paper-focus",

		workspaceText:  "#E8E1D3",
		workspaceDim:   "#9B9485",
		workspaceFaint: "#6D675C",

		paper:       "#F3EEE2",
		paperRaised: "#EAE3D4",
		ink:         "#26241F",
		inkSoft:     "#555149",
		inkMuted:    "#7C766B",
		rule:        "#C9C0AE",

		moss:        "#476D54",
		mossDeep:    "#2F4F3D",
		mossMist:    "#D9E4D8",
		selection:   "#476D54",
		selectionFg: "#F7F4EC",
	}
}

// spanTone is intentionally semantic rather than color-specific. Renderers
// map tones differently depending on whether text sits on paper or directly
// on the terminal workspace.
type spanTone int

const (
	toneInk spanTone = iota
	toneMuted
	toneFaint
	toneAccent
	toneBold
	toneRule
	tonePaper
)

type textSpan struct {
	text string
	tone spanTone
}

type theme struct {
	palette palette
	noColor bool
}

func newTheme(noColor bool) theme {
	return theme{palette: paperFocusPalette(), noColor: noColor}
}

func colorDisabled() bool {
	v := os.Getenv("NO_COLOR")
	return v != "" && v != "0"
}

func (t theme) color(value string) lipgloss.Color {
	if t.noColor {
		return ""
	}
	return lipgloss.Color(value)
}

func (t theme) paperToneOn(tone spanTone, background string) lipgloss.Style {
	st := lipgloss.NewStyle()
	if !t.noColor {
		st = st.Background(t.color(background)).Foreground(t.color(t.palette.ink))
	}
	switch tone {
	case toneMuted:
		if !t.noColor {
			st = st.Foreground(t.color(t.palette.inkSoft))
		}
	case toneFaint:
		if !t.noColor {
			st = st.Foreground(t.color(t.palette.inkMuted))
		}
	case toneAccent:
		if !t.noColor {
			st = st.Foreground(t.color(t.palette.mossDeep))
		}
		st = st.Bold(true)
	case toneBold:
		st = st.Bold(true)
	case toneRule:
		if !t.noColor {
			st = st.Foreground(t.color(t.palette.rule))
		}
	case tonePaper:
		// Paper-toned spans are structural padding: keep them visually silent.
	}
	return st
}

func (t theme) paperTone(tone spanTone) lipgloss.Style {
	return t.paperToneOn(tone, t.palette.paper)
}

func (t theme) paperRaisedTone(tone spanTone) lipgloss.Style {
	return t.paperToneOn(tone, t.palette.paperRaised)
}

func (t theme) workspaceTone(tone spanTone) lipgloss.Style {
	st := lipgloss.NewStyle()
	if t.noColor {
		if tone == toneAccent || tone == toneBold {
			st = st.Bold(true)
		}
		return st
	}
	switch tone {
	case toneInk:
		st = st.Foreground(t.color(t.palette.workspaceText))
	case toneMuted:
		st = st.Foreground(t.color(t.palette.workspaceDim))
	case toneFaint:
		st = st.Foreground(t.color(t.palette.workspaceFaint))
	case toneAccent:
		st = st.Foreground(t.color(t.palette.moss)).Bold(true)
	case toneBold:
		st = st.Foreground(t.color(t.palette.workspaceText)).Bold(true)
	case toneRule:
		st = st.Foreground(t.color(t.palette.workspaceFaint))
	}
	return st
}

func (t theme) paperFill() lipgloss.Style {
	st := lipgloss.NewStyle()
	if !t.noColor {
		st = st.Background(t.color(t.palette.paper)).Foreground(t.color(t.palette.ink))
	}
	return st
}

func (t theme) paperRaisedFill() lipgloss.Style {
	st := lipgloss.NewStyle()
	if !t.noColor {
		st = st.Background(t.color(t.palette.paperRaised)).Foreground(t.color(t.palette.ink))
	}
	return st
}

func (t theme) paperRule() lipgloss.Style {
	st := lipgloss.NewStyle()
	if !t.noColor {
		st = st.Background(t.color(t.palette.paper)).Foreground(t.color(t.palette.rule))
	}
	return st
}

func (t theme) selection() lipgloss.Style {
	st := lipgloss.NewStyle().Bold(true)
	if t.noColor {
		return st.Reverse(true)
	}
	return st.Background(t.color(t.palette.selection)).Foreground(t.color(t.palette.selectionFg))
}

func (t theme) userBar() lipgloss.Style {
	st := lipgloss.NewStyle()
	if !t.noColor {
		st = st.Background(t.color(t.palette.mossMist)).Foreground(t.color(t.palette.ink))
	}
	return st
}

func spansWidth(spans []textSpan) int {
	w := 0
	for _, sp := range spans {
		w += ansi.StringWidth(sp.text)
	}
	return w
}

func truncateSpans(spans []textSpan, maxW int) []textSpan {
	if maxW <= 0 {
		return nil
	}
	out := make([]textSpan, 0, len(spans))
	remaining := maxW
	for _, sp := range spans {
		if remaining <= 0 {
			break
		}
		w := ansi.StringWidth(sp.text)
		if w <= remaining {
			out = append(out, sp)
			remaining -= w
			continue
		}
		out = append(out, textSpan{text: ansi.Truncate(sp.text, remaining, "…"), tone: sp.tone})
		remaining = 0
	}
	return out
}

func fitSpans(spans []textSpan, width int, padTone spanTone) []textSpan {
	if width <= 0 {
		return nil
	}
	out := truncateSpans(spans, width)
	used := spansWidth(out)
	if used < width {
		out = append(out, textSpan{text: strings.Repeat(" ", width-used), tone: padTone})
	}
	return out
}

func renderSpans(spans []textSpan, width int, onPaper bool, t theme) string {
	padTone := tonePaper
	if !onPaper {
		padTone = toneFaint
	}
	fit := fitSpans(spans, width, padTone)
	var b strings.Builder
	for _, sp := range fit {
		st := t.workspaceTone(sp.tone)
		if onPaper {
			st = t.paperTone(sp.tone)
		}
		b.WriteString(st.Render(sp.text))
	}
	return b.String()
}

func renderRaisedPaperSpans(spans []textSpan, width int, t theme) string {
	fit := fitSpans(spans, width, tonePaper)
	var b strings.Builder
	for _, sp := range fit {
		b.WriteString(t.paperRaisedTone(sp.tone).Render(sp.text))
	}
	return b.String()
}
