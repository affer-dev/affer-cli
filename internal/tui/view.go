package tui

import (
	"fmt"
	"os/user"
	"strings"
	"sync"
	"time"

	"github.com/affer-dev/affer/internal/permissions"
	"github.com/affer-dev/affer/internal/schema"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// appVersion matches the CLI version banner.
const appVersion = "0.2.0"

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// defaultWidth is the fallback render width before a WindowSizeMsg.
const defaultWidth = 100

var userNameOnce sync.Once
var userName string

// currentUserName returns the OS username once, "" on failure.
func currentUserName() string {
	userNameOnce.Do(func() {
		if u, err := user.Current(); err == nil {
			userName = u.Username
		}
	})
	return userName
}

// agentEventMsg carries one agent event into the Bubble Tea loop; the
// event is applied to the view model on the Update thread (no races).
type agentEventMsg schema.AgentEvent

type agentDoneMsg struct{}

type spinnerTickMsg struct{}

// uiRequestMsg carries a permission/ask prompt into the loop.
type uiRequestMsg struct{ req uiRequest }

// model is the Bubble Tea model wrapping App.
type model struct {
	app      *App
	evCh     <-chan schema.AgentEvent // active run's event channel, nil if idle
	spinner  int
	width    int
	runStart time.Time // current run's start, zero when idle
	confirm  bool      // ctrl+c quit confirmation pending
	req      *uiRequestMsg
	quitting bool
}

func newModel(app *App) model { return model{app: app, width: defaultWidth} }

func (m model) Init() tea.Cmd {
	return tea.Batch(waitRequest(m.app.reqCh), spinnerTick())
}

func spinnerTick() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return spinnerTickMsg{} })
}

func waitRequest(ch <-chan uiRequest) tea.Cmd {
	return func() tea.Msg {
		r, ok := <-ch
		if !ok {
			return nil
		}
		return uiRequestMsg{req: r}
	}
}

// pumpEvents reads one event per command invocation.
func pumpEvents(ch <-chan schema.AgentEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return agentDoneMsg{}
		}
		return agentEventMsg(ev)
	}
}

// startRun submits a prompt and begins pumping events.
func (m *model) startRun(text string) tea.Cmd {
	evCh, ok := m.app.SubmitPrompt(text)
	if !ok {
		m.app.Print("a generation is already running")
		return nil
	}
	m.evCh = evCh
	m.runStart = time.Now()
	return pumpEvents(evCh)
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		return m, nil
	case spinnerTickMsg:
		m.spinner = (m.spinner + 1) % len(spinnerFrames)
		return m, spinnerTick()
	case agentEventMsg:
		m.app.VM.Apply(schema.AgentEvent(msg))
		return m, pumpEvents(m.evCh)
	case agentDoneMsg:
		m.evCh = nil
		m.runStart = time.Time{}
		return m, nil
	case uiRequestMsg:
		m.req = &msg
		return m, waitRequest(m.app.reqCh)
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.req != nil {
		return m.handlePromptKey(msg)
	}
	switch msg.String() {
	case "ctrl+c":
		if m.app.IsRunning() {
			m.app.Interrupt()
			m.app.Print("interrupting…")
			return m, nil
		}
		if m.confirm {
			m.quitting = true
			return m, tea.Quit
		}
		m.confirm = true
		return m, nil
	case "ctrl+d", "esc":
		if m.app.IsRunning() {
			m.app.Interrupt()
			return m, nil
		}
		m.quitting = true
		return m, tea.Quit
	case "ctrl+o":
		vm := m.app.VM
		for i := len(vm.Messages) - 1; i >= 0; i-- {
			mm := vm.Messages[i]
			if mm.Thinking != nil {
				mm.Thinking.Expanded = !mm.Thinking.Expanded
				break
			}
		}
		return m, nil
	case "enter":
		m.confirm = false
		text := m.app.Input
		m.app.Input = ""
		if strings.TrimSpace(text) == "" {
			return m, nil
		}
		p := ParseInput(text)
		if p.Kind == InputSlash {
			Dispatch(p, m.app)
			return m, nil
		}
		m.app.VM.Apply(schema.AgentEvent{Type: "user_message", Text: p.Text})
		return m, m.startRun(p.Text)
	case "backspace":
		if s := m.app.Input; s != "" {
			r := []rune(s)
			m.app.Input = string(r[:len(r)-1])
		}
		return m, nil
	default:
		if len(msg.Runes) > 0 {
			m.app.Input += string(msg.Runes)
		}
		return m, nil
	}
}

func (m model) handlePromptKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	req := m.req
	switch req.req.kind {
	case "permission":
		switch msg.String() {
		case "y", "Y":
			m.req = nil
			req.req.reply <- uiReply{tier: permissions.TierAllowOnce}
		case "a", "A":
			m.req = nil
			req.req.reply <- uiReply{tier: permissions.TierAllowSession}
		case "n", "N", "esc", "ctrl+c":
			m.req = nil
			req.req.reply <- uiReply{tier: permissions.TierDeny}
		default:
			// Any other key is ignored — the prompt stays up. Silently
			// denying on a stray keypress loses the user's tool call.
			return m, nil
		}
	case "ask":
		m.req = nil
		if msg.String() == "esc" {
			req.req.reply <- uiReply{abort: true}
		} else if len(msg.Runes) > 0 {
			req.req.reply <- uiReply{answer: string(msg.Runes)}
		} else {
			req.req.reply <- uiReply{answer: ""}
		}
	}
	return m, nil
}

func (m model) View() string {
	t := m.app.Theme
	var b strings.Builder

	// Welcome banner on the first render, before any messages.
	if len(m.app.VM.Messages) == 0 {
		b.WriteString(m.renderBanner(t) + "\n\n")
	}

	b.WriteString(RenderConversation(m.app.VM, t, m.width, spinnerFrames[m.spinner]))
	if s := RenderStatus(m.app.VM, t, m.elapsed()); s != "" {
		b.WriteString(s + "\n")
	}
	if m.req != nil {
		b.WriteString(m.renderRequestPrompt() + "\n\n")
	}
	if m.confirm && !m.app.IsRunning() {
		b.WriteString(t.Error.Render("press Ctrl+C again to quit") + "\n")
	}
	b.WriteString("\n")
	b.WriteString(RenderPrompt(m.app.Input, t, m.width, m.app.ModelRef(), m.app.PermMode()))
	return b.String()
}

func (m model) elapsed() time.Duration {
	if m.runStart.IsZero() {
		return 0
	}
	return time.Since(m.runStart)
}

// renderBanner assembles the welcome banner info from app state.
func (m model) renderBanner(t Theme) string {
	in := BannerInfo{
		AppName: "affer",
		Version: appVersion,
		User:    currentUserName(),
		Model:   m.app.ModelRef(),
		Cwd:     m.app.Root,
	}
	if ag, ok := m.app.Cfg.Agents["main"]; ok {
		in.Effort = ag.ReasoningEffort
	}
	return RenderBanner(in, t, m.width)
}

func (m model) renderRequestPrompt() string {
	t := m.app.Theme
	r := m.req.req
	switch r.kind {
	case "permission":
		return t.Error.Render(fmt.Sprintf("allow %s? (y)es / (n)o / (a)lways — %s",
			r.call.Tool, r.preview))
	case "ask":
		q := r.question
		opts := strings.Join(q.Options, "/")
		return t.Accent.Render(q.Header + ": " + q.Question + " (" + opts + ")")
	}
	return ""
}

var _ = lipgloss.NewStyle
