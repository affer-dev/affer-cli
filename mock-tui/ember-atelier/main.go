package main

import (
	"flag"
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

type scene int

const (
	sceneWelcome scene = iota
	sceneTranscript
	sceneConnect
	sceneCommands
)

func (s scene) next() scene {
	return (s + 1) % 4
}

func (s scene) prev() scene {
	return (s + 3) % 4
}

// mockModel is deliberately tiny: this is a visual prototype, not a hidden
// second implementation of affer. Keyboard input changes surfaces and selection
// so the design can be inspected as a living terminal composition.
type mockModel struct {
	width        int
	height       int
	scene        scene
	theme        Theme
	commandIndex int
	connectIndex int
}

func newMockModel() mockModel {
	return mockModel{
		width:  100,
		height: 34,
		scene:  sceneWelcome,
		theme:  NewTheme(emberAtelierPalette, NoColor()),
	}
}

func (m mockModel) Init() tea.Cmd {
	return nil
}

func (m mockModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "tab", "right":
			m.scene = m.scene.next()
		case "shift+tab", "left":
			m.scene = m.scene.prev()
		case "1":
			m.scene = sceneWelcome
		case "2":
			m.scene = sceneTranscript
		case "3":
			m.scene = sceneConnect
		case "4", "/":
			m.scene = sceneCommands
		case "up", "k":
			if m.scene == sceneCommands {
				m.commandIndex = (m.commandIndex + len(mockCommands) - 1) % len(mockCommands)
			}
			if m.scene == sceneConnect {
				m.connectIndex = (m.connectIndex + 6) % 7
			}
		case "down", "j":
			if m.scene == sceneCommands {
				m.commandIndex = (m.commandIndex + 1) % len(mockCommands)
			}
			if m.scene == sceneConnect {
				m.connectIndex = (m.connectIndex + 1) % 7
			}
		case "esc":
			m.scene = sceneWelcome
		}
		return m, nil
	}
	return m, nil
}

func (m mockModel) View() string {
	return renderApp(m)
}

func main() {
	var (
		snapshot  = flag.Bool("snapshot", false, "print a deterministic mock frame instead of starting the interactive demo")
		sceneName = flag.String("scene", "welcome", "mock scene: welcome, transcript, connect, or commands")
		width     = flag.Int("width", 110, "terminal width used for snapshots")
		height    = flag.Int("height", 34, "terminal height used for snapshots")
		plain     = flag.Bool("no-color", false, "disable ANSI color in snapshots")
		forceANSI = flag.Bool("force-color", false, "emit true-color ANSI even when snapshot output is piped")
	)
	flag.Parse()

	if *snapshot {
		if *forceANSI && !*plain && !NoColor() {
			lipgloss.SetColorProfile(termenv.TrueColor)
		}
		frame, err := snapshotForScene(*sceneName, *width, *height, *plain)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Println(frame)
		return
	}

	m := newMockModel()
	if *plain {
		m.theme = NewTheme(emberAtelierPalette, true)
	}
	if s, err := parseScene(*sceneName); err == nil {
		m.scene = s
	}
	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "ember-atelier mock:", err)
		os.Exit(1)
	}
}
