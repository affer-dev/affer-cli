package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/affer-dev/affer/internal/paths"
	"github.com/affer-dev/affer/internal/rollout"
	"github.com/affer-dev/affer/internal/schema"
)

func openCodexTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, dir
}

func TestCodexRolloutProjectionPaginationAndResolve(t *testing.T) {
	st, dir := openCodexTestStore(t)
	id := NewUUIDv7()
	now := time.Now().UnixMilli()
	sess, err := st.CreateSession(&schema.Session{
		ID:          id,
		Title:       "Refactor Auth",
		ProjectDir:  dir,
		Model:       "gemini/gemini-2.5-flash",
		Source:      "cli",
		Originator:  "affer-cli",
		TimeCreated: now,
		TimeUpdated: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if sess.RolloutPath == "" {
		t.Fatalf("expected non-empty rollout path")
	}
	if _, err := os.Stat(sess.RolloutPath); err != nil {
		t.Fatalf("expected rollout file on disk: %v", err)
	}

	// Resolve by unique prefix and case-insensitive title.
	if got, err := st.ResolveSession(id[:8], dir, false); err != nil || got.ID != id {
		t.Fatalf("ResolveSession prefix got=%v err=%v", got, err)
	}
	if got, err := st.ResolveSession("refactor auth", dir, false); err != nil || got.ID != id {
		t.Fatalf("ResolveSession title got=%v err=%v", got, err)
	}

	// Turn 1 & Turn 2 with messages + tool calls.
	if err := st.BeginTurn(id, "turn-1", "first prompt", "m1", "gemini", dir); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendMessage(&schema.Message{
		ID: "m1", SessionID: id, Role: schema.RoleUser, TimeCreated: now + 1,
		Parts: []schema.Part{{ID: "p1", Type: schema.PartText, Text: "first prompt"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendMessage(&schema.Message{
		ID: "m2", SessionID: id, Role: schema.RoleAssistant, TimeCreated: now + 2,
		Parts: []schema.Part{
			{ID: "p2", Type: schema.PartToolCall, CallID: "c1", Tool: "read", Args: map[string]any{"path": "a.go"}},
			{ID: "p3", Type: schema.PartText, Text: "done turn 1"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteTurn(id, "turn-1", "completed"); err != nil {
		t.Fatal(err)
	}

	if err := st.BeginTurn(id, "turn-2", "second prompt", "m1", "gemini", dir); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendMessage(&schema.Message{
		ID: "m3", SessionID: id, Role: schema.RoleUser, TimeCreated: now + 3,
		Parts: []schema.Part{{ID: "p4", Type: schema.PartText, Text: "second prompt"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteTurn(id, "turn-2", "completed"); err != nil {
		t.Fatal(err)
	}

	// Paginated turns & items.
	page1, err := st.ListTurns(id, 1, 0)
	if err != nil || page1.Total != 2 || len(page1.Turns) != 1 || page1.Turns[0].TurnID != "turn-1" {
		t.Fatalf("unexpected turns page 1: %+v err=%v", page1, err)
	}
	page2, err := st.ListTurns(id, 1, 1)
	if err != nil || page2.Total != 2 || len(page2.Turns) != 1 || page2.Turns[0].TurnID != "turn-2" {
		t.Fatalf("unexpected turns page 2: %+v err=%v", page2, err)
	}
	items1, err := st.ListItems(id, "turn-1", 10, 0)
	if err != nil || items1.Total != 3 || len(items1.Items) != 3 {
		t.Fatalf("unexpected items turn-1: %+v err=%v", items1, err)
	}
	proj, err := st.GetProjectionState(id)
	if err != nil || proj.NextRolloutByteOffset == 0 || proj.TotalTurns != 2 || proj.TotalItems != 4 {
		t.Fatalf("unexpected projection state: %+v err=%v", proj, err)
	}
}

func TestCodexArchivePinForkAtRevertAndQueue(t *testing.T) {
	st, dir := openCodexTestStore(t)
	now := time.Now().UnixMilli()

	sOld := NewUUIDv7()
	_, err := st.CreateSession(&schema.Session{ID: sOld, Title: "Pinned Old", ProjectDir: dir, TimeCreated: now - 1000, TimeUpdated: now - 1000})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PinSession(sOld, true); err != nil {
		t.Fatal(err)
	}

	sNew := NewUUIDv7()
	_, err = st.CreateSession(&schema.Session{ID: sNew, Title: "Recent Unpinned", ProjectDir: dir, TimeCreated: now, TimeUpdated: now})
	if err != nil {
		t.Fatal(err)
	}

	// Pinned sorts first despite older timestamp.
	list, err := st.ListSessions(dir, 10, false)
	if err != nil || len(list) != 2 || list[0].ID != sOld {
		t.Fatalf("expected pinned session first, got %+v err=%v", list, err)
	}

	// Build two turns on sNew.
	_ = st.BeginTurn(sNew, "t1", "q1", "m", "p", dir)
	_ = st.AppendMessage(&schema.Message{ID: "u1", SessionID: sNew, Role: schema.RoleUser, TimeCreated: now + 1, Parts: []schema.Part{{ID: "up1", Type: schema.PartText, Text: "q1"}}})
	_ = st.CompleteTurn(sNew, "t1", "completed")

	_ = st.BeginTurn(sNew, "t2", "q2", "m", "p", dir)
	_ = st.AppendMessage(&schema.Message{ID: "u2", SessionID: sNew, Role: schema.RoleUser, TimeCreated: now + 2, Parts: []schema.Part{{ID: "up2", Type: schema.PartText, Text: "q2"}}})
	_ = st.CompleteTurn(sNew, "t2", "completed")

	// Fork strictly before t2 -> fork only keeps u1!
	forked, err := st.ForkSessionAt(sNew, "", "t2", "Before Turn 2")
	if err != nil {
		t.Fatalf("ForkSessionAt: %v", err)
	}
	if forked.ForkedFromID != sNew || forked.Title != "Before Turn 2" {
		t.Fatalf("unexpected forked metadata: %+v", forked)
	}
	fMsgs, err := st.History(forked.ID, true)
	if err != nil || len(fMsgs) != 1 || fMsgs[0].Parts[0].Text != "q1" {
		t.Fatalf("expected only turn-1 message in fork, got %+v err=%v", fMsgs, err)
	}

	// Queue lifecycle + monotonic revision.
	qi, err := st.EnqueueItem(sNew, "follow up task", "followup")
	if err != nil || qi.Revision != 1 {
		t.Fatalf("EnqueueItem: %+v err=%v", qi, err)
	}
	popped, err := st.PopQueuedItem(sNew)
	if err != nil || popped == nil || popped.ID != qi.ID || popped.Status != "dispatched" || popped.Revision != 2 {
		t.Fatalf("PopQueuedItem: %+v err=%v", popped, err)
	}
	if err := st.MarkQueuedDone(qi.ID); err != nil {
		t.Fatal(err)
	}
	rev, err := st.QueueRevision(sNew)
	if err != nil || rev != 2 {
		t.Fatalf("QueueRevision=%d err=%v", rev, err)
	}

	// Revert sNew starting at t2 preserves t1 and workspace files.
	sentinel := filepath.Join(dir, "work.txt")
	_ = os.WriteFile(sentinel, []byte("keep me"), 0o600)
	removed, err := st.RevertSession(sNew, "t2")
	if err != nil || removed != 1 {
		t.Fatalf("RevertSession: removed=%d err=%v", removed, err)
	}
	if b, err := os.ReadFile(sentinel); err != nil || string(b) != "keep me" {
		t.Fatalf("workspace file touched by revert: %v", err)
	}
	msgsAfter, _ := st.History(sNew, true)
	if len(msgsAfter) != 1 || msgsAfter[0].Parts[0].Text != "q1" {
		t.Fatalf("expected only q1 after revert, got %+v", msgsAfter)
	}

	// Archive moves rollout file to archived_sessions/ and excludes from default list.
	arch, err := st.ArchiveSession(sNew)
	if err != nil || !arch.Archived {
		t.Fatalf("ArchiveSession: %+v err=%v", arch, err)
	}
	if _, err := os.Stat(arch.RolloutPath); err != nil {
		t.Fatalf("expected archived rollout file at %q: %v", arch.RolloutPath, err)
	}
	active, _ := st.ListSessions(dir, 10, false)
	for _, s := range active {
		if s.ID == sNew {
			t.Fatalf("archived session appeared in default active list")
		}
	}
	restored, err := st.UnarchiveSession(sNew)
	if err != nil || restored.Archived {
		t.Fatalf("UnarchiveSession: %+v err=%v", restored, err)
	}
}

func TestCodexBackfillAndLegacyMigrateRolloutsAndEphemeral(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Ephemeral session leaves zero files on disk.
	ephID := NewUUIDv7()
	if _, err := st.CreateSession(&schema.Session{
		ID: ephID, ProjectDir: dir, Ephemeral: true, TimeCreated: 100, TimeUpdated: 100,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.BeginTurn(ephID, "et1", "secret", "m", "p", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(paths.SessionsDir(dir)); !os.IsNotExist(err) {
		entries, _ := rollout.DiscoverRollouts(paths.SessionsDir(dir), false)
		if len(entries) != 0 {
			t.Fatalf("ephemeral session must not write rollout files: %+v", entries)
		}
	}
	if _, err := os.Stat(paths.SessionIndexPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("ephemeral session must not create session_index.jsonl")
	}

	// 2. Insert a raw legacy session row directly (pre-rollout style) and test MigrateRollouts.
	legacyID := "sess_legacy_1"
	if _, err := st.db.Exec(
		`INSERT INTO sessions(id, title, project_dir, time_created, time_updated, history_mode, rollout_path)
		 VALUES(?, 'Legacy Thread', ?, 1000, 2000, 'legacy', '')`,
		legacyID, dir,
	); err != nil {
		t.Fatal(err)
	}
	if err := st.appendMessageInternal(&schema.Message{
		ID: "lm1", SessionID: legacyID, Role: schema.RoleUser, TimeCreated: 1001,
		Parts: []schema.Part{{ID: "lp1", Type: schema.PartText, Text: "old question"}},
	}, false); err != nil {
		t.Fatal(err)
	}
	if err := st.appendMessageInternal(&schema.Message{
		ID: "lm2", SessionID: legacyID, Role: schema.RoleAssistant, TimeCreated: 1002,
		Parts: []schema.Part{{ID: "lp2", Type: schema.PartText, Text: "old answer"}},
	}, false); err != nil {
		t.Fatal(err)
	}

	dry, err := st.MigrateRollouts(false, nil)
	if err != nil || dry.Applied || dry.Candidates != 1 || dry.Migrated != 0 {
		t.Fatalf("unexpected dry-run report: %+v err=%v", dry, err)
	}
	applied, err := st.MigrateRollouts(true, nil)
	if err != nil || !applied.Applied || applied.Migrated != 1 {
		t.Fatalf("unexpected apply report: %+v err=%v", applied, err)
	}
	migSess, err := st.GetSession(legacyID)
	if err != nil || migSess.HistoryMode != "paginated" || migSess.RolloutPath == "" {
		t.Fatalf("legacy session not migrated: %+v err=%v", migSess, err)
	}
	turns, _ := st.ListTurns(legacyID, 10, 0)
	items, _ := st.ListItems(legacyID, "", 10, 0)
	if turns.Total != 1 || items.Total != 2 {
		t.Fatalf("expected 1 turn and 2 items after migration, got turns=%d items=%d", turns.Total, items.Total)
	}
	// Idempotent second run.
	dry2, err := st.MigrateRollouts(false, nil)
	if err != nil || dry2.Candidates != 0 {
		t.Fatalf("expected 0 remaining candidates, got %+v err=%v", dry2, err)
	}
	st.Close()

	// 3. Delete state.db completely and rebuild from disk rollouts + session_index.jsonl alone!
	if err := os.Remove(dbPath); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer rebuilt.Close()

	bf, err := rebuilt.BackfillFromRollouts()
	if err != nil || bf.SessionsImported != 1 || bf.TurnsProjected != 1 || bf.ItemsProjected != 2 {
		t.Fatalf("BackfillFromRollouts mismatch: %+v err=%v", bf, err)
	}
	restoredSess, err := rebuilt.GetSession(legacyID)
	if err != nil || restoredSess.Title != "Legacy Thread" {
		t.Fatalf("restored session mismatch: %+v err=%v", restoredSess, err)
	}
	hist, err := rebuilt.History(legacyID, true)
	if err != nil || len(hist) != 2 || hist[1].Parts[0].Text != "old answer" {
		t.Fatalf("rebuilt history mismatch: %+v err=%v", hist, err)
	}
}
