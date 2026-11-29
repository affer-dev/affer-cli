package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/store"
)

func TestCodexServerTurnsItemsQueueArchiveAndForkEndpoints(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := nowMs()
	sid := store.NewUUIDv7()
	if _, err := st.CreateSession(&schema.Session{
		ID: sid, Title: "Server Codex", ProjectDir: "/proj", TimeCreated: now, TimeUpdated: now,
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.BeginTurn(sid, "turn-1", "hi", "m", "p", "/proj")
	_ = st.AppendMessage(&schema.Message{
		ID: "m1", SessionID: sid, Role: schema.RoleUser, TimeCreated: now + 1,
		Parts: []schema.Part{{ID: "p1", Type: schema.PartText, Text: "hi"}},
	})
	_ = st.CompleteTurn(sid, "turn-1", "completed")

	foreignID := store.NewUUIDv7()
	_, _ = st.CreateSession(&schema.Session{
		ID: foreignID, Title: "Other", ProjectDir: "/other", TimeCreated: now, TimeUpdated: now,
	})

	s, tok := newTestServer(t, &fakeAgent{}, st, "/proj")

	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	// Turns & Items
	if r := do(http.MethodGet, "/sessions/"+sid+"/turns?limit=10", ""); r.Code != http.StatusOK {
		t.Fatalf("turns code=%d body=%s", r.Code, r.Body.String())
	} else {
		var tp schema.TurnPage
		_ = json.Unmarshal(r.Body.Bytes(), &tp)
		if tp.Total != 1 || tp.Turns[0].TurnID != "turn-1" {
			t.Fatalf("unexpected TurnPage: %+v", tp)
		}
	}
	if r := do(http.MethodGet, "/sessions/"+sid+"/items?turn_id=turn-1", ""); r.Code != http.StatusOK {
		t.Fatalf("items code=%d", r.Code)
	}

	// Foreign project blocked with 403
	if r := do(http.MethodGet, "/sessions/"+foreignID+"/turns", ""); r.Code != http.StatusForbidden {
		t.Fatalf("foreign turns want 403 got %d", r.Code)
	}

	// Queue POST -> GET -> DELETE
	if r := do(http.MethodPost, "/sessions/"+sid+"/queue", `{"prompt":"next task","mode":"followup"}`); r.Code != http.StatusCreated {
		t.Fatalf("POST queue code=%d body=%s", r.Code, r.Body.String())
	}
	if r := do(http.MethodGet, "/sessions/"+sid+"/queue", ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "next task") {
		t.Fatalf("GET queue code=%d body=%s", r.Code, r.Body.String())
	}
	if r := do(http.MethodDelete, "/sessions/"+sid+"/queue", ""); r.Code != http.StatusOK {
		t.Fatalf("DELETE queue code=%d", r.Code)
	}

	// Pin -> Archive -> Unarchive -> Fork
	if r := do(http.MethodPost, "/sessions/"+sid+"/pin", `{"pinned":true}`); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"isPinned":true`) {
		t.Fatalf("POST pin code=%d body=%s", r.Code, r.Body.String())
	}
	if r := do(http.MethodPost, "/sessions/"+sid+"/archive", ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"archived":true`) {
		t.Fatalf("POST archive code=%d body=%s", r.Code, r.Body.String())
	}
	if r := do(http.MethodGet, "/sessions?archived_only=1", ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), sid) {
		t.Fatalf("archived filter code=%d body=%s", r.Code, r.Body.String())
	}
	if r := do(http.MethodPost, "/sessions/"+sid+"/unarchive", ""); r.Code != http.StatusOK {
		t.Fatalf("POST unarchive code=%d", r.Code)
	}
	if r := do(http.MethodPost, "/sessions/"+sid+"/fork", `{"title":"API Fork"}`); r.Code != http.StatusCreated || !strings.Contains(r.Body.String(), "API Fork") {
		t.Fatalf("POST fork code=%d body=%s", r.Code, r.Body.String())
	}
}
