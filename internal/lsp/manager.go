package lsp

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Manager holds multiple named LSP server connections.
type Manager struct {
	mu    sync.Mutex
	conns map[string]*Conn
	diags map[string]map[string][]Diagnostic // serverName -> relPath -> diagnostics
	root  string
}

// NewManager creates an empty manager rooted at root.
func NewManager(root string) *Manager {
	return &Manager{conns: map[string]*Conn{}, root: root}
}

// StartAll connects every configured server concurrently.
func (m *Manager) StartAll(ctx context.Context, cfgs []ServerConfig) map[string]error {
	var wg sync.WaitGroup
	var mu sync.Mutex
	if m.conns == nil {
		m.conns = map[string]*Conn{}
	}
	if m.diags == nil {
		m.diags = map[string]map[string][]Diagnostic{}
	}
	errs := map[string]error{}
	for _, cfg := range cfgs {
		wg.Add(1)
		go func(cfg ServerConfig) {
			defer wg.Done()
			conn, err := StartWithRoot(ctx, cfg, m.root)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[cfg.Name] = err
			} else {
				m.conns[cfg.Name] = conn
			}
		}(cfg)
	}
	wg.Wait()
	return errs
}

// Conn returns the named connection, or nil.
func (m *Manager) Conn(name string) *Conn {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.conns[name]
}

// Conns returns all live connections.
func (m *Manager) Conns() map[string]*Conn {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]*Conn, len(m.conns))
	for k, v := range m.conns {
		out[k] = v
	}
	return out
}

// DidOpenAll broadcasts didOpen to every server.
func (m *Manager) DidOpenAll(uri, languageID, text string) {
	for _, c := range m.Conns() {
		_ = c.DidOpen(uri, languageID, text)
	}
}

// DidChangeAll broadcasts didChange to every server.
func (m *Manager) DidChangeAll(uri, newText string) {
	for _, c := range m.Conns() {
		_ = c.DidChange(uri, newText)
	}
}

// DidSaveAll broadcasts didSave to every server.
func (m *Manager) DidSaveAll(uri string) {
	for _, c := range m.Conns() {
		_ = c.DidSave(uri)
	}
}

// Close shuts down every connection.
func (m *Manager) Close() map[string]error {
	errs := map[string]error{}
	for name, c := range m.Conns() {
		if err := c.Close(); err != nil {
			errs[name] = err
		}
	}
	m.mu.Lock()
	m.conns = map[string]*Conn{}
	m.mu.Unlock()
	return errs
}

// GetDiagnostics returns an XML blob of diagnostics for path ("" for the
// whole project): <file_diagnostics> entries (path, severity, text), a
// <project_diagnostics> section listing all files with diagnostics, and a
// <diagnostic_summary> count line.
func (m *Manager) GetDiagnostics(path string) string {
	conns := m.Conns()
	names := make([]string, 0, len(conns))
	for name := range conns {
		names = append(names, name)
	}
	sort.Strings(names)

	type entry struct {
		server   string
		path     string
		severity int
		text     string
	}
	byPath := map[string][]entry{}
	for _, name := range names {
		c := conns[name]
		for rel, diags := range c.AllDiagnostics() {
			for _, d := range diags {
				byPath[rel] = append(byPath[rel], entry{name, rel, d.Severity, d.Message})
			}
		}
	}

	// Paths with diagnostics, sorted.
	allPaths := make([]string, 0, len(byPath))
	for p := range byPath {
		allPaths = append(allPaths, p)
	}
	sort.Strings(allPaths)

	var b strings.Builder
	total := 0

	// file_diagnostics for the requested path (if any)
	if path != "" {
		rel := NormalizeToRel(m.root, path)
		if entries, ok := byPath[rel]; ok {
			for _, e := range entries {
				fmt.Fprintf(&b, "<file_diagnostics>\n<path>%s</path>\n<severity>%s</severity>\n<text>%s</text>\n</file_diagnostics>\n",
					e.path, severityName(e.severity), xmlEscape(e.text))
			}
			total += len(entries)
		}
	}

	b.WriteString("<project_diagnostics>\n")
	if len(allPaths) == 0 {
		b.WriteString("(no diagnostics)\n")
	} else {
		for _, p := range allPaths {
			n := len(byPath[p])
			fmt.Fprintf(&b, "<file path=%q count=\"%d\"/>\n", p, n)
		}
	}
	b.WriteString("</project_diagnostics>\n")
	total = 0
	for _, p := range allPaths {
		total += len(byPath[p])
	}

	fmt.Fprintf(&b, "<diagnostic_summary>%d diagnostic(s)%s</diagnostic_summary>\n",
		total, diagScope(path))
	return b.String()
}

func diagScope(path string) string {
	if path == "" {
		return " across the project"
	}
	return ""
}

func severityName(s int) string {
	switch s {
	case 1:
		return "error"
	case 2:
		return "warning"
	case 3:
		return "information"
	case 4:
		return "hint"
	default:
		return "unknown"
	}
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

// relFor returns the relative path of an absolute path under root.
func relFor(root, path string) string {
	if root == "" {
		return path
	}
	if rel, err := filepath.Rel(root, path); err == nil {
		return rel
	}
	return path
}
