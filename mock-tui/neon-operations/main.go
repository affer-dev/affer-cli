package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

const (
	defaultMockWidth  = 100
	defaultMockHeight = 32
)

type tickMsg struct{}

type mockModel struct {
	width   int
	height  int
	surface surfaceMode
	theme   Theme
	frame   int
}

func newMockModel(width, height int, surface surfaceMode, noColor bool) mockModel {
	if width <= 0 {
		width = defaultMockWidth
	}
	if height <= 0 {
		height = defaultMockHeight
	}
	return mockModel{
		width:   width,
		height:  height,
		surface: surface,
		theme:   NewTheme(noColor),
	}
}

func pulseTick() tea.Cmd {
	return tea.Tick(360*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m mockModel) Init() tea.Cmd {
	return pulseTick()
}

func (m mockModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width > 0 {
			m.width = msg.Width
		}
		if msg.Height > 0 {
			m.height = msg.Height
		}
		return m, nil
	case tickMsg:
		m.frame++
		return m, pulseTick()
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "tab":
			m.surface = (m.surface + 1) % 3
			return m, nil
		case "shift+tab":
			m.surface = (m.surface + 2) % 3
			return m, nil
		case "esc":
			m.surface = surfaceConsole
			return m, nil
		case "1":
			m.surface = surfaceConsole
			return m, nil
		case "2":
			m.surface = surfaceCommands
			return m, nil
		case "3":
			m.surface = surfaceConnect
			return m, nil
		}
	}
	return m, nil
}

func (m mockModel) View() string {
	return renderFrame(m.width, m.height, m.surface, m.theme, m.frame)
}

func main() {
	snapshot := flag.Bool("snapshot", false, "render one deterministic frame and exit")
	surfaceFlag := flag.String("surface", "console", "surface for --snapshot: console, commands, or connect")
	width := flag.Int("width", defaultMockWidth, "frame width for --snapshot")
	height := flag.Int("height", defaultMockHeight, "frame height for --snapshot")
	noColor := flag.Bool("no-color", false, "disable color output")
	flag.Parse()

	surface, err := parseSurface(*surfaceFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	colorless := *noColor || noColorEnabled()
	if *snapshot {
		if !colorless {
			// Piped snapshot output is not a TTY, so opt into truecolor explicitly
			// to make the captured frame representative of the interactive mock.
			lipgloss.SetColorProfile(termenv.TrueColor)
		}
		fmt.Print(renderFrame(*width, *height, surface, NewTheme(colorless), 0))
		return
	}

	program := tea.NewProgram(newMockModel(0, 0, surfaceConsole, colorless), tea.WithAltScreen())
	if _, err := program.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "neon-operations mock failed:", err)
		os.Exit(1)
	}
}
