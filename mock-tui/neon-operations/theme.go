package main

import (
	"os"

	"github.com/charmbracelet/lipgloss"
)

// Palette is the complete neon-operations color token set. The mock keeps the
// affer separation between semantic tokens and component styles so the visual
// system can be retuned without touching layout code.
type Palette struct {
	Name       string
	Background string
	Surface    string
	Panel      string
	Border     string
	BorderHot  string
	Cyan       string
	Violet     string
	Magenta    string
	Text       string
	Secondary  string
	Dim        string
	Success    string
	Warning    string
	Error      string
	SelectFg   string
	UserBar    string
}

var neonOperationsPalette = Palette{
	Name:       "neon-operations",
	Background: "#05070D",
	Surface:    "#0A1020",
	Panel:      "#0D1628",
	Border:     "#263653",
	BorderHot:  "#39E6FF",
	Cyan:       "#39E6FF",
	Violet:     "#9D7CFF",
	Magenta:    "#FF4DDB",
	Text:       "#EAF4FF",
	Secondary:  "#A9BAD6",
	Dim:        "#60708D",
	Success:    "#3DFFA2",
	Warning:    "#FFD166",
	Error:      "#FF5C8A",
	SelectFg:   "#03101A",
	UserBar:    "#101C33",
}

// Theme is the semantic style sheet used by every component in this mock.
type Theme struct {
	Palette   Palette
	NoColor   bool
	Text      lipgloss.Style
	Secondary lipgloss.Style
	Dim       lipgloss.Style
	Cyan      lipgloss.Style
	Violet    lipgloss.Style
	Magenta   lipgloss.Style
	Success   lipgloss.Style
	Warning   lipgloss.Style
	Error     lipgloss.Style
	Border    lipgloss.Style
	HotBorder lipgloss.Style
	Title     lipgloss.Style
	Section   lipgloss.Style
	Selection lipgloss.Style
	UserBar   lipgloss.Style
	Key       lipgloss.Style
}

func foregroundStyle(hex string) lipgloss.Style {
	st := lipgloss.NewStyle()
	if hex != "" {
		st = st.Foreground(lipgloss.Color(hex))
	}
	return st
}

// NewTheme builds the neon-operations style sheet. When noColor is true the
// geometry and hierarchy remain intact while all chromatic styling is removed.
func NewTheme(noColor bool) Theme {
	p := neonOperationsPalette
	if noColor {
		p = Palette{Name: p.Name}
	}

	t := Theme{
		Palette:   p,
		NoColor:   noColor,
		Text:      foregroundStyle(p.Text),
		Secondary: foregroundStyle(p.Secondary),
		Dim:       foregroundStyle(p.Dim),
		Cyan:      foregroundStyle(p.Cyan),
		Violet:    foregroundStyle(p.Violet),
		Magenta:   foregroundStyle(p.Magenta),
		Success:   foregroundStyle(p.Success),
		Warning:   foregroundStyle(p.Warning),
		Error:     foregroundStyle(p.Error),
		Border:    foregroundStyle(p.Border),
		HotBorder: foregroundStyle(p.BorderHot),
	}
	t.Title = t.Cyan.Bold(true)
	t.Section = t.Magenta.Bold(true)
	t.Key = t.Cyan.Bold(true)
	if noColor {
		plain := lipgloss.NewStyle()
		t.Title = plain
		t.Section = plain
		t.Key = plain
		t.Selection = plain
		t.UserBar = plain
		return t
	}
	t.Selection = lipgloss.NewStyle().
		Background(lipgloss.Color(p.Cyan)).
		Foreground(lipgloss.Color(p.SelectFg)).
		Bold(true)
	t.UserBar = lipgloss.NewStyle().
		Background(lipgloss.Color(p.UserBar)).
		Foreground(lipgloss.Color(p.Text))
	return t
}

func noColorEnabled() bool {
	v := os.Getenv("NO_COLOR")
	return v != "" && v != "0"
}
