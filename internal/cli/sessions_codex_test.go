package cli

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/store"
)

func runCLIForTest(t *testing.T, dataDir string, args ...string) (int, string, string) {
	t.Helper()
	var out, errB bytes.Buffer
	full := append([]string{"--data-dir", dataDir}, args...)
	c := New(IO{Stdout: &out, Stderr: &errB, Stdin: strings.NewReader("")}, full)
	code := c.Run()
	return code, out.String(), errB.String()
}

func TestCodexCLISubcommandsLifecycle(t *testing.T) {
	dataDir := t.TempDir()
	db := filepath.Join(dataDir, "state.db")
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UnixMilli()
	sid := store.NewUUIDv7()
	root := projectDir()
	if _, err := st.CreateSession(&schema.Session{
		ID:          sid,
		Title:       "Codex Feature",
		ProjectDir:  root,
		Model:       "gemini/gemini-2.5-flash",
		TimeCreated: now,
		TimeUpdated: now,
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.BeginTurn(sid, "t1", "first", "m", "p", root)
	_ = st.AppendMessage(&schema.Message{ID: "m1", SessionID: sid, Role: schema.RoleUser, TimeCreated: now + 1, Parts: []schema.Part{{ID: "p1", Type: schema.PartText, Text: "first"}}})
	_ = st.CompleteTurn(sid, "t1", "completed")
	_ = st.BeginTurn(sid, "t2", "second", "m", "p", root)
	_ = st.AppendMessage(&schema.Message{ID: "m2", SessionID: sid, Role: schema.RoleUser, TimeCreated: now + 2, Parts: []schema.Part{{ID: "p2", Type: schema.PartText, Text: "second"}}})
	_ = st.CompleteTurn(sid, "t2", "completed")
	st.Close()

	// archive + list excludes + --archived includes + unarchive
	if code, _, errS := runCLIForTest(t, dataDir, "archive", "Codex Feature"); code != ExitOK {
		t.Fatalf("archive code=%d err=%s", code, errS)
	}
	if code, out, _ := runCLIForTest(t, dataDir, "sessions", "list"); code != ExitOK || strings.Contains(out, sid) {
		t.Fatalf("archived leaked in sessions list: code=%d out=%s", code, out)
	}
	if code, out, _ := runCLIForTest(t, dataDir, "sessions", "list", "--archived"); code != ExitOK || !strings.Contains(out, sid) {
		t.Fatalf("--archived list missing session: code=%d out=%s", code, out)
	}
	if code, _, errS := runCLIForTest(t, dataDir, "unarchive", sid); code != ExitOK {
		t.Fatalf("unarchive code=%d err=%s", code, errS)
	}

	// fork --before-turn t2
	code, forkOut, errS := runCLIForTest(t, dataDir, "fork", "Codex Feature", "--before-turn", "t2", "--name", "Forked Before T2")
	if code != ExitOK {
		t.Fatalf("fork code=%d err=%s", code, errS)
	}
	forkID := strings.TrimSpace(forkOut)
	if forkID == "" || forkID == sid {
		t.Fatalf("unexpected forkID %q", forkID)
	}

	// sessions turns & items JSON
	if code, out, errS := runCLIForTest(t, dataDir, "sessions", "turns", sid, "--json"); code != ExitOK || !strings.Contains(out, `"turnID": "t2"`) {
		t.Fatalf("sessions turns failed code=%d out=%s err=%s", code, out, errS)
	}
	if code, out, errS := runCLIForTest(t, dataDir, "sessions", "items", forkID, "--json"); code != ExitOK || !strings.Contains(out, "first") || strings.Contains(out, "second") {
		t.Fatalf("sessions items on fork failed code=%d out=%s err=%s", code, out, errS)
	}

	// queue add/list/clear
	if code, qOut, errS := runCLIForTest(t, dataDir, "queue", "--thread", "Codex Feature", "--message", "queued follow up"); code != ExitOK || strings.TrimSpace(qOut) == "" {
		t.Fatalf("queue add failed code=%d out=%s err=%s", code, qOut, errS)
	}
	if code, listOut, _ := runCLIForTest(t, dataDir, "queue", "--thread", sid, "--list", "--json"); code != ExitOK || !strings.Contains(listOut, "queued follow up") {
		t.Fatalf("queue list failed code=%d out=%s", code, listOut)
	}
	if code, _, errS := runCLIForTest(t, dataDir, "queue", "--thread", sid, "--clear"); code != ExitOK {
		t.Fatalf("queue clear failed code=%d err=%s", code, errS)
	}

	// Verify parseRunFlags supports Codex flags (--ephemeral, --last, --name, --all).
	rf, code := parseRunFlagsWithDiscard([]string{"--ephemeral", "--last", "--all", "--name", "Quick Run", "hello"})
	if code != -1 || !rf.Ephemeral || !rf.Last || !rf.AllProjects || rf.Name != "Quick Run" || rf.Prompt != "hello" {
		t.Fatalf("parseRunFlags Codex flags mismatch: code=%d rf=%+v", code, rf)
	}

	// migrate-rollouts dry-run reports 0 candidates for paginated sessions, and converts legacy sessions when --apply is passed.
	st, err = store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.DeleteSession(forkID)
	st.Close()

	rawDB, err := sql.Open("sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec(
		`INSERT INTO sessions(id, title, project_dir, time_created, time_updated, history_mode, rollout_path)
		 VALUES('legacy_cli_1', 'Legacy CLI', ?, 100, 200, 'legacy', '')`,
		root,
	); err != nil {
		t.Fatal(err)
	}
	rawDB.Close()

	if code, mOut, errS := runCLIForTest(t, dataDir, "migrate-rollouts", "--json"); code != ExitOK {
		t.Fatalf("migrate-rollouts dry-run code=%d err=%s", code, errS)
	} else {
		var rep schema.MigrationReport
		_ = json.Unmarshal([]byte(mOut), &rep)
		if rep.Applied || rep.Candidates != 1 {
			t.Fatalf("unexpected migrate dry-run report: %+v", rep)
		}
	}
	if code, mOut, errS := runCLIForTest(t, dataDir, "migrate-rollouts", "--apply", "--json"); code != ExitOK {
		t.Fatalf("migrate-rollouts apply code=%d err=%s", code, errS)
	} else {
		var rep schema.MigrationReport
		_ = json.Unmarshal([]byte(mOut), &rep)
		if !rep.Applied || rep.Migrated != 1 {
			t.Fatalf("unexpected migrate apply report: %+v", rep)
		}
	}

	// sessions revert
	if code, _, errS := runCLIForTest(t, dataDir, "sessions", "revert", sid, "--before-turn", "t2"); code != ExitOK {
		t.Fatalf("revert failed code=%d err=%s", code, errS)
	}

	// backfill after deleting DB keeps rollout history
	_ = os.Remove(db)
	if code, bOut, errS := runCLIForTest(t, dataDir, "sessions", "backfill", "--json"); code != ExitOK || !strings.Contains(bOut, sid) {
		t.Fatalf("backfill failed code=%d out=%s err=%s", code, bOut, errS)
	}

	// top-level delete requires --force then removes session
	if code, _, _ := runCLIForTest(t, dataDir, "delete", sid); code == ExitOK {
		t.Fatalf("expected delete without --force to fail")
	}
	if code, _, errS := runCLIForTest(t, dataDir, "delete", sid, "--force"); code != ExitOK {
		t.Fatalf("delete --force failed code=%d err=%s", code, errS)
	}
}
