// Package lsp implements affer's Language Server Protocol client.
//
// It speaks Content-Length framed JSON-RPC 2.0 over stdio, tracks open
// documents per connection, stores diagnostics keyed by (server, relPath)
// so multiple servers never overwrite each other, and manages a set of
// named server connections.
package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/affer-dev/affer/internal/procenv"
)

// ServerConfig describes one LSP server.
type ServerConfig struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// Diagnostic is one published diagnostic.
type Diagnostic struct {
	Range    DiagnosticRange `json:"range"`
	Severity int             `json:"severity"`
	Message  string          `json:"message"`
}

type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}
type DiagnosticRange struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// Conn is one live LSP server connection.
type Conn struct {
	cfg ServerConfig

	pending map[int64]chan rpcResult
	pendMu  sync.Mutex
	seq     int64
	seqMu   sync.Mutex
	writeMu sync.Mutex

	stdin  io.WriteCloser
	stdout *bufio.Reader
	cmd    *exec.Cmd

	docMu       sync.Mutex
	docWriteMu  sync.Mutex
	openedUris  map[string]bool
	docVersions map[string]int

	diagMu     sync.Mutex
	diagByID   map[string]map[string][]Diagnostic // serverName -> relPath -> diags
	diagStatus map[string]diagnosticStatus

	root   string
	rootMu sync.Mutex

	closed   bool
	closedCh chan struct{}
}

type diagnosticStatus struct {
	version  int
	received bool
	fresh    bool
}

type rpcResult struct {
	result  json.RawMessage
	err     *RPCError
	connErr error
}

// RPCError is a JSON-RPC error response.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message) }

var _ error = (*RPCError)(nil)

// Start spawns the server process and performs the initialize handshake.
func Start(ctx context.Context, cfg ServerConfig) (*Conn, error) {
	return StartWithRoot(ctx, cfg, "")
}

// StartWithRoot is Start with an explicit project root for URI normalization.
func StartWithRoot(ctx context.Context, cfg ServerConfig, root string) (*Conn, error) {
	if cfg.Command == "" {
		return nil, fmt.Errorf("lsp server %q: empty command", cfg.Name)
	}
	c := &Conn{
		cfg:         cfg,
		pending:     map[int64]chan rpcResult{},
		openedUris:  map[string]bool{},
		docVersions: map[string]int{},
		diagByID:    map[string]map[string][]Diagnostic{},
		root:        root,
		closedCh:    make(chan struct{}),
	}
	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Env = procenv.Filtered(os.Environ())
	for k, v := range cfg.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("lsp server %q: %w", cfg.Name, err)
	}
	c.cmd = cmd
	c.stdin = stdin
	c.stdout = bufio.NewReaderSize(stdout, 1024*1024)
	// Background stderr drainer: keep the pipe from filling and blocking the server.
	if stderr != nil {
		go func() {
			buf := make([]byte, 4096)
			for {
				if _, err := stderr.Read(buf); err != nil {
					return
				}
			}
		}()
	}
	go c.readLoop()
	if _, err := c.rpc(ctx, "initialize", map[string]any{
		"processId": os.Getpid(),
		"rootUri":   PathToURI(root),
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"publishDiagnostics": map[string]any{"relatedInformation": false, "versionSupport": true},
			},
		},
	}); err != nil {
		c.Close()
		return nil, fmt.Errorf("lsp initialize %q: %w", cfg.Name, err)
	}
	// initialized notification (per LSP spec, after receiving initialize result)
	_ = c.notify("initialized", map[string]any{})
	return c, nil
}

// readLoop reads Content-Length framed messages until EOF.
func (c *Conn) readLoop() {
	for {
		body, err := readFrame(c.stdout)
		if err != nil {
			c.failPending(err)
			return
		}
		c.dispatch(body)
	}
}

const lspMaxFrameBytes = 32 << 20 // 32 MB

// readFrame reads one Content-Length framed message, byte-exact.
func readFrame(r *bufio.Reader) ([]byte, error) {
	contentLength := -1
	for headerCount := 0; headerCount < 64; headerCount++ {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break // end of headers
		}
		if i := strings.Index(line, ":"); i >= 0 {
			name := strings.ToLower(strings.TrimSpace(line[:i]))
			val := strings.TrimSpace(line[i+1:])
			if name == "content-length" {
				n, convErr := strconv.Atoi(val)
				if convErr != nil || n < 0 || n > lspMaxFrameBytes {
					return nil, fmt.Errorf("lsp: invalid Content-Length %q", val)
				}
				contentLength = n
			}
		}
	}
	if contentLength < 0 {
		return nil, fmt.Errorf("lsp: missing Content-Length header")
	}
	body := make([]byte, contentLength)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

func (c *Conn) dispatch(body []byte) {
	var msg struct {
		ID     *int64          `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  *RPCError       `json:"error"`
	}
	if json.Unmarshal(body, &msg) != nil {
		return
	}
	if msg.Method != "" {
		if msg.Method == "textDocument/publishDiagnostics" {
			c.storeDiagnostics(msg.Params)
			return
		}
		// Server-to-client request: respond cleanly instead of colliding with c.pending IDs.
		if msg.ID != nil {
			reply, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": nil})
			_ = c.writeFrame(reply)
		}
		return
	}
	if msg.ID == nil {
		return
	}
	c.pendMu.Lock()
	ch, ok := c.pending[*msg.ID]
	delete(c.pending, *msg.ID)
	c.pendMu.Unlock()
	if ok {
		ch <- rpcResult{result: msg.Result, err: msg.Error}
	}
}

func (c *Conn) storeDiagnostics(params json.RawMessage) {
	var pd struct {
		URI         string       `json:"uri"`
		Version     *int         `json:"version"`
		Diagnostics []Diagnostic `json:"diagnostics"`
	}
	if json.Unmarshal(params, &pd) != nil {
		return
	}
	c.docMu.Lock()
	defer c.docMu.Unlock()
	current := c.docVersions[pd.URI]
	if pd.Version != nil && *pd.Version != current && current > 0 {
		return
	}
	path := URIToPath(pd.URI)
	rel := c.relPath(path)
	c.diagMu.Lock()
	defer c.diagMu.Unlock()
	if c.diagStatus == nil {
		c.diagStatus = map[string]diagnosticStatus{}
	}
	// Unversioned publications after an edit may have been queued for the
	// previous text. Surface them as unverified rather than asserting clean.
	c.diagStatus[rel] = diagnosticStatus{version: current, received: true, fresh: pd.Version != nil || current == 0}
	byID := c.diagByID[c.cfg.Name]
	if byID == nil {
		byID = map[string][]Diagnostic{}
		c.diagByID[c.cfg.Name] = byID
	}
	diags := make([]Diagnostic, 0, len(pd.Diagnostics))
	for _, d := range pd.Diagnostics {
		diags = append(diags, d)
	}
	byID[rel] = diags
}

func (c *Conn) relPath(path string) string {
	c.rootMu.Lock()
	root := c.root
	c.rootMu.Unlock()
	if root != "" {
		if rel, err := relUnderRoot(root, path); err == nil && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(path)
}

func relUnderRoot(root, path string) (string, error) {
	cr := filepath.ToSlash(filepath.Clean(root))
	cp := filepath.ToSlash(filepath.Clean(path))
	if runtime.GOOS == "windows" {
		if len(cr) >= 2 && cr[1] == ':' && len(cp) >= 2 && cp[1] == ':' && strings.EqualFold(cr[:2], cp[:2]) {
			cp = strings.ToUpper(cp[:2]) + cp[2:]
			cr = strings.ToUpper(cr[:2]) + cr[2:]
		}
	}
	return filepath.Rel(filepath.FromSlash(cr), filepath.FromSlash(cp))
}

// SetRoot updates the project root used for relative path normalization.
func (c *Conn) SetRoot(root string) {
	c.rootMu.Lock()
	c.root = root
	c.rootMu.Unlock()
}

func (c *Conn) failPending(err error) {
	c.pendMu.Lock()
	for id, ch := range c.pending {
		ch <- rpcResult{connErr: err}
		delete(c.pending, id)
	}
	c.pendMu.Unlock()
}

func (c *Conn) nextID() int64 {
	c.seqMu.Lock()
	defer c.seqMu.Unlock()
	c.seq++
	return c.seq
}

func (c *Conn) rpc(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID()
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	body, _ := json.Marshal(req)
	ch := make(chan rpcResult, 1)
	c.pendMu.Lock()
	if c.closed {
		c.pendMu.Unlock()
		return nil, fmt.Errorf("connection closed")
	}
	c.pending[id] = ch
	c.pendMu.Unlock()
	if err := c.writeFrame(body); err != nil {
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return nil, err
	}
	select {
	case r := <-ch:
		if r.connErr != nil {
			return nil, r.connErr
		}
		if r.err != nil {
			return nil, r.err
		}
		return r.result, nil
	case <-ctx.Done():
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return nil, ctx.Err()
	}
}

// writeFrame writes one Content-Length framed message, binary-safe.
func (c *Conn) writeFrame(body []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body))
	if _, err := c.stdin.Write([]byte(header)); err != nil {
		return err
	}
	_, err := c.stdin.Write(body)
	return err
}

func (c *Conn) notify(method string, params any) error {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	return c.writeFrame(body)
}

// languageIDs maps file extension -> LSP languageId.
var languageIDs = map[string]string{
	".ts":   "typescript",
	".tsx":  "typescriptreact",
	".js":   "javascript",
	".jsx":  "javascriptreact",
	".go":   "go",
	".py":   "python",
	".rs":   "rust",
	".json": "json",
	".md":   "markdown",
	".sh":   "shellscript",
	".c":    "c",
	".cpp":  "cpp",
	".java": "java",
	".yaml": "yaml",
	".yml":  "yaml",
}

// LanguageID returns the LSP languageId for a file path/URI; unknown
// extensions map to "plaintext".
func LanguageID(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	if id, ok := languageIDs[ext]; ok {
		return id
	}
	return "plaintext"
}

// DidOpen sends textDocument/didOpen with version 1, only on first touch.
// If languageID is empty it is inferred from the URI's extension.
func (c *Conn) DidOpen(uri, languageID, text string) error {
	c.docWriteMu.Lock()
	defer c.docWriteMu.Unlock()
	c.docMu.Lock()
	if c.openedUris[uri] {
		c.docMu.Unlock()
		return nil // already open; didOpen must be sent only once
	}
	c.openedUris[uri] = true
	c.docVersions[uri] = 1
	c.invalidateDiagnostics(uri, 1)
	c.docMu.Unlock()
	if languageID == "" {
		languageID = LanguageID(URIToPath(uri))
	}
	return c.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        uri,
			"languageId": languageID,
			"version":    1,
			"text":       text,
		},
	})
}

// DidChange sends textDocument/didChange with the full text and the next
// version, only if the document was previously opened.
func (c *Conn) DidChange(uri, newText string) error {
	c.docWriteMu.Lock()
	defer c.docWriteMu.Unlock()
	c.docMu.Lock()
	if !c.openedUris[uri] {
		c.docMu.Unlock()
		return nil // never opened; didChange is invalid
	}
	c.docVersions[uri]++
	version := c.docVersions[uri]
	c.invalidateDiagnostics(uri, version)
	c.docMu.Unlock()
	return c.notify("textDocument/didChange", map[string]any{
		"textDocument": map[string]any{"uri": uri, "version": version},
		"contentChanges": []map[string]any{
			{"text": newText},
		},
	})
}

// invalidateDiagnostics is called with docMu held, so an old publication
// cannot race a didChange and become the new document's clean result.
func (c *Conn) invalidateDiagnostics(uri string, version int) {
	rel := c.relPath(URIToPath(uri))
	c.diagMu.Lock()
	defer c.diagMu.Unlock()
	if c.diagStatus == nil {
		c.diagStatus = map[string]diagnosticStatus{}
	}
	c.diagStatus[rel] = diagnosticStatus{version: version}
	for _, byPath := range c.diagByID {
		delete(byPath, rel)
	}
}

// DidSave sends textDocument/didSave for an opened document.
func (c *Conn) DidSave(uri string) error {
	c.docWriteMu.Lock()
	defer c.docWriteMu.Unlock()
	c.docMu.Lock()
	open := c.openedUris[uri]
	c.docMu.Unlock()
	if !open {
		return nil
	}
	return c.notify("textDocument/didSave", map[string]any{
		"textDocument": map[string]any{"uri": uri},
	})
}

// GetDiagnostics returns diagnostics for path (absolute or relative to the
// connection root) merged across all servers.
func (c *Conn) GetDiagnostics(path string) []Diagnostic {
	rel := c.relPath(path)
	c.diagMu.Lock()
	defer c.diagMu.Unlock()
	merged := []Diagnostic{}
	for _, byID := range c.diagByID {
		merged = append(merged, byID[rel]...)
	}
	return merged
}

// AllDiagnostics returns diagnostics grouped by relative path, merged across
// servers for this connection.
func (c *Conn) AllDiagnostics() map[string][]Diagnostic {
	diags, _ := c.diagnosticSnapshot()
	return diags
}

func (c *Conn) diagnosticSnapshot() (map[string][]Diagnostic, map[string]diagnosticStatus) {
	c.diagMu.Lock()
	defer c.diagMu.Unlock()
	out := map[string][]Diagnostic{}
	for _, byID := range c.diagByID {
		for rel, diags := range byID {
			out[rel] = append(out[rel], diags...)
		}
	}
	status := make(map[string]diagnosticStatus, len(c.diagStatus))
	for path, s := range c.diagStatus {
		status[path] = s
	}
	return out, status
}

// Close performs the LSP shutdown/exit handshake, rejects all pending
// requests, clears open-document state, and kills the process.
func (c *Conn) Close() error {
	c.pendMu.Lock()
	closedAlready := c.closed
	c.closed = true
	c.pendMu.Unlock()
	if closedAlready {
		return nil
	}
	// Reject all pending requests BEFORE killing the process.
	c.pendMu.Lock()
	for id, ch := range c.pending {
		ch <- rpcResult{connErr: fmt.Errorf("connection closed")}
		delete(c.pending, id)
	}
	c.pendMu.Unlock()
	close(c.closedCh)
	// Clear open-document state.
	c.docMu.Lock()
	c.openedUris = map[string]bool{}
	c.docVersions = map[string]int{}
	c.docMu.Unlock()
	// Best-effort shutdown/exit handshake (guarded safely against concurrent closes).
	if c.stdin != nil {
		id := c.nextID()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "shutdown", "params": nil})
		_ = c.writeFrame(body)
		_ = c.notify("exit", nil)
		c.writeMu.Lock()
		_ = c.stdin.Close()
		c.writeMu.Unlock()
	}
	var err error
	if c.cmd != nil {
		waitDone := make(chan error, 1)
		go func() { waitDone <- c.cmd.Wait() }()
		select {
		case err = <-waitDone:
		case <-time.After(300 * time.Millisecond):
			if c.cmd.Process != nil {
				err = c.cmd.Process.Kill()
			}
			<-waitDone
		}
	}
	return err
}

// NormalizeToRel converts a file:// URI to a forward-slash path relative to root.
// Non-file URIs and paths outside root are returned as-is.
func NormalizeToRel(root, uri string) string {
	path := uri
	if strings.HasPrefix(uri, "file://") {
		path = URIToPath(uri)
	}
	if root != "" {
		if rel, err := relUnderRoot(root, path); err == nil && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
			return filepath.ToSlash(rel)
		}
	}
	return uri // outside root: keep the original URI
}

// URIToPath converts a file:// URI to a filesystem path, decoding percent
// escapes. Non-file URIs are returned unchanged.
func URIToPath(uri string) string {
	if !strings.HasPrefix(uri, "file://") {
		return uri
	}
	rest := uri[len("file://"):]
	// strip authority (usually empty or "localhost")
	if i := strings.Index(rest, "/"); i > 0 {
		rest = rest[i:]
	} else if !strings.HasPrefix(rest, "/") {
		return uri
	}
	s, err := urlPathUnescape(rest)
	if err != nil {
		s = rest
	}
	// Strip leading slash before a Windows drive letter (/C:/... -> C:/...).
	if len(s) >= 3 && s[0] == '/' && ((s[1] >= 'a' && s[1] <= 'z') || (s[1] >= 'A' && s[1] <= 'Z')) && s[2] == ':' {
		s = s[1:]
	}
	return s
}

// urlPathUnescape decodes %XX escapes (stdlib unescape without query rules).
func urlPathUnescape(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			hi, ok1 := unhex(s[i+1])
			lo, ok2 := unhex(s[i+2])
			if ok1 && ok2 {
				b.WriteByte(hi<<4 | lo)
				i += 2
				continue
			}
			return "", fmt.Errorf("invalid escape at %d", i)
		}
		b.WriteByte(s[i])
	}
	return b.String(), nil
}

func unhex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// PathToURI converts a filesystem path to a file:// URI, escaping special
// characters and handling Windows drive paths (file:///C:/...).
func PathToURI(path string) string {
	if path == "" {
		return ""
	}
	if strings.HasPrefix(path, "file://") {
		return path
	}
	p := filepath.ToSlash(path)
	var b strings.Builder
	b.WriteString("file://")
	if len(p) >= 2 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' {
		b.WriteByte('/')
	}
	for i := 0; i < len(p); i++ {
		ch := p[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') ||
			ch == '/' || ch == '.' || ch == '-' || ch == '_' || ch == '~' || (ch == ':' && i == 1) {
			b.WriteByte(ch)
		} else {
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}
