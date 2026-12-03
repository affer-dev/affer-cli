package main

import (
	"flag"
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
)

type mockModel struct {
	state  mockState
	width  int
	height int
	theme  theme
}

func defaultMockState() mockState {
	return mockState{
		scene:   sceneWelcome,
		overlay: overlayNone,
		user:    "arkyyf",
		model:   "openrouter/baidu/ernie-5.5-flash-preview:free",
		cwd:     `C:\Users\arkyyf`,
	}
}

func newMockModel(t theme) mockModel {
	return mockModel{
		state:  defaultMockState(),
		width:  100,
		height: 32,
		theme:  t,
	}
}

func (m mockModel) Init() tea.Cmd {
	return nil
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
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "esc":
			if m.state.overlay != overlayNone {
				m.state.overlay = overlayNone
				m.state.input = ""
			} else {
				m.state.scene = sceneWelcome
			}
		case "tab":
			if m.state.scene == sceneWelcome {
				m.state.scene = sceneTranscript
			} else {
				m.state.scene = sceneWelcome
			}
		case "c":
			if m.state.overlay == overlayConnect {
				m.state.overlay = overlayNone
			} else {
				m.state.overlay = overlayConnect
				m.state.input = ""
			}
		case "/":
			if m.state.overlay == overlayCommands {
				m.state.overlay = overlayNone
				m.state.input = ""
			} else {
				m.state.overlay = overlayCommands
				m.state.input = "/"
			}
		}
	}
	return m, nil
}

func (m mockModel) View() string {
	return renderMock(m.state, m.width, m.height, m.theme)
}

func main() {
	snapshot := flag.String("snapshot", "", "render one deterministic frame and exit: welcome, transcript, connect, commands")
	width := flag.Int("width", 100, "terminal width for snapshot rendering")
	height := flag.Int("height", 32, "terminal height for snapshot rendering")
	noColor := flag.Bool("no-color", false, "disable color output")
	flag.Parse()

	t := newTheme(colorDisabled() || *noColor)
	if *snapshot != "" {
		st := defaultMockState()
		switch *snapshot {
		case "welcome":
		case "transcript":
			st.scene = sceneTranscript
		case "connect":
			st.overlay = overlayConnect
		case "commands":
			st.overlay = overlayCommands
			st.input = "/"
		default:
			fmt.Fprintf(os.Stderr, "unknown snapshot %q (want welcome, transcript, connect, or commands)\n", *snapshot)
			os.Exit(2)
		}
		fmt.Println(renderMock(st, *width, *height, t))
		return
	}

	p := tea.NewProgram(newMockModel(t), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "paper-focus mock: "+err.Error())
		os.Exit(1)
	}
}
