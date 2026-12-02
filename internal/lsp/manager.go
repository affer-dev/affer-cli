package lsp

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Manager holds multiple named LSP server connections.
type Manager struct {
	mu    sync.Mutex
	conns map[string]*Conn
	root  string
}

// NewManager creates an empty manager rooted at root.
func NewManager(root string) *Manager {
	return &Manager{conns: map[string]*Conn{}, root: root}
}

// StartAll connects every configured server concurrently.
func (m *Manager) StartAll(ctx context.Context, cfgs []ServerConfig) map[string]error {
	var wg sync.WaitGroup
	m.mu.Lock()
	if m.conns == nil {
		m.conns = map[string]*Conn{}
	}
	m.mu.Unlock()
	var errMu sync.Mutex
	errs := map[string]error{}
	for _, cfg := range cfgs {
		wg.Add(1)
		go func(cfg ServerConfig) {
			defer wg.Done()
			conn, err := StartWithRoot(ctx, cfg, m.root)
			if err != nil {
				errMu.Lock()
				errs[cfg.Name] = err
				errMu.Unlock()
				return
			}
			m.mu.Lock()
			m.conns[cfg.Name] = conn
			m.mu.Unlock()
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
		server       string
		path         string
		severity     int
		text         string
		line, column int
	}
	byPath := map[string][]entry{}
	var pending []string
	selectedPath := ""
	if path != "" {
		selectedPath = NormalizeToRel(m.root, path)
	}
	for _, name := range names {
		c := conns[name]
		diagnostics, statuses := c.diagnosticSnapshot()
		if path != "" {
			if _, ok := statuses[selectedPath]; !ok {
				pending = append(pending, fmt.Sprintf("<diagnostic_status server=\"%s\" path=\"%s\">No diagnostic recheck received for this file; its state is unknown.</diagnostic_status>\n", xmlEscape(name), xmlEscape(selectedPath)))
			}
		} else if len(statuses) == 0 {
			pending = append(pending, fmt.Sprintf("<diagnostic_status server=\"%s\">No diagnostic results received; project state is unknown.</diagnostic_status>\n", xmlEscape(name)))
		}
		var statusPaths []string
		for rel := range statuses {
			statusPaths = append(statusPaths, rel)
		}
		sort.Strings(statusPaths)
		for _, rel := range statusPaths {
			s := statuses[rel]
			if s.fresh || path != "" && rel != selectedPath {
				continue
			}
			message := fmt.Sprintf("Awaiting diagnostic recheck for document version %d; do not infer that the file is error-free.", s.version)
			if s.received {
				message = fmt.Sprintf("Unversioned diagnostics received for document version %d; freshness is unverified. Recheck before inferring that the file is error-free.", s.version)
			}
			pending = append(pending, fmt.Sprintf("<diagnostic_status server=\"%s\" path=\"%s\">%s</diagnostic_status>\n", xmlEscape(name), xmlEscape(rel), message))
		}
		for rel, diags := range diagnostics {
			for _, d := range diags {
				byPath[rel] = append(byPath[rel], entry{name, rel, d.Severity, d.Message, d.Range.Start.Line + 1, d.Range.Start.Character + 1})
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
	if len(conns) == 0 {
		pending = append(pending, "<diagnostic_status>No language servers are connected; diagnostic state is unknown.</diagnostic_status>\n")
	}
	for _, status := range pending {
		b.WriteString(status)
	}
	total := 0

	// Include actionable locations and messages for the requested file, or
	// every affected file when inspecting the whole project.
	fileTotal := 0
	selected := allPaths
	if path != "" {
		rel := NormalizeToRel(m.root, path)
		selected = []string{rel}
	}
	for _, rel := range selected {
		if entries, ok := byPath[rel]; ok {
			for _, e := range entries {
				fmt.Fprintf(&b, "<file_diagnostics>\n<path>%s</path>\n<line>%d</line>\n<column>%d</column>\n<severity>%s</severity>\n<text>%s</text>\n</file_diagnostics>\n",
					xmlEscape(e.path), e.line, e.column, severityName(e.severity), xmlEscape(e.text))
			}
			fileTotal = len(entries)
		}
	}

	b.WriteString("<project_diagnostics>\n")
	if len(allPaths) == 0 {
		if len(pending) > 0 {
			b.WriteString("(no verified current diagnostics available)\n")
		} else {
			b.WriteString("(no diagnostics)\n")
		}
	} else {
		for _, p := range allPaths {
			n := len(byPath[p])
			fmt.Fprintf(&b, "<file path=\"%s\" count=\"%d\"/>\n", xmlEscape(p), n)
		}
	}
	b.WriteString("</project_diagnostics>\n")
	if path == "" {
		total = 0
		for _, p := range allPaths {
			total += len(byPath[p])
		}
	} else {
		total = fileTotal
	}

	statusNote := ""
	if len(pending) > 0 {
		statusNote = "; recheck pending or unverified"
	}
	fmt.Fprintf(&b, "<diagnostic_summary>%d diagnostic(s)%s%s</diagnostic_summary>\n",
		total, diagScope(path), statusNote)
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
