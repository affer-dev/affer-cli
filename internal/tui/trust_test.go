package tui

import (
	"bytes"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestTrustPromptDefaultsToYesAndShowsFolder(t *testing.T) {
	m := newTrustPromptModel("/tmp/my-project")
	if m.choice != trustYes {
		t.Fatalf("default choice = %v, want yes", m.choice)
	}
	if view := m.View(); !strings.Contains(view, "/tmp/my-project") || !strings.Contains(view, "Yes, proceed") {
		t.Fatalf("prompt view missing folder or options: %q", view)
	}
}

func TestTrustPromptSelectionAndConfirm(t *testing.T) {
	m := newTrustPromptModel("/tmp/p")

	// Down selects No, Up returns to Yes.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = next.(trustPromptModel)
	if m.choice != trustNo {
		t.Fatalf("down choice = %v, want no", m.choice)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = next.(trustPromptModel)
	if m.choice != trustYes {
		t.Fatalf("up choice = %v, want yes", m.choice)
	}

	// Digits select without confirming; Enter confirms.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	m = next.(trustPromptModel)
	if m.choice != trustNo || m.done {
		t.Fatalf("digit 2 should select No without confirming: choice=%v done=%v", m.choice, m.done)
	}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(trustPromptModel)
	if cmd == nil || !m.done || m.approved {
		t.Fatalf("enter on No should quit unapproved: done=%v approved=%v", m.done, m.approved)
	}

	yes := newTrustPromptModel("/tmp/p")
	next, cmd = yes.Update(tea.KeyMsg{Type: tea.KeyEnter})
	yes = next.(trustPromptModel)
	if cmd == nil || !yes.done || !yes.approved {
		t.Fatalf("enter on Yes should approve: done=%v approved=%v", yes.done, yes.approved)
	}
}

func TestTrustPromptEscapeDeclines(t *testing.T) {
	m := newTrustPromptModel("/tmp/p")
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(trustPromptModel)
	if cmd == nil || !m.done || m.approved {
		t.Fatalf("escape should quit unapproved: done=%v approved=%v", m.done, m.approved)
	}
}

func TestRunTrustPromptYesAndNo(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  string
		want bool
	}{
		{"enter approves default", "\r", true},
		{"escape declines", "\x1b", false},
		{"digit two then enter declines", "2\r", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			ok, err := runTrustPrompt("/tmp/my-project", tea.WithInput(strings.NewReader(tc.key)), tea.WithOutput(&out))
			if err != nil {
				t.Fatalf("prompt failed: %v", err)
			}
			if ok != tc.want {
				t.Fatalf("approved = %v, want %v", ok, tc.want)
			}
			if !strings.Contains(out.String(), "/tmp/my-project") {
				t.Fatalf("prompt did not render the folder: %q", out.String())
			}
		})
	}
}
