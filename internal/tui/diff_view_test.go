package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestCollectDiffIncludesTrackedAndUntrackedContents(t *testing.T) {
	proj := t.TempDir()
	runGitTest(t, proj, "init")
	runGitTest(t, proj, "config", "user.name", "affer-test")
	runGitTest(t, proj, "config", "user.email", "affer@example.com")

	demo := filepath.Join(proj, "demo.txt")
	if err := os.WriteFile(demo, []byte("line 1\nline 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, proj, "add", "demo.txt")
	runGitTest(t, proj, "commit", "-m", "init")

	if err := os.WriteFile(demo, []byte("line 1\nline 2 modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "scratch.txt"), []byte("new file\nsecond line\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rep := CollectDiff(proj, t.TempDir())
	if rep.StatusMsg != "" {
		t.Fatalf("unexpected StatusMsg: %q", rep.StatusMsg)
	}
	if len(rep.Files) != 2 {
		t.Fatalf("expected 2 diff files, got %d: %+v", len(rep.Files), rep.Files)
	}

	byPath := map[string]DiffFile{}
	for _, f := range rep.Files {
		byPath[f.Path] = f
	}
	if byPath["demo.txt"].Status != "M" || byPath["demo.txt"].Added != 1 || byPath["demo.txt"].Removed != 1 {
		t.Fatalf("unexpected demo.txt stats: %+v", byPath["demo.txt"])
	}
	scr := byPath["scratch.txt"]
	if !scr.Untracked || scr.Status != "A" || scr.Added != 2 || scr.Removed != 0 {
		t.Fatalf("expected untracked scratch.txt content +2/-0, got %+v", scr)
	}
	if len(scr.Lines) != 2 || scr.Lines[0].Text != "new file" || scr.Lines[1].NewNum != 2 {
		t.Fatalf("unexpected scratch.txt lines: %+v", scr.Lines)
	}
}

func TestDiffViewerNavigationReviewToggleAndNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	app := &App{
		VM:    NewViewModel(),
		Theme: GetTheme("affer"),
	}
	m := newModel(app)
	m.width = 110
	m.height = 24

	rep := DiffReport{
		BaseLabel: "HEAD",
		Branch:    "main",
		TotalAdd:  3,
		TotalDel:  1,
		Files: []DiffFile{
			{
				Path:    "demo.txt",
				Status:  "M",
				Added:   2,
				Removed: 1,
				Lines: []DiffLine{
					{Kind: DiffLineHunk, Text: "@@ -1,2 +1,3 @@"},
					{Kind: DiffLineContext, OldNum: 1, NewNum: 1, Text: "line 1"},
					{Kind: DiffLineDel, OldNum: 2, Text: "line 2"},
					{Kind: DiffLineAdd, NewNum: 2, Text: "line 2 modified"},
					{Kind: DiffLineAdd, NewNum: 3, Text: "line 3"},
				},
			},
			{
				Path:      "scratch.txt",
				Status:    "A",
				Untracked: true,
				Added:     1,
				Lines: []DiffLine{
					{Kind: DiffLineAdd, NewNum: 1, Text: "new file"},
				},
			},
		},
	}

	// Empty report prints status rather than opening modalDiff.
	nextM, _ := m.Update(diffDoneMsg{report: DiffReport{StatusMsg: "working tree clean (no modified or untracked files)"}})
	m = nextM.(model)
	if m.modal != modalNone || !strings.Contains(app.VM.Notice, "working tree clean") {
		t.Fatalf("expected clean diff notice without modal, modal=%v notice=%q", m.modal, app.VM.Notice)
	}

	// Non-empty report opens split-pane modalDiff.
	nextM, _ = m.Update(diffDoneMsg{report: rep})
	m = nextM.(model)
	if m.modal != modalDiff {
		t.Fatalf("expected modalDiff to open, got %v", m.modal)
	}

	view := m.View()
	if strings.Contains(view, "\x1b") {
		t.Fatalf("expected NO_COLOR output without ANSI escapes, got %q", view)
	}
	for _, want := range []string{"All · main", "0/2", "demo.txt", "scratch.txt", "+2 -1", "new file"} {
		if !strings.Contains(view, want) {
			t.Fatalf("diff view missing %q:\n%s", want, view)
		}
	}
	for _, ln := range strings.Split(view, "\n") {
		if w := ansi.StringWidth(ln); w > m.width {
			t.Fatalf("line exceeded terminal width %d (%d): %q", m.width, w, ln)
		}
	}

	// Space marks demo.txt reviewed (0/2 -> 1/2) and advances cursor to scratch.txt.
	nextM, _ = m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	m = nextM.(model)
	if !m.diffReport.Files[0].Reviewed || m.diffFileIdx != 1 {
		t.Fatalf("expected file 0 reviewed and cursor at 1, got reviewed=%v idx=%d", m.diffReport.Files[0].Reviewed, m.diffFileIdx)
	}
	if v2 := m.View(); !strings.Contains(v2, "1/2") {
		t.Fatalf("expected reviewed counter 1/2, got:\n%s", v2)
	}

	// Tab switches to single-file focus ("File · main") showing only scratch.txt card.
	nextM, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = nextM.(model)
	if !m.diffSingle {
		t.Fatalf("expected diffSingle=true after tab")
	}
	vSingle := m.View()
	if !strings.Contains(vSingle, "File · main") || strings.Contains(vSingle, "line 2 modified") {
		t.Fatalf("single-file view unexpected:\n%s", vSingle)
	}

	// Question mark toggles help bar; esc closes modalDiff cleanly.
	nextM, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	m = nextM.(model)
	if !m.diffShowHelp || !strings.Contains(m.View(), "mark reviewed") {
		t.Fatalf("expected help bar after '?'")
	}
	nextM, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = nextM.(model)
	if m.modal != modalNone {
		t.Fatalf("expected esc to close modalDiff, got %v", m.modal)
	}
}
