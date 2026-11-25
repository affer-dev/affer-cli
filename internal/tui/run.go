package tui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/affer-dev/affer/internal/schema"
	tea "github.com/charmbracelet/bubbletea"
)

// RunInteractive starts the interactive TUI (or the piped renderer when
// opts.PipedMode is set).
func RunInteractive(opts Options) error {
	app, err := NewApp(opts)
	if err != nil {
		return err
	}
	defer app.Close()

	if opts.PipedMode {
		return runPiped(app, opts.InitialPrompt, os.Stdin, os.Stdout)
	}

	m := newModel(app)
	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		return err
	}
	return nil
}

// runPiped runs one prompt (from args or stdin) headless, printing the
// stitched conversation once complete.
func runPiped(app *App, initial string, stdin io.Reader, stdout io.Writer) error {
	prompt := initial
	if prompt == "" {
		data, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		prompt = strings.TrimSpace(string(data))
	}
	if prompt == "" {
		return fmt.Errorf("no prompt provided on stdin")
	}
	ch, ok := app.SubmitPrompt(prompt)
	if !ok {
		return fmt.Errorf("a generation is already running")
	}
	app.VM.Apply(schema.AgentEvent{Type: "user_message", Text: prompt})
	for ev := range ch {
		app.VM.Apply(ev)
	}
	out := RenderConversation(app.VM, app.Theme, 100, "")
	fmt.Fprint(stdout, out+"\n")
	if app.VM.Error != "" {
		return fmt.Errorf("%s", app.VM.Error)
	}
	return nil
}
