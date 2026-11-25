package tui

import (
	"os"

	"github.com/charmbracelet/lipgloss"
)

// Palette is a named color set for the UI. Colors are plain strings so
// the registry stays pure and testable without a terminal.
//
// Roles: Accent is the brand/headline color, Tool colors tool names,
// UserBar is the highlighted user-message bar background, DiffAdd /
// DiffDel are the faint green/red backgrounds used in diff blocks.
type Palette struct {
	Name    string
	Accent  string
	Dim     string
	Error   string
	Success string
	Border  string
	Text    string
	Bg      string
	Tool    string
	UserBar string
	DiffAdd string
	DiffDel string
}

// Theme bundles a palette with ready-to-use lipgloss styles. When
// noColor is true every style is uncolored (NO_COLOR support).
type Theme struct {
	Palette   Palette
	NoColor   bool
	Text      lipgloss.Style
	Dim       lipgloss.Style
	Accent    lipgloss.Style
	Error     lipgloss.Style
	Success   lipgloss.Style
	Border    lipgloss.Style
	ToolRow   lipgloss.Style
	ToolName  lipgloss.Style // tool name in a tool row
	InputBox  lipgloss.Style
	UserMsg   lipgloss.Style // full-width highlighted bar
	Thinking  lipgloss.Style // dim + italic reasoning text
	StatusMsg lipgloss.Style
	DiffAdd   lipgloss.Style // green-tinted diff line
	DiffDel   lipgloss.Style // red-tinted diff line
	DiffNum   lipgloss.Style // dim gutter line number
}

var builtinPalettes = map[string]Palette{
	"affer": {
		Name:    "affer",
		Accent:  "#D97757",
		Dim:     "#767676",
		Error:   "#F7768E",
		Success: "#9ECE6A",
		Border:  "#4A4A4A",
		Text:    "#D4D4D4",
		Bg:      "#181818",
		Tool:    "#7AA2F7",
		UserBar: "#2A2A2E",
		DiffAdd: "23",
		DiffDel: "52",
	},
	"catppuccin": {
		Name:    "catppuccin",
		Accent:  "#CBA6F7",
		Dim:     "#6C7086",
		Error:   "#F38BA8",
		Success: "#A6E3A1",
		Border:  "#45475A",
		Text:    "#CDD6F4",
		Bg:      "#1E1E2E",
		Tool:    "#89B4FA",
		UserBar: "#313244",
		DiffAdd: "23",
		DiffDel: "52",
	},
	"gruvbox": {
		Name:    "gruvbox",
		Accent:  "#FE8019",
		Dim:     "#928374",
		Error:   "#FB4934",
		Success: "#B8BB26",
		Border:  "#504945",
		Text:    "#EBDBB2",
		Bg:      "#282828",
		Tool:    "#83A598",
		UserBar: "#3C3836",
		DiffAdd: "23",
		DiffDel: "52",
	},
	"tokyonight": {
		Name:    "tokyonight",
		Accent:  "#7DCFFF",
		Dim:     "#565F89",
		Error:   "#F7768E",
		Success: "#9FE6A0",
		Border:  "#292E42",
		Text:    "#C0CAF5",
		Bg:      "#1A1B26",
		Tool:    "#7AA2F7",
		UserBar: "#292E42",
		DiffAdd: "23",
		DiffDel: "52",
	},
}

// ThemeNames returns the built-in theme names in registration order.
func ThemeNames() []string {
	return []string{"affer", "catppuccin", "gruvbox", "tokyonight"}
}

// GetTheme returns the named built-in theme; unknown names fall back to
// "affer".
func GetTheme(name string) Theme {
	p, ok := builtinPalettes[name]
	if !ok {
		p = builtinPalettes["affer"]
	}
	return NewTheme(p, NoColor())
}

// NoColor reports whether color output is disabled via NO_COLOR.
func NoColor() bool {
	v := os.Getenv("NO_COLOR")
	return v != "" && v != "0"
}

// NewTheme builds the style set for a palette.
func NewTheme(p Palette, noColor bool) Theme {
	if noColor {
		p = Palette{Name: p.Name}
	}
	t := Theme{Palette: p, NoColor: noColor}
	c := func(s string) lipgloss.Color { return lipgloss.Color(s) }
	t.Text = lipgloss.NewStyle().Foreground(c(p.Text))
	t.Dim = lipgloss.NewStyle().Foreground(c(p.Dim))
	t.Accent = lipgloss.NewStyle().Foreground(c(p.Accent))
	t.Error = lipgloss.NewStyle().Foreground(c(p.Error))
	t.Success = lipgloss.NewStyle().Foreground(c(p.Success))
	t.Border = lipgloss.NewStyle().Foreground(c(p.Border))
	t.ToolRow = lipgloss.NewStyle().Foreground(c(p.Text))
	t.ToolName = lipgloss.NewStyle().Foreground(c(p.Tool))
	t.InputBox = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(c(p.Border)).Padding(0, 1)
	t.UserMsg = lipgloss.NewStyle().Background(c(p.UserBar)).Padding(0, 1)
	t.Thinking = lipgloss.NewStyle().Foreground(c(p.Dim)).Italic(true)
	t.StatusMsg = lipgloss.NewStyle().Foreground(c(p.Dim))
	t.DiffAdd = lipgloss.NewStyle().Background(c(p.DiffAdd)).Foreground(c(p.Success))
	t.DiffDel = lipgloss.NewStyle().Background(c(p.DiffDel)).Foreground(c(p.Error))
	t.DiffNum = lipgloss.NewStyle().Foreground(c(p.Dim))
	return t
}
