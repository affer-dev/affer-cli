package main

import (
	"os"

	"github.com/charmbracelet/lipgloss"
)

// Palette is the ember-atelier design-token set. It is intentionally a warm
// evolution of affer's charcoal/terracotta identity rather than a departure:
// deep umber neutrals carry the workspace, ember coral marks action, apricot
// adds editorial warmth, and sage/slate support state without shouting.
type Palette struct {
	Name       string
	Accent     string
	AccentSoft string
	Apricot    string
	Gold       string
	Dim        string
	Secondary  string
	Warning    string
	Error      string
	Success    string
	Border     string
	BorderSoft string
	Text       string
	TextStrong string
	Bg         string
	Surface    string
	Surface2   string
	SelectFg   string
	Tool       string
	UserBar    string
	Rule       string
}

var emberAtelierPalette = Palette{
	Name:       "ember-atelier",
	Accent:     "#DE6B4A",
	AccentSoft: "#8F4637",
	Apricot:    "#EFA35F",
	Gold:       "#E6B86F",
	Dim:        "#7F7368",
	Secondary:  "#B9AA9A",
	Warning:    "#E0A34A",
	Error:      "#D87268",
	Success:    "#A7BE82",
	Border:     "#46382F",
	BorderSoft: "#2E2823",
	Text:       "#EDE5DA",
	TextStrong: "#FFF7EA",
	Bg:         "#14110F",
	Surface:    "#1B1714",
	Surface2:   "#241E19",
	SelectFg:   "#17110E",
	Tool:       "#A4AEBA",
	UserBar:    "#28211C",
	Rule:       "#5A4739",
}

// Theme carries semantic lipgloss styles derived from the palette. Renderers
// use these roles instead of literal colors so the mock remains a compact
// design-system exercise rather than a one-off screen painting.
type Theme struct {
	Palette Palette
	NoColor bool

	Text       lipgloss.Style
	TextStrong lipgloss.Style
	Secondary  lipgloss.Style
	Dim        lipgloss.Style
	Faint      lipgloss.Style
	Accent     lipgloss.Style
	Apricot    lipgloss.Style
	Gold       lipgloss.Style
	Warning    lipgloss.Style
	Error      lipgloss.Style
	Success    lipgloss.Style
	Tool       lipgloss.Style
	Border     lipgloss.Style
	BorderSoft lipgloss.Style
	Rule       lipgloss.Style

	Panel       lipgloss.Style
	PanelWarm   lipgloss.Style
	InputPanel  lipgloss.Style
	UserMessage lipgloss.Style
	Selection   lipgloss.Style
	DiffNum     lipgloss.Style
	DiffAdd     lipgloss.Style
	DiffDel     lipgloss.Style
	Eyebrow     lipgloss.Style
	LogoCrown   lipgloss.Style
	LogoMid     lipgloss.Style
	LogoBase    lipgloss.Style
	LogoBar1    lipgloss.Style
	LogoBar2    lipgloss.Style
}

func color(value string) lipgloss.Color {
	return lipgloss.Color(value)
}

// NoColor reports whether color output is disabled through the conventional
// NO_COLOR environment variable.
func NoColor() bool {
	v := os.Getenv("NO_COLOR")
	return v != "" && v != "0"
}

// NewTheme builds all semantic styles. NO_COLOR strips both foregrounds and
// backgrounds while preserving spacing, borders, hierarchy, and layout.
func NewTheme(p Palette, noColor bool) Theme {
	if noColor {
		p = Palette{Name: p.Name}
	}
	c := func(value string) lipgloss.Color {
		if noColor {
			return lipgloss.Color("")
		}
		return color(value)
	}

	t := Theme{Palette: p, NoColor: noColor}
	t.Text = lipgloss.NewStyle().Foreground(c(p.Text))
	t.TextStrong = lipgloss.NewStyle().Foreground(c(p.TextStrong)).Bold(true)
	t.Secondary = lipgloss.NewStyle().Foreground(c(p.Secondary))
	t.Dim = lipgloss.NewStyle().Foreground(c(p.Dim))
	t.Faint = lipgloss.NewStyle().Foreground(c(p.BorderSoft))
	t.Accent = lipgloss.NewStyle().Foreground(c(p.Accent))
	t.Apricot = lipgloss.NewStyle().Foreground(c(p.Apricot))
	t.Gold = lipgloss.NewStyle().Foreground(c(p.Gold))
	t.Warning = lipgloss.NewStyle().Foreground(c(p.Warning))
	t.Error = lipgloss.NewStyle().Foreground(c(p.Error))
	t.Success = lipgloss.NewStyle().Foreground(c(p.Success))
	t.Tool = lipgloss.NewStyle().Foreground(c(p.Tool))
	t.Border = lipgloss.NewStyle().Foreground(c(p.Border))
	t.BorderSoft = lipgloss.NewStyle().Foreground(c(p.BorderSoft))
	t.Rule = lipgloss.NewStyle().Foreground(c(p.Rule))

	t.Panel = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(c(p.Border)).
		Background(c(p.Surface))
	t.PanelWarm = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(c(p.AccentSoft)).
		Background(c(p.Surface))
	t.InputPanel = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(c(p.Accent)).
		Background(c(p.Surface)).
		Padding(0, 2)
	t.UserMessage = lipgloss.NewStyle().
		Background(c(p.UserBar)).
		Foreground(c(p.TextStrong)).
		Padding(0, 1)
	t.Selection = lipgloss.NewStyle().
		Background(c(p.Accent)).
		Foreground(c(p.SelectFg)).
		Bold(true)
	t.DiffNum = lipgloss.NewStyle().Foreground(c(p.Dim))
	t.DiffAdd = lipgloss.NewStyle().Foreground(c(p.Success))
	t.DiffDel = lipgloss.NewStyle().Foreground(c(p.Error))
	t.Eyebrow = lipgloss.NewStyle().
		Foreground(c(p.Apricot)).
		Bold(true)

	t.LogoCrown = lipgloss.NewStyle().Foreground(c(p.Gold))
	t.LogoMid = lipgloss.NewStyle().Foreground(c(p.Apricot))
	t.LogoBase = lipgloss.NewStyle().Foreground(c(p.Accent))
	t.LogoBar1 = lipgloss.NewStyle().Foreground(c(p.Secondary))
	t.LogoBar2 = lipgloss.NewStyle().Foreground(c(p.Dim))

	if noColor {
		plain := lipgloss.NewStyle()
		bordered := lipgloss.NewStyle().Border(lipgloss.RoundedBorder())
		input := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 2)
		t.Panel = bordered
		t.PanelWarm = bordered
		t.InputPanel = input
		t.UserMessage = plain.Padding(0, 1)
		t.Selection = plain.Bold(true).Reverse(true)
	}
	return t
}
