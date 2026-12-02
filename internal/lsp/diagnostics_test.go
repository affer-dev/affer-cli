package lsp

import (
	"encoding/json"
	"encoding/xml"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type diagnosticSink struct{}

func (diagnosticSink) Write(p []byte) (int, error) { return len(p), nil }
func (diagnosticSink) Close() error                { return nil }

func TestDiagnosticsRequireCurrentVersionAfterEdit(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a&b.go")
	uri := PathToURI(path)
	c := &Conn{cfg: ServerConfig{Name: "test"}, root: root, stdin: diagnosticSink{},
		openedUris: map[string]bool{}, docVersions: map[string]int{}, diagByID: map[string]map[string][]Diagnostic{}}
	m := NewManager(root)
	m.conns["test"] = c
	store := func(version int, diags []Diagnostic) {
		params := map[string]any{"uri": uri, "diagnostics": diags}
		if version > 0 {
			params["version"] = version
		}
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		c.storeDiagnostics(raw)
	}
	if err := c.DidOpen(uri, "go", "package p"); err != nil {
		t.Fatal(err)
	}
	store(1, nil)
	if got := m.GetDiagnostics(path); strings.Contains(got, "recheck pending") {
		t.Fatalf("current version should be verified: %s", got)
	}
	if err := c.DidChange(uri, "broken"); err != nil {
		t.Fatal(err)
	}
	for _, version := range []int{1, 0} {
		store(version, nil)
		got := m.GetDiagnostics(path)
		if !strings.Contains(got, "recheck pending or unverified") || strings.Contains(got, "(no diagnostics)") {
			t.Fatalf("version %d falsely looked clean: %s", version, got)
		}
	}
	store(2, []Diagnostic{{Range: DiagnosticRange{Start: Position{Line: 4, Character: 2}}, Severity: 1, Message: "bad <token> & value"}})
	got := m.GetDiagnostics("")
	for _, want := range []string{"<path>a&amp;b.go</path>", "<line>5</line>", "<column>3</column>", "<severity>error</severity>", "bad &lt;token&gt; &amp; value"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	var parsed any
	if err := xml.Unmarshal([]byte("<root>"+got+"</root>"), &parsed); err != nil {
		t.Fatalf("invalid diagnostic XML: %v", err)
	}
	store(1, nil)
	if len(c.GetDiagnostics(path)) != 1 {
		t.Fatal("stale empty report erased current diagnostics")
	}
	store(2, nil)
	if got := m.GetDiagnostics(path); strings.Contains(got, "recheck pending") || !strings.Contains(got, "<diagnostic_summary>0 diagnostic(s)</diagnostic_summary>") {
		t.Fatalf("current empty report should complete the recheck: %s", got)
	}
}

func TestDiagnosticsWithoutResultsAreUnknown(t *testing.T) {
	if got := NewManager(t.TempDir()).GetDiagnostics(""); !strings.Contains(got, "unknown") || strings.Contains(got, "(no diagnostics)") {
		t.Fatalf("unavailable LSP looked clean: %s", got)
	}
}

type blockedDiagnosticSink struct {
	started, release chan struct{}
	once             sync.Once
}

func (s *blockedDiagnosticSink) Write(p []byte) (int, error) {
	s.once.Do(func() { close(s.started); <-s.release })
	return len(p), nil
}
func (*blockedDiagnosticSink) Close() error { return nil }

func TestDiagnosticPublicationDoesNotBlockBehindDocumentWrite(t *testing.T) {
	uri := PathToURI(filepath.Join(t.TempDir(), "file.go"))
	c := &Conn{cfg: ServerConfig{Name: "test"}, stdin: diagnosticSink{}, openedUris: map[string]bool{}, docVersions: map[string]int{}, diagByID: map[string]map[string][]Diagnostic{}}
	if err := c.DidOpen(uri, "go", "old"); err != nil {
		t.Fatal(err)
	}
	sink := &blockedDiagnosticSink{started: make(chan struct{}), release: make(chan struct{})}
	c.stdin = sink
	released := false
	defer func() {
		if !released {
			close(sink.release)
		}
	}()
	changed := make(chan error, 1)
	go func() { changed <- c.DidChange(uri, "new") }()
	select {
	case <-sink.started:
	case <-time.After(time.Second):
		t.Fatal("didChange did not reach the writer")
	}
	published := make(chan struct{})
	go func() {
		raw, _ := json.Marshal(map[string]any{"uri": uri, "version": 1, "diagnostics": []Diagnostic{}})
		c.storeDiagnostics(raw)
		close(published)
	}()
	select {
	case <-published:
	case <-time.After(time.Second):
		t.Error("diagnostic reader deadlocked behind a blocked document write")
	}
	close(sink.release)
	released = true
	select {
	case err := <-changed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("document write failed to resume")
	}
}
