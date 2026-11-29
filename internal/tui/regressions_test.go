package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/affer-dev/affer/internal/agent"
	"github.com/affer-dev/affer/internal/ai"
	"github.com/affer-dev/affer/internal/commands"
	"github.com/affer-dev/affer/internal/config"
	"github.com/affer-dev/affer/internal/modelselect"
	"github.com/affer-dev/affer/internal/paths"
	"github.com/affer-dev/affer/internal/permissions"
	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/store"
	"github.com/affer-dev/affer/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestNoDuplicateCommandsInCatalogAndUILists(t *testing.T) {
	app := &App{
		VM:    NewViewModel(),
		Theme: NewTheme(builtinPalettes["affer"], true),
		Custom: []commands.Command{
			{Name: "deploy", Description: "first deploy", Source: "user"},
			{Name: "deploy", Description: "dup deploy", Source: "project"},
			{Name: "agent", Description: "collides with builtin", Source: "project"},
			{Name: "models", Description: "collides with builtin alias", Source: "project"},
		},
	}

	cat := Catalog(app)
	seen := map[string]int{}
	for _, sp := range cat {
		k := strings.ToLower(sp.Name)
		seen[k]++
		if seen[k] > 1 {
			t.Fatalf("duplicate command %q in Catalog", sp.Name)
		}
	}

	// Merged alias commands should appear once under their primary name.
	for _, absent := range []string{"models", "agents", "usage", "quit", "sessions"} {
		if seen[absent] != 0 {
			t.Fatalf("duplicate command %q should be consolidated as an alias, got count=%d", absent, seen[absent])
		}
		if !IsBuiltin(absent) {
			t.Fatalf("expected IsBuiltin(%q) to remain true via alias", absent)
		}
		if _, ok := FindCommandSpec(app, absent); !ok {
			t.Fatalf("expected FindCommandSpec(%q) to resolve via alias", absent)
		}
	}
	for _, primary := range []string{"model", "agent", "cost", "exit", "session"} {
		if seen[primary] != 1 {
			t.Fatalf("expected primary command %q count=1, got %d", primary, seen[primary])
		}
	}

	// Ensure / popup matches never repeat command names.
	mdl := newModel(app)
	app.Input = "/"
	matches := mdl.slashMatches()
	popupSeen := map[string]int{}
	for _, m := range matches {
		popupSeen[strings.ToLower(m.Name)]++
		if popupSeen[strings.ToLower(m.Name)] > 1 {
			t.Fatalf("duplicate command %q in slashMatches", m.Name)
		}
	}
	if popupSeen["/agent"] != 1 || popupSeen["/agents"] != 0 {
		t.Fatalf("unexpected /agent popup counts: /agent=%d /agents=%d", popupSeen["/agent"], popupSeen["/agents"])
	}
	if popupSeen["/model"] != 1 || popupSeen["/models"] != 0 {
		t.Fatalf("unexpected /model popup counts: /model=%d /models=%d", popupSeen["/model"], popupSeen["/models"])
	}

	// Modal lists (/commands and /help) also have zero duplicate command items.
	for _, kind := range []modalKind{modalCommands, modalHelp} {
		mdl.openModal(kind)
		items := mdl.buildModalItems()
		itemSeen := map[string]int{}
		for _, it := range items {
			if it.IsHeader || it.ID == "" {
				continue
			}
			k := strings.ToLower(it.ID)
			itemSeen[k]++
			if itemSeen[k] > 1 {
				t.Fatalf("duplicate item %q in modal %v", it.ID, kind)
			}
		}
	}
}

func TestMarkdownRichColorsAndNoColorSafety(t *testing.T) {
	sample := strings.Join([]string{
		"# Top Heading",
		"## Sub Heading",
		"",
		"Plain **bold** text and *italic* and `inline_code` plus ~~old~~.",
		"**1. `C:\\Users\\arkyyf\\AFFER.md`** — 45 bytes, check snake_case_var.",
		"> quoted note",
		"- item one",
		"",
		"```go",
		"x := 1",
		"```",
		"",
		"See [docs](https://example.com).",
	}, "\n")

	for _, name := range ThemeNames() {
		pal := builtinPalettes[name]
		if pal.Strong == "" || pal.Em == "" || pal.Code == "" || pal.CodeBg == "" {
			t.Fatalf("theme %q missing markdown palette colors: %+v", name, pal)
		}
		if pal.Strong == pal.Text || pal.Code == pal.Text {
			t.Fatalf("theme %q markdown accent colors should contrast with Text: %+v", name, pal)
		}

		colored := NewTheme(pal, false)
		if !colored.Bold.GetBold() || colored.Bold.GetForeground() != lipgloss.Color(pal.Strong) {
			t.Fatalf("theme %q unexpected Bold style", name)
		}
		if !colored.Italic.GetItalic() || colored.Italic.GetForeground() != lipgloss.Color(pal.Em) {
			t.Fatalf("theme %q unexpected Italic style", name)
		}
		if colored.Code.GetForeground() != lipgloss.Color(pal.Code) || colored.Code.GetBackground() != lipgloss.Color(pal.CodeBg) {
			t.Fatalf("theme %q unexpected Code style", name)
		}
		if !colored.Heading1.GetBold() || !colored.Heading2.GetBold() || !colored.Heading3.GetBold() {
			t.Fatalf("theme %q headings should be bold", name)
		}

		out := renderAssistantText(sample, colored, 80)
		if strings.Contains(out, "**bold**") || strings.Contains(out, "*italic*") || strings.Contains(out, "`inline_code`") {
			t.Fatalf("theme %q: raw inline markers leaked into rendered output:\n%s", name, out)
		}
		if !strings.Contains(out, "snake_case_var") {
			t.Fatalf("theme %q: snake_case identifier corrupted:\n%s", name, out)
		}
		if !strings.Contains(out, `C:\Users\arkyyf\AFFER.md`) {
			t.Fatalf("theme %q: nested inline code path missing:\n%s", name, out)
		}
		if !strings.Contains(out, "│ x := 1") || !strings.Contains(out, "│ quoted note") {
			t.Fatalf("theme %q: expected formatted code block and blockquote bars:\n%s", name, out)
		}

		plain := NewTheme(pal, true)
		if plain.Bold.GetBold() || plain.Italic.GetItalic() || plain.Bold.GetForeground() != (lipgloss.NoColor{}) {
			t.Fatalf("theme %q: NO_COLOR styles must remain unstyled", name)
		}
		noColorOut := renderAssistantText(sample, plain, 80)
		if strings.Contains(noColorOut, "\x1b") {
			t.Fatalf("theme %q: NO_COLOR output must contain zero ANSI escapes, got:\n%q", name, noColorOut)
		}
		if !strings.Contains(noColorOut, "bold") || !strings.Contains(noColorOut, "snake_case_var") {
			t.Fatalf("theme %q: NO_COLOR lost content:\n%s", name, noColorOut)
		}
	}

	diffNotice := strings.Join([]string{
		"Workspace changes:",
		"  M  cmd/main.go",
		"  A  new.go",
		"",
		"--- a/cmd/main.go",
		"+++ b/cmd/main.go",
		"@@ -1,1 +1,1 @@",
		"-oldLine()",
		"+newLine()",
	}, "\n")

	coloredTheme := NewTheme(builtinPalettes["affer"], false)
	coloredNotice := renderNoticeMessage(diffNotice, coloredTheme, 80)
	if !strings.Contains(coloredNotice, "• Workspace changes:") || !strings.Contains(coloredNotice, "M  cmd/main.go") {
		t.Fatalf("expected bullet header and workspace changes in colored notice:\n%s", coloredNotice)
	}

	plainTheme := NewTheme(builtinPalettes["affer"], true)
	plainNotice := renderNoticeMessage(diffNotice, plainTheme, 80)
	if strings.Contains(plainNotice, "\x1b") {
		t.Fatalf("expected zero ANSI escapes in NO_COLOR notice rendering, got %q", plainNotice)
	}
}

func TestResumeSessionRestoresToolsArgsResultsAndStartupHydration(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.Open(paths.DefaultDBPath(dataDir))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	now := time.Now().UnixMilli()
	sess, err := st.CreateSession(&schema.Session{
		ID:          "sess-resume-tools",
		Title:       "Disk cleanup",
		ProjectDir:  dataDir,
		TimeCreated: now,
		TimeUpdated: now,
		Model:       "openai/gpt-4o",
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	msgs := []*schema.Message{
		{
			ID: "m1", SessionID: sess.ID, Role: schema.RoleUser, TimeCreated: now + 1,
			Parts: []schema.Part{{ID: "p1", Type: schema.PartText, Text: "scan disk"}},
		},
		{
			ID: "m2", SessionID: sess.ID, Role: schema.RoleAssistant, TimeCreated: now + 2,
			Parts: []schema.Part{
				{ID: "p2", Type: schema.PartReasoning, Text: "check sizes"},
				{ID: "p3", Type: schema.PartText, Text: "Scanning temp dirs."},
				{
					ID: "p4", Type: schema.PartToolCall, CallID: "call-1", Tool: "bash",
					Args: map[string]any{"command": "du -sh /tmp"},
				},
				{ID: "p5", Type: schema.PartFinish, Reason: schema.FinishToolUse, Time: now + 2},
			},
		},
		{
			ID: "m3", SessionID: sess.ID, Role: schema.RoleUser, TimeCreated: now + 3,
			Parts: []schema.Part{
				{
					ID: "p6", Type: schema.PartToolResult, CallID: "call-1", Tool: "bash",
					Output: "1.1G /tmp\nsecond output line", IsError: false,
				},
			},
		},
		{
			ID: "m4", SessionID: sess.ID, Role: schema.RoleAssistant, TimeCreated: now + 4,
			Parts: []schema.Part{
				{
					ID: "p7", Type: schema.PartToolCall, CallID: "call-2", Tool: "read",
					Args: map[string]any{"path": "missing.txt"},
				},
				{ID: "p8", Type: schema.PartFinish, Reason: schema.FinishToolUse, Time: now + 4},
			},
		},
		{
			ID: "m5", SessionID: sess.ID, Role: schema.RoleUser, TimeCreated: now + 5,
			Parts: []schema.Part{
				{
					ID: "p9", Type: schema.PartToolResult, CallID: "call-2", Tool: "read",
					Output: "file not found\ndetails line", IsError: true,
				},
			},
		},
		{
			ID: "m6", SessionID: sess.ID, Role: schema.RoleAssistant, TimeCreated: now + 6,
			Parts: []schema.Part{
				{ID: "p10", Type: schema.PartText, Text: "Done scanning."},
				{ID: "p11", Type: schema.PartFinish, Reason: schema.FinishEndTurn, Time: now + 6},
			},
		},
	}
	for _, m := range msgs {
		if err := st.AppendMessage(m); err != nil {
			t.Fatalf("append %s: %v", m.ID, err)
		}
	}

	app := &App{
		Store: st,
		VM:    NewViewModel(),
		Theme: NewTheme(builtinPalettes["affer"], true),
		Root:  dataDir,
	}
	if err := app.ResumeSession(sess.ID); err != nil {
		t.Fatalf("ResumeSession failed: %v", err)
	}

	var rows []*ToolRow
	for _, mv := range app.VM.Messages {
		rows = append(rows, mv.ToolRows...)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 restored tool rows, got %d", len(rows))
	}
	if rows[0].Tool != "bash" || !strings.Contains(rows[0].Args, "command=du -sh /tmp") || rows[0].State != ToolDone {
		t.Fatalf("unexpected first restored row: %+v", *rows[0])
	}
	if rows[0].FullResult != "1.1G /tmp\nsecond output line" {
		t.Fatalf("expected FullResult preserved, got %q", rows[0].FullResult)
	}
	if rows[1].Tool != "read" || !strings.Contains(rows[1].Args, "path=missing.txt") || rows[1].State != ToolFailed || !rows[1].IsError {
		t.Fatalf("unexpected second restored row: %+v", *rows[1])
	}

	renderedCollapsed := RenderConversation(app.VM, app.Theme, 100, "⠋")
	if !strings.Contains(renderedCollapsed, "bash (command=du -sh /tmp)") || !strings.Contains(renderedCollapsed, "1.1G /tmp") {
		t.Fatalf("expected tool args and preview in collapsed resumed view:\n%s", renderedCollapsed)
	}
	if strings.Contains(renderedCollapsed, "second output line") {
		t.Fatalf("did not expect full multi-line tool output before ctrl+o:\n%s", renderedCollapsed)
	}

	// ctrl+o should expand ALL resumed tool blocks across rounds.
	mdl := newModel(app)
	updated, _ := mdl.Update(tea.KeyMsg{Type: tea.KeyCtrlO})
	mdl = updated.(model)
	renderedExpanded := RenderConversation(mdl.app.VM, mdl.app.Theme, 100, "⠋")
	if !strings.Contains(renderedExpanded, "second output line") || !strings.Contains(renderedExpanded, "details line") {
		t.Fatalf("expected ctrl+o to expand all resumed tool outputs:\n%s", renderedExpanded)
	}

	// Cold start via NewApp(SessionID) should also hydrate history immediately.
	_ = st.Close()
	coldApp, err := NewApp(Options{Config: &config.Config{}, DataDir: dataDir, SessionID: sess.ID})
	if err != nil {
		t.Fatalf("NewApp cold resume failed: %v", err)
	}
	defer coldApp.Close()
	if len(coldApp.VM.Messages) == 0 {
		t.Fatalf("expected NewApp with SessionID to hydrate VM.Messages")
	}
	var coldRows []*ToolRow
	for _, mv := range coldApp.VM.Messages {
		coldRows = append(coldRows, mv.ToolRows...)
	}
	if len(coldRows) != 2 {
		t.Fatalf("expected 2 tool rows on cold startup resume, got %d", len(coldRows))
	}
}

func runGitTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestDiffSummaryGuardsHomeRepoAndCapsUntracked(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary unavailable")
	}

	homeRepo := t.TempDir()
	runGitTest(t, homeRepo, "init")
	if err := os.WriteFile(filepath.Join(homeRepo, "NTUSER.DAT"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	homeOut := diffSummary(homeRepo, homeRepo)
	if !strings.Contains(homeOut, "diff skipped: git root is home directory") {
		t.Fatalf("expected home-directory empty repo guard, got: %q", homeOut)
	}

	proj := t.TempDir()
	runGitTest(t, proj, "init")
	runGitTest(t, proj, "config", "user.name", "affer-test")
	runGitTest(t, proj, "config", "user.email", "affer@example.com")
	tracked := filepath.Join(proj, "tracked.txt")
	if err := os.WriteFile(tracked, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, proj, "add", "tracked.txt")
	runGitTest(t, proj, "commit", "-m", "init")

	if err := os.WriteFile(tracked, []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		name := filepath.Join(proj, "extra-"+strconv.Itoa(i)+".txt")
		if err := os.WriteFile(name, []byte("u\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	out := diffSummary(proj, t.TempDir())
	if !strings.Contains(out, "tracked.txt") || !strings.Contains(out, "+after") {
		t.Fatalf("expected tracked modification and unified diff, got:\n%s", out)
	}
	if !strings.Contains(out, "... and 5 more untracked entries") {
		t.Fatalf("expected untracked cap notice (20 - 15 = 5), got:\n%s", out)
	}
}

func TestStatusLineIgnoresPriorResumedTokensUntilNewTurnUsage(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.Open(paths.DefaultDBPath(dataDir))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	now := time.Now().UnixMilli()
	sess, err := st.CreateSession(&schema.Session{
		ID:               "sess-token-status",
		Title:            "Prior tokens",
		ProjectDir:       dataDir,
		CompletionTokens: 3758,
		TimeCreated:      now,
		TimeUpdated:      now,
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	app := &App{
		Store: st,
		VM:    NewViewModel(),
		Theme: NewTheme(builtinPalettes["affer"], true),
		Root:  dataDir,
	}
	if err := app.ResumeSession(sess.ID); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}

	app.VM.Apply(schema.AgentEvent{Type: "user_message", Text: "continu"})
	app.VM.Apply(schema.AgentEvent{
		Type:    "status",
		Status:  schema.PhaseGenerating,
		Message: "waiting on provider (OPENROUTER PROCESSING)…",
	})
	line := RenderStatus(app.VM, app.Theme, 12*time.Second)
	if !strings.Contains(line, "OPENROUTER PROCESSING") {
		t.Fatalf("expected queue detail in status line, got %q", line)
	}
	if strings.Contains(line, "3758") {
		t.Fatalf("status line must not report prior session completion tokens on a new pending turn: %q", line)
	}

	app.VM.Apply(schema.AgentEvent{Type: "round_end", Usage: &schema.Usage{Input: 100, Output: 42}})
	app.VM.Apply(schema.AgentEvent{Type: "status", Status: schema.PhaseGenerating})
	line2 := RenderStatus(app.VM, app.Theme, 14*time.Second)
	if !strings.Contains(line2, "42 tokens") {
		t.Fatalf("expected current turn output tokens once received, got %q", line2)
	}
	_, _, outTok, _ := app.CostAndTokens()
	if outTok != 3758 {
		t.Fatalf("expected CostAndTokens to keep prior session total, got %d", outTok)
	}
}

func TestSessionPickerGroupingAndTitleFallback(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.Open(paths.DefaultDBPath(dataDir))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	now := time.Now()
	todayNoon := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, now.Location())
	todayEarly := todayNoon.Add(-1 * time.Hour)
	todayLate := todayNoon.Add(1 * time.Hour)
	yest := todayNoon.AddDate(0, 0, -1)

	proj := dataDir
	seedMsg := func(sid, msgID, text string, ts int64) {
		t.Helper()
		if err := st.AppendMessage(&schema.Message{
			ID: msgID, SessionID: sid, Role: schema.RoleUser, TimeCreated: ts,
			Parts: []schema.Part{{ID: msgID + "-p", Type: schema.PartText, Text: text}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB().Exec(`UPDATE sessions SET time_updated = ?, recency_at = ? WHERE id = ?`, ts, ts, sid); err != nil {
			t.Fatal(err)
		}
	}

	_, err = st.CreateSession(&schema.Session{
		ID: "s-active", ProjectDir: proj,
		TimeCreated: todayLate.UnixMilli(), TimeUpdated: todayLate.UnixMilli(), RecencyAt: todayLate.UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	seedMsg("s-active", "m-act", "active topic", todayLate.UnixMilli())

	// Simulate older session created yesterday with new activity today (stale TimeUpdated, fresh RecencyAt)
	_, err = st.CreateSession(&schema.Session{
		ID: "s-resumed", ProjectDir: proj, FirstUserMessage: "hi bro whats up what can u do ?",
		TimeCreated: yest.UnixMilli(), TimeUpdated: yest.UnixMilli(), RecencyAt: yest.UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	seedMsg("s-resumed", "m-res", "hi bro whats up what can u do ?", yest.UnixMilli())
	if _, err := st.DB().Exec(`UPDATE sessions SET time_updated = ?, recency_at = ? WHERE id = ?`, yest.UnixMilli(), todayNoon.UnixMilli(), "s-resumed"); err != nil {
		t.Fatal(err)
	}

	_, err = st.CreateSession(&schema.Session{
		ID: "s-early", ProjectDir: proj,
		TimeCreated: todayEarly.UnixMilli(), TimeUpdated: todayEarly.UnixMilli(), RecencyAt: todayEarly.UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	seedMsg("s-early", "m-ear", "early prompt", todayEarly.UnixMilli())

	_, err = st.CreateSession(&schema.Session{
		ID: "s-yest", ProjectDir: proj, Preview: "yesterday cleanup",
		TimeCreated: yest.Add(-time.Hour).UnixMilli(), TimeUpdated: yest.Add(-time.Hour).UnixMilli(), RecencyAt: yest.Add(-time.Hour).UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	seedMsg("s-yest", "m-yest", "yesterday cleanup", yest.Add(-time.Hour).UnixMilli())

	_, err = st.CreateSession(&schema.Session{
		ID: "s-pinned", ProjectDir: proj, Title: "Pinned Old", IsPinned: true,
		TimeCreated: yest.Add(-2 * time.Hour).UnixMilli(), TimeUpdated: yest.Add(-2 * time.Hour).UnixMilli(), RecencyAt: yest.Add(-2 * time.Hour).UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	seedMsg("s-pinned", "m-pin", "pinned body", yest.Add(-2*time.Hour).UnixMilli())

	// Empty session with 0 messages must NOT appear in /session picker.
	_, err = st.CreateSession(&schema.Session{
		ID: "s-empty", ProjectDir: proj,
		TimeCreated: todayLate.Add(time.Minute).UnixMilli(), TimeUpdated: todayLate.Add(time.Minute).UnixMilli(), RecencyAt: todayLate.Add(time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}

	app := &App{
		Store:     st,
		VM:        NewViewModel(),
		Theme:     NewTheme(builtinPalettes["affer"], true),
		Root:      proj,
		sessionID: "s-active",
	}
	mdl := newModel(app)
	mdl.openModal(modalSession)
	items := mdl.buildModalItems()

	var headers []string
	var order []string
	labels := map[string]string{}
	for _, it := range items {
		if it.IsHeader {
			headers = append(headers, it.Header)
		} else {
			order = append(order, it.ID)
			labels[it.ID] = it.Label
		}
	}

	wantHeaders := []string{"Pinned", "Today", "Yesterday"}
	if strings.Join(headers, ",") != strings.Join(wantHeaders, ",") {
		t.Fatalf("expected non-repeating monotonic headers %v, got %v", wantHeaders, headers)
	}
	wantOrder := []string{"s-pinned", "s-active", "s-resumed", "s-early", "s-yest"}
	if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("expected order %v, got %v", wantOrder, order)
	}
	if labels["s-resumed"] != "hi bro whats up what can u do ?" {
		t.Fatalf("expected FirstUserMessage fallback title, got %q", labels["s-resumed"])
	}
	if labels["s-yest"] != "yesterday cleanup" {
		t.Fatalf("expected Preview fallback title, got %q", labels["s-yest"])
	}

	// Query search matches fallback FirstUserMessage too.
	mdl.modalQuery = "whats up"
	filtered := mdl.buildModalItems()
	var ids []string
	for _, it := range filtered {
		if !it.IsHeader {
			ids = append(ids, it.ID)
		}
	}
	if len(ids) != 1 || ids[0] != "s-resumed" {
		t.Fatalf("expected search on FirstUserMessage to find s-resumed, got %v", ids)
	}

	// Appending a user message updates both recency_at and time_updated in store.
	if err := st.AppendMessage(&schema.Message{
		ID: "msg-touch", SessionID: "s-yest", Role: schema.RoleUser,
		TimeCreated: todayLate.UnixMilli(),
		Parts:       []schema.Part{{ID: "p-touch", Type: schema.PartText, Text: "fresh prompt"}},
	}); err != nil {
		t.Fatal(err)
	}
	updatedSess, err := st.GetSession("s-yest")
	if err != nil {
		t.Fatal(err)
	}
	if updatedSess.TimeUpdated < todayLate.UnixMilli() || updatedSess.RecencyAt < todayLate.UnixMilli() {
		t.Fatalf("expected AppendMessage to bump both TimeUpdated (%d) and RecencyAt (%d) >= %d",
			updatedSess.TimeUpdated, updatedSess.RecencyAt, todayLate.UnixMilli())
	}
}

func TestFooterSpacingWhileRunningAndScrolled(t *testing.T) {
	app := &App{
		Cfg:      &config.Config{},
		VM:       NewViewModel(),
		Theme:    NewTheme(builtinPalettes["affer"], true),
		Root:     t.TempDir(),
		modelRef: "gemini/gemini-3.8-flash",
		running:  true,
	}
	var longBody strings.Builder
	for i := 0; i < 40; i++ {
		longBody.WriteString("line content\n")
	}
	app.VM.Apply(schema.AgentEvent{Type: "user_message", Text: "check"})
	app.VM.Apply(schema.AgentEvent{Type: "text_delta", Text: longBody.String()})
	app.VM.Apply(schema.AgentEvent{Type: "status", Status: schema.PhaseGenerating, Message: "retrying"})

	mdl := newModel(app)
	mdl.width = 100
	mdl.height = 24
	mdl.scrollOffset = 5

	view := mdl.View()
	lines := strings.Split(view, "\n")
	genIdx, hintIdx, modelIdx := -1, -1, -1
	for i, ln := range lines {
		if strings.Contains(ln, "Generating…") {
			genIdx = i
		}
		if strings.Contains(ln, "Response running") {
			hintIdx = i
		}
		if strings.Contains(ln, "gemini/gemini-3.8-flash") {
			modelIdx = i
		}
	}
	if genIdx <= 0 || hintIdx <= genIdx || modelIdx <= hintIdx {
		t.Fatalf("expected ordered status/hint/model lines, got gen=%d hint=%d model=%d\n%s", genIdx, hintIdx, modelIdx, view)
	}
	if strings.TrimSpace(lines[genIdx-1]) != "" {
		t.Fatalf("expected blank gap above Generating status, got %q\n%s", lines[genIdx-1], view)
	}
	if strings.TrimSpace(lines[modelIdx-1]) != "" {
		t.Fatalf("expected blank gap between Response running hint and model pill, got %q\n%s", lines[modelIdx-1], view)
	}
}

func TestModelSelectorShowsConnectedProvidersOnly(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("AFFER_DATA_DIR", filepath.Join(tmp, "data"))
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("NO_COLOR", "1")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("GROQ_API_KEY", "")
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "test-gemini-only")

	cfg := config.NewDefault()
	app, err := NewApp(Options{Config: cfg, DataDir: filepath.Join(tmp, "data")})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	// ConnectedCatalogModels includes gemini + no-auth ollama, never unconnected anthropic/openai/groq/deepseek/openrouter.
	connected := app.ConnectedCatalogModels()
	seenProv := map[string]bool{}
	for _, mc := range connected {
		if !mc.Connected {
			t.Fatalf("unexpected unconnected model in ConnectedCatalogModels: %+v", mc)
		}
		seenProv[mc.Provider] = true
	}
	if !seenProv["gemini"] {
		t.Fatalf("expected connected gemini in ConnectedCatalogModels, got %+v", seenProv)
	}
	for _, unconn := range []string{"anthropic", "openai", "groq", "deepseek", "openrouter"} {
		if seenProv[unconn] {
			t.Fatalf("expected unconnected provider %q excluded from ConnectedCatalogModels", unconn)
		}
	}

	// Model selector modal only renders connected provider headers/models.
	mdl := newModel(app)
	mdl.openModal(modalModel)
	items := mdl.buildModalItems()
	for _, it := range items {
		if it.IsHeader {
			for _, unconn := range []string{"Anthropic", "OpenAI", "Groq", "DeepSeek", "OpenRouter"} {
				if strings.Contains(it.Header, unconn) {
					t.Fatalf("unconnected provider header %q appeared in modalModel: %+v", it.Header, items)
				}
			}
		} else {
			if strings.HasPrefix(it.ID, "anthropic/") || strings.HasPrefix(it.ID, "openai/") ||
				strings.HasPrefix(it.ID, "groq/") || strings.HasPrefix(it.ID, "deepseek/") ||
				strings.HasPrefix(it.ID, "openrouter/") {
				t.Fatalf("unconnected model %q appeared in modalModel", it.ID)
			}
		}
	}

	// /model inline autocomplete and /models filter also exclude unconnected providers.
	for _, cand := range app.ModelChoicesForComplete("") {
		if cand.Badge != "gemini" && cand.Badge != "ollama" {
			t.Fatalf("unexpected unconnected completion candidate: %+v", cand)
		}
	}
	if filtered := app.ModelChoicesFiltered("claude"); !strings.Contains(filtered, "no connected models match") {
		t.Fatalf("expected unconnected claude to be excluded from /models filter, got %q", filtered)
	}
	if summary := app.ModelListSummary(); strings.Contains(summary, "anthropic/") || strings.Contains(summary, "openai/") {
		t.Fatalf("expected unconnected models excluded from ModelListSummary, got:\n%s", summary)
	}
}

func TestMarkdownTableAlignmentWrappingAndNoColor(t *testing.T) {
	md := strings.Join([]string{
		"Current prices:",
		"| Model | Input | Output | Notes |",
		"| :--- | ---: | :---: | --- |",
		"| **claude-sonnet-5-5** | 3 | 15 | `fast` |",
		"| claude-opus-4-6 | 15 | 75 | `a \\| b` pipe |",
		"",
		"Normal text with A | B pipe stays paragraph.",
	}, "\n")

	// Colored theme produces aligned box borders and preserves escaped pipe.
	colored := NewTheme(builtinPalettes["affer"], false)
	outColored := renderAssistantText(md, colored, 100)
	if !strings.Contains(outColored, "┌") || !strings.Contains(outColored, "├") || !strings.Contains(outColored, "└") {
		t.Fatalf("expected box-drawn table borders:\n%s", outColored)
	}
	if !strings.Contains(outColored, "a | b") {
		t.Fatalf("expected escaped pipe preserved inside table cell:\n%s", outColored)
	}

	// Verify NO_COLOR alignment & zero ANSI escapes.
	plain := NewTheme(builtinPalettes["affer"], true)
	outPlain := renderAssistantText(md, plain, 100)
	if strings.Contains(outPlain, "\x1b") {
		t.Fatalf("expected zero ANSI escapes in NO_COLOR table:\n%q", outPlain)
	}
	var tableLines []string
	for _, ln := range strings.Split(outPlain, "\n") {
		if strings.HasPrefix(ln, "┌") || strings.HasPrefix(ln, "│") || strings.HasPrefix(ln, "├") || strings.HasPrefix(ln, "└") {
			tableLines = append(tableLines, ln)
		}
	}
	if len(tableLines) != 6 {
		t.Fatalf("expected 6 table lines (top, hdr, sep, 2 rows, bottom), got %d:\n%s", len(tableLines), outPlain)
	}
	wantW := ansi.StringWidth(tableLines[0])
	for idx, ln := range tableLines {
		if gotW := ansi.StringWidth(ln); gotW != wantW {
			t.Fatalf("table line %d misaligned: width=%d want=%d\nline: %q\nfull:\n%s", idx, gotW, wantW, ln, outPlain)
		}
	}
	if !strings.Contains(tableLines[3], " 3 │") {
		t.Fatalf("expected right-aligned Input column, got %q", tableLines[3])
	}

	// Narrow width wraps cells inside aligned box without overflowing width.
	narrow := renderAssistantText(md, plain, 42)
	for _, ln := range strings.Split(narrow, "\n") {
		if strings.HasPrefix(ln, "┌") || strings.HasPrefix(ln, "│") || strings.HasPrefix(ln, "├") || strings.HasPrefix(ln, "└") {
			if w := ansi.StringWidth(ln); w > 42 {
				t.Fatalf("narrow table line exceeded width 42 (got %d): %q", w, ln)
			}
		}
	}

	// Table without outer pipes parses cleanly as a table.
	noOuter := "Col A | Col B\n--- | ---\nfoo | bar"
	noOuterOut := renderAssistantText(noOuter, plain, 80)
	if !strings.Contains(noOuterOut, "┌") || !strings.Contains(noOuterOut, "│ foo") {
		t.Fatalf("expected pipe-without-outer-borders table rendered:\n%s", noOuterOut)
	}
	// Normal paragraph with pipe must not render as a table.
	if strings.Contains(outPlain, "Normal text with A │ B") {
		t.Fatalf("prose line with pipe should remain paragraph, got:\n%s", outPlain)
	}
}

func TestConversationAndMarkdownVerticalSpacing(t *testing.T) {
	th := NewTheme(builtinPalettes["affer"], true)
	vm := NewViewModel()
	vm.Apply(schema.AgentEvent{Type: "user_message", Text: "first question"})
	vm.Apply(schema.AgentEvent{Type: "reasoning_delta", Text: "thinking"})
	vm.Apply(schema.AgentEvent{Type: "text_delta", Text: "Intro line\n## Next Heading\n| A | B |\n|---|---|\n| 1 | 2 |\nAfter table."})
	vm.Apply(schema.AgentEvent{Type: "tool_start", CallID: "c1", Tool: "bash", Args: map[string]any{"command": "ls"}})
	vm.Apply(schema.AgentEvent{Type: "tool_result", CallID: "c1", Tool: "bash", Output: "ok"})
	vm.Apply(schema.AgentEvent{Type: "round_end"})
	vm.Apply(schema.AgentEvent{Type: "text_delta", Text: "Final summary."})
	vm.Apply(schema.AgentEvent{Type: "round_end"})
	vm.Apply(schema.AgentEvent{Type: "user_message", Text: "second question"})
	vm.Apply(schema.AgentEvent{Type: "error", Message: "boom"})

	rendered := RenderConversation(vm, th, 80, "")
	for _, want := range []string{
		"\n\n✻ Thought",
		"Intro line\n\nNext Heading\n",
		"└─────┴─────┘\n\nAfter table.",
		"After table.\n\n● bash",
		"└ ok\n\nFinal summary.",
		"Final summary.\n\n second question",
		"\n\nerror: boom",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected clean blank spacing matching %q in:\n%s", want, rendered)
		}
	}
}

func TestNewAppAndNewSessionDeferPersistenceUntilConversation(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("AFFER_DATA_DIR", filepath.Join(tmp, "data"))
	t.Setenv("HOME", tmp)
	t.Setenv("NO_COLOR", "1")
	t.Setenv("GEMINI_API_KEY", "test-key")

	dataDir := filepath.Join(tmp, "data")
	app, err := NewApp(Options{Config: config.NewDefault(), DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	// Launching affer without sending any prompt must NOT persist an empty session.
	all, err := app.Store.ListAllSessions(50)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 0 || len(app.ListSessions()) != 0 {
		t.Fatalf("expected 0 saved sessions before any conversation, got db=%d listed=%d", len(all), len(app.ListSessions()))
	}

	// Changing model, running /doctor, or starting /new also must not persist anything.
	app.SetModel("gemini/gemini-2.5-pro")
	_ = app.RunDoctor()
	app.NewSession()
	all, _ = app.Store.ListAllSessions(50)
	if len(all) != 0 {
		t.Fatalf("expected 0 saved sessions after /model + /doctor + /new without prompt, got %d", len(all))
	}

	// Once a real conversation starts with a model, the session IS persisted.
	fp := &fakeTUIProvider{replies: []string{"hello back"}}
	app.Agent = agent.New(agent.Options{
		Model:      "test/m",
		ProjectDir: app.Root,
		Store:      app.Store,
		Registry:   tools.NewRegistry(),
		Perm:       &permissions.Engine{Cfg: permissions.Config{Mode: permissions.ModeBypass}},
		ResolveProvider: func(string) (ai.Provider, schema.ModelPrice, error) {
			return fp, schema.ModelPrice{ContextWindow: 100000, DefaultMaxTokens: 1024}, nil
		},
	})
	ch, ok := app.SubmitPrompt("hi model")
	if !ok {
		t.Fatal("SubmitPrompt failed")
	}
	for ev := range ch {
		app.VM.Apply(ev)
	}

	all, _ = app.Store.ListAllSessions(50)
	if len(all) != 1 || len(app.ListSessions()) != 1 {
		t.Fatalf("expected exactly 1 persisted conversation session, got db=%d listed=%d", len(all), len(app.ListSessions()))
	}

	// Opening /new again without typing keeps total saved sessions at 1.
	app.NewSession()
	all, _ = app.Store.ListAllSessions(50)
	if len(all) != 1 || len(app.ListSessions()) != 1 {
		t.Fatalf("expected /new without prompt not to persist extra empty row, got db=%d listed=%d", len(all), len(app.ListSessions()))
	}
}

func TestSessionPermissionsSavedAcrossSessionsAndRestart(t *testing.T) {
	dataDir := t.TempDir()
	app, err := NewApp(Options{Config: config.NewDefault(), DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}

	fp := &fakeTUIProvider{replies: []string{"first reply", "second reply"}}
	app.Agent = agent.New(agent.Options{
		Model:      "test/m",
		ProjectDir: app.Root,
		Store:      app.Store,
		Registry:   tools.NewRegistry(),
		Perm:       app.permEngine,
		ResolveProvider: func(string) (ai.Provider, schema.ModelPrice, error) {
			return fp, schema.ModelPrice{ContextWindow: 100000, DefaultMaxTokens: 1024}, nil
		},
	})

	// Session A: switch to acceptEdits, run a turn, and record a session tool allow.
	if !app.SetPermMode("acceptEdits") {
		t.Fatal("SetPermMode(acceptEdits) failed")
	}
	ch, ok := app.SubmitPrompt("session A prompt")
	if !ok {
		t.Fatal("SubmitPrompt session A failed")
	}
	for ev := range ch {
		app.VM.Apply(ev)
	}
	sessAID := app.SessionID()
	app.permEngine.AddSessionAllow("Bash")
	app.persistSessionPermissions()

	// Verify DB row stores both permission mode and session allowed tools.
	rowA, err := app.Store.GetSession(sessAID)
	if err != nil {
		t.Fatal(err)
	}
	if rowA.PermissionMode != "acceptEdits" || len(rowA.SessionAllowedTools) != 1 || rowA.SessionAllowedTools[0] != "bash" {
		t.Fatalf("session A stored permissions = (%q, %v), want (acceptEdits, [bash])", rowA.PermissionMode, rowA.SessionAllowedTools)
	}

	// Session B: /new clears session-specific tool allows, switches to plan mode, saves separately.
	app.NewSession()
	if len(app.permEngine.SessionAllowedList()) != 0 {
		t.Fatalf("NewSession must clear prior session allowed tools, got %v", app.permEngine.SessionAllowedList())
	}
	if !app.SetPermMode("plan") {
		t.Fatal("SetPermMode(plan) failed")
	}
	ch2, ok := app.SubmitPrompt("session B prompt")
	if !ok {
		t.Fatal("SubmitPrompt session B failed")
	}
	for ev := range ch2 {
		app.VM.Apply(ev)
	}
	sessBID := app.SessionID()
	if sessBID == sessAID {
		t.Fatalf("expected distinct session IDs")
	}

	// Resuming Session A restores acceptEdits + [bash].
	if err := app.ResumeSession(sessAID); err != nil {
		t.Fatal(err)
	}
	if app.PermMode() != "acceptEdits" {
		t.Fatalf("expected resumed session A mode acceptEdits, got %q", app.PermMode())
	}
	if got := app.permEngine.SessionAllowedList(); len(got) != 1 || got[0] != "bash" {
		t.Fatalf("expected resumed session A allowed tools [bash], got %v", got)
	}

	// Switching back to Session B restores plan mode and clears [bash].
	if err := app.ResumeSession(sessBID); err != nil {
		t.Fatal(err)
	}
	if app.PermMode() != "plan" {
		t.Fatalf("expected resumed session B mode plan, got %q", app.PermMode())
	}
	if got := app.permEngine.SessionAllowedList(); len(got) != 0 {
		t.Fatalf("expected resumed session B allowed tools empty, got %v", got)
	}
	app.Close()

	// Simulating terminal restart with --resume=<sessAID> restores Session A's permissions.
	appResumed, err := NewApp(Options{Config: config.NewDefault(), DataDir: dataDir, SessionID: sessAID})
	if err != nil {
		t.Fatal(err)
	}
	if appResumed.PermMode() != "acceptEdits" {
		t.Fatalf("restarted resumed app mode = %q, want acceptEdits", appResumed.PermMode())
	}
	if got := appResumed.permEngine.SessionAllowedList(); len(got) != 1 || got[0] != "bash" {
		t.Fatalf("restarted resumed app allowed tools = %v, want [bash]", got)
	}
	appResumed.Close()

	// Fresh startup without SessionID remembers last used mode ("plan") via tui-state.json.
	appFresh, err := NewApp(Options{Config: config.NewDefault(), DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer appFresh.Close()
	if appFresh.PermMode() != "plan" {
		t.Fatalf("fresh app should restore last used perm mode from tui-state.json (plan), got %q", appFresh.PermMode())
	}
}

func TestNoDefaultModelUsesConnectedAndRecent(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("AFFER_DATA_DIR", filepath.Join(tmp, "data"))
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("NO_COLOR", "1")
	for _, k := range []string{
		"ANTHROPIC_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY",
		"OPENAI_API_KEY", "OPENROUTER_API_KEY", "GROQ_API_KEY", "DEEPSEEK_API_KEY",
	} {
		t.Setenv(k, "")
	}

	dataDir := filepath.Join(tmp, "data")
	appEmpty, err := NewApp(Options{Config: config.NewDefault(), DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	if got := appEmpty.ModelRef(); got != "" {
		appEmpty.Close()
		t.Fatalf("expected empty model when nothing connected, got %q", got)
	}
	appEmpty.Close()

	// Connecting gemini and openrouter + recording recent models picks most recent connected model.
	t.Setenv("OPENROUTER_API_KEY", "or-key")
	modelselect.RecordRecentModel(dataDir, "gemini/gemini-2.5-flash")
	modelselect.RecordRecentModel(dataDir, "openrouter/recursive/flint-v1.0:free")

	appOR, err := NewApp(Options{Config: config.NewDefault(), DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	if got := appOR.ModelRef(); got != "openrouter/recursive/flint-v1.0:free" {
		appOR.Close()
		t.Fatalf("expected connected recent model openrouter/recursive/flint-v1.0:free, got %q", got)
	}
	appOR.Close()

	// If openrouter disconnects while gemini key is added via SaveProviderKey,
	// SaveProviderKey picks gemini's recent model (gemini/gemini-2.5-flash), not starter.
	t.Setenv("OPENROUTER_API_KEY", "")
	appConn, err := NewApp(Options{Config: config.NewDefault(), DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer appConn.Close()
	if got := appConn.ModelRef(); got != "" {
		t.Fatalf("expected disconnected app to start with no model, got %q", got)
	}
	switched, err := appConn.SaveProviderKey("gemini", "gem-key")
	if err != nil {
		t.Fatal(err)
	}
	if switched != "gemini/gemini-2.5-flash" {
		t.Fatalf("SaveProviderKey switchedTo = %q, want recent gemini/gemini-2.5-flash", switched)
	}
}
