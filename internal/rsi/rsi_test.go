package rsi

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/affer-dev/affer/internal/paths"
	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/store"
)

func TestAnalyzeSessionCoversAllFailureClasses(t *testing.T) {
	sess := &schema.Session{
		ID:             "s-taxonomy",
		ProjectDir:     "/repo",
		Model:          "openrouter/baidu/ernie-5.5-flash-preview:free",
		PermissionMode: "plan",
		TimeUpdated:    1000,
	}
	msgs := []schema.Message{
		{
			ID: "u1", SessionID: sess.ID, Role: schema.RoleUser, TimeCreated: 1001,
			Parts: []schema.Part{{ID: "p1", Type: schema.PartText, Text: "improve cli"}},
		},
		{
			ID: "a1", SessionID: sess.ID, Role: schema.RoleAssistant, TimeCreated: 1002,
			Parts: []schema.Part{
				{ID: "p2", Type: schema.PartToolCall, CallID: "c-plan", Tool: "bash", Args: map[string]any{"command": "ls"}},
				{ID: "p3", Type: schema.PartToolCall, CallID: "c-badjson", Tool: "edit", InvalidArgs: "{broken"},
				{ID: "p4", Type: schema.PartToolCall, CallID: "c-perm", Tool: "write", Args: map[string]any{"path": "a.txt"}},
				{ID: "p5", Type: schema.PartToolCall, CallID: "c-hook", Tool: "bash", Args: map[string]any{"command": "rm -rf"}},
				{ID: "p6", Type: schema.PartToolCall, CallID: "c-loop-1", Tool: "read", Args: map[string]any{"path": "x.go"}},
				{ID: "p7", Type: schema.PartToolCall, CallID: "c-loop-2", Tool: "read", Args: map[string]any{"path": "x.go"}},
				{ID: "p8", Type: schema.PartToolCall, CallID: "c-loop-3", Tool: "read", Args: map[string]any{"path": "x.go"}},
				{ID: "p9", Type: schema.PartToolCall, CallID: "c-orphan", Tool: "glob", Args: map[string]any{"pattern": "*.go"}},
				{ID: "p10", Type: schema.PartFinish, Reason: schema.FinishMaxTokens, Time: 1003},
			},
		},
		{
			ID: "u2", SessionID: sess.ID, Role: schema.RoleUser, TimeCreated: 1004,
			Parts: []schema.Part{
				{ID: "r1", Type: schema.PartToolResult, CallID: "c-plan", Tool: "bash", Output: "[permission denied]: plan mode denies mutating tools", IsError: true},
				{ID: "r2", Type: schema.PartToolResult, CallID: "c-perm", Tool: "write", Output: "[permission denied]: matched deny rule: write(*)", IsError: true},
				{ID: "r3", Type: schema.PartToolResult, CallID: "c-hook", Tool: "bash", Output: "[PreToolUse Hook Blocked]: blocked by policy", IsError: true},
				{ID: "r4", Type: schema.PartToolResult, CallID: "c-loop-1", Tool: "read", Output: `GetFileAttributesEx C:\tmp\123\foo.go: The system cannot find the file specified`, IsError: true},
				{ID: "r5", Type: schema.PartToolResult, CallID: "c-loop-2", Tool: "read", Output: `GetFileAttributesEx C:\tmp\456\bar.go: The system cannot find the file specified`, IsError: true},
				{ID: "r6", Type: schema.PartToolResult, CallID: "c-loop-3", Tool: "read", Output: `GetFileAttributesEx C:\tmp\789\baz.go: The system cannot find the file specified`, IsError: true},
				{ID: "r7", Type: schema.PartText, Text: "[Stop Hook Feedback]: fix failing tests"},
			},
		},
	}

	sigs := AnalyzeSession(sess, msgs)
	seen := map[FailureClass]int{}
	for _, s := range sigs {
		seen[s.Class]++
		if s.ModelFamily != "openrouter" {
			t.Fatalf("expected ModelFamily=openrouter, got %q", s.ModelFamily)
		}
	}

	for _, want := range []FailureClass{
		FailurePlanModeDenial,
		FailurePermissionDenial,
		FailureInvalidToolArgs,
		FailureHookBlock,
		FailureToolError,
		FailureToolLoop,
		FailureFinishError,
	} {
		if seen[want] == 0 {
			t.Fatalf("expected at least 1 signal for %q, got counts=%v", want, seen)
		}
	}
}

func TestHarvestStoreClusteringIdempotencyAndStatusLifecycle(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.Open(paths.DefaultDBPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Seed two sessions across two projects failing with the same normalized error on different file paths.
	proj1 := filepath.Join(dataDir, "p1")
	proj2 := filepath.Join(dataDir, "p2")
	for _, tc := range []struct {
		sid, proj, path string
		ts              int64
	}{
		{"sess-a", proj1, `C:\Users\alice\proj\main.go`, 1000},
		{"sess-b", proj2, `C:\Users\bob\other\app.go`, 2000},
	} {
		if _, err := st.CreateSession(&schema.Session{
			ID: tc.sid, ProjectDir: tc.proj, Model: "gemini/gemini-3.8-flash",
			PermissionMode: "default", TimeCreated: tc.ts, TimeUpdated: tc.ts,
		}); err != nil {
			t.Fatal(err)
		}
		_ = st.AppendMessage(&schema.Message{
			ID: tc.sid + "-u1", SessionID: tc.sid, Role: schema.RoleUser, TimeCreated: tc.ts + 1,
			Parts: []schema.Part{{ID: tc.sid + "-p1", Type: schema.PartText, Text: "read config"}},
		})
		_ = st.AppendMessage(&schema.Message{
			ID: tc.sid + "-u2", SessionID: tc.sid, Role: schema.RoleUser, TimeCreated: tc.ts + 2,
			Parts: []schema.Part{{
				ID: tc.sid + "-p2", Type: schema.PartToolResult, CallID: "c1", Tool: "read",
				Output: "open " + tc.path + ": The system cannot find the file specified", IsError: true,
			}},
		})
	}

	ledgerPath := paths.SimLedgerPath(dataDir)
	ledger, err := OpenLedger(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}

	rep1, err := HarvestStore(st, ledger, HarvestOptions{AllProjects: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep1.SessionsScanned != 2 || rep1.SignalsFound != 2 {
		t.Fatalf("unexpected harvest counts: %+v", rep1)
	}
	if rep1.EntriesCreated != 1 || rep1.TotalLedgerEntries != 1 {
		t.Fatalf("expected different paths to cluster into 1 SIM entry, got %+v", rep1)
	}
	entries := ledger.Entries(FilterOptions{})
	if len(entries) != 1 || entries[0].Occurrences != 2 || len(entries[0].SessionIDs) != 2 {
		t.Fatalf("unexpected clustered SIM entry: %+v", entries)
	}
	if !strings.Contains(entries[0].Signature, "<path>") {
		t.Fatalf("expected path normalization in signature, got %q", entries[0].Signature)
	}

	// Legacy sessions where PartToolResult omits Tool should still resolve Tool via CallID
	// and normalize durations (e.g. 1m0s vs 2m0s) into the same cluster.
	legacy := &schema.Session{ID: "s-legacy", Model: "gemini/gemini-3.8-flash", TimeUpdated: 5000}
	legacyMsgs := []schema.Message{
		{
			ID: "la1", SessionID: legacy.ID, Role: schema.RoleAssistant, TimeCreated: 5001,
			Parts: []schema.Part{
				{ID: "lp1", Type: schema.PartToolCall, CallID: "call-1", Tool: "bash", Args: map[string]any{"command": "sleep 999"}},
				{ID: "lp2", Type: schema.PartToolCall, CallID: "call-2", Tool: "bash", Args: map[string]any{"command": "sleep 888"}},
			},
		},
		{
			ID: "lu1", SessionID: legacy.ID, Role: schema.RoleUser, TimeCreated: 5002,
			Parts: []schema.Part{
				{ID: "lr1", Type: schema.PartToolResult, CallID: "call-1", Output: "[timed out after 1m0s; process group killed]", IsError: true},
				{ID: "lr2", Type: schema.PartToolResult, CallID: "call-2", Output: "[timed out after 2m0s; process group killed]", IsError: true},
			},
		},
	}
	lsigs := AnalyzeSession(legacy, legacyMsgs)
	if len(lsigs) != 2 || lsigs[0].Tool != "bash" || lsigs[0].Signature != lsigs[1].Signature || !strings.Contains(lsigs[0].Signature, "<dur>") {
		t.Fatalf("expected legacy CallID->Tool lookup + <dur> normalization, got %+v", lsigs)
	}

	// Multi-line bash output ending in timeout marker clusters identically to bare timeout,
	// and legacy permission error classifies as permission_denial.
	multilineTimeout := normalizeSignature("1.1G /tmp/foo\n24M /tmp/bar\n[timed out after 2m0s; process group killed]")
	bareTimeout := normalizeSignature("[timed out after 1m0s; process group killed]")
	if multilineTimeout != bareTimeout || multilineTimeout != "[timed out after <dur>; process group killed]" {
		t.Fatalf("multiline timeout mismatch: multi=%q bare=%q", multilineTimeout, bareTimeout)
	}
	if cls, _ := classifyToolResultError("Error: permission denied for tool 'bash'"); cls != FailurePermissionDenial {
		t.Fatalf("expected legacy permission denied class, got %q", cls)
	}

	// Second harvest on unchanged DB must be 100% idempotent.
	reopened, err := OpenLedger(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	rep2, err := HarvestStore(st, reopened, HarvestOptions{AllProjects: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep2.EntriesCreated != 0 || rep2.EntriesUpdated != 0 {
		t.Fatalf("expected idempotent 2nd harvest, got created=%d updated=%d", rep2.EntriesCreated, rep2.EntriesUpdated)
	}
	if got := reopened.Entries(FilterOptions{})[0].Occurrences; got != 2 {
		t.Fatalf("expected occurrences to remain 2 after re-harvest, got %d", got)
	}

	// Adding a 3rd matching session updates the existing cluster cleanly.
	if _, err := st.CreateSession(&schema.Session{
		ID: "sess-c", ProjectDir: proj1, Model: "gemini/gemini-3.8-flash",
		HarnessVersion: "hrn_deadbeef0001",
		TimeCreated:    3000, TimeUpdated: 3000,
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.AppendMessage(&schema.Message{
		ID: "sess-c-u1", SessionID: "sess-c", Role: schema.RoleUser, TimeCreated: 3001,
		Parts: []schema.Part{{ID: "sess-c-p1", Type: schema.PartToolResult, CallID: "c1", Tool: "read", Output: `open D:\x\y.go: The system cannot find the file specified`, IsError: true}},
	})
	rep3, err := HarvestStore(st, reopened, HarvestOptions{AllProjects: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep3.EntriesUpdated != 1 || reopened.Entries(FilterOptions{})[0].Occurrences != 3 {
		t.Fatalf("expected 3rd session to update cluster to occurrences=3, got rep=%+v", rep3)
	}

	// Prefix lookup + SetStatus + Save persistence.
	id := entries[0].ID
	updated, err := reopened.SetStatus(id[:8], StatusVerified)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != StatusVerified {
		t.Fatalf("expected verified status, got %q", updated.Status)
	}
	if err := reopened.Save(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := OpenLedger(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	found, err := reloaded.Find(id)
	if err != nil || found.Status != StatusVerified || found.Occurrences != 3 {
		t.Fatalf("expected persisted verified entry after reload, got %+v err=%v", found, err)
	}
	if found.HarnessVersion != "hrn_deadbeef0001" || len(found.HarnessVersionsSeen) == 0 || found.HarnessVersionsSeen[0] != "hrn_deadbeef0001" {
		t.Fatalf("expected harness version hrn_deadbeef0001 persisted on SIM entry, got ver=%q seen=%v", found.HarnessVersion, found.HarnessVersionsSeen)
	}
}
