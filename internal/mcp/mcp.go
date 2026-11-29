// Package mcp implements affer's Model Context Protocol client.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	protocolVersion   = "2024-11-05"
	callTimeout       = 300 * time.Second
	maxTruncate       = 30_000
	defaultInitBudget = 1500 * time.Millisecond
)

// ServerConfig describes one MCP server.
type ServerConfig struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"` // "stdio" | "http" | "sse"
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Disabled  bool              `json:"disabled,omitempty"`
}

// PromptArgument describes one positional/named argument for an MCP prompt.
type PromptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// Prompt is a discovered MCP prompt exposed as a slash command (<server>:<prompt>).
type Prompt struct {
	Name        string
	Server      string
	Description string
	Arguments   []PromptArgument
}

// Tool is a discovered MCP tool.
type Tool struct {
	Name        string
	Server      string
	Description string
	Schema      map[string]any
}

// Conn is one live server connection.
type Conn struct {
	cfg       ServerConfig
	tools     []Tool
	prompts   []Prompt
	pending   map[int64]chan rpcResult
	pendMu    sync.Mutex
	seq       int64
	mu        sync.Mutex
	writeMu   sync.Mutex
	stdin     io.WriteCloser
	stdout    *bufio.Reader
	cmd       *exec.Cmd
	sessionID string // http/sse
	closed    bool
	closedCh  chan struct{}
}

type rpcResult struct {
	result json.RawMessage
	err    *RPCError
	connErr error
}

// RPCError is a JSON-RPC error from the server.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message) }

// Client manages all MCP servers.
type Client struct {
	mu      sync.Mutex
	conns   map[string]*Conn
}

// NewClient creates an empty client.
func NewClient() *Client { return &Client{conns: map[string]*Conn{}} }

// ConnectAll connects every enabled server with a per-server init budget.
func (c *Client) ConnectAll(ctx context.Context, cfgs []ServerConfig, initBudget time.Duration) map[string]error {
	if initBudget <= 0 {
		initBudget = defaultInitBudget
	}
	if env := os.Getenv("AFFER_MCP_INIT_BUDGET"); env != "" {
		var ms int
		fmt.Sscanf(env, "%d", &ms)
		if ms > 0 {
			initBudget = time.Duration(ms) * time.Millisecond
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	errs := map[string]error{}
	for _, cfg := range cfgs {
		if cfg.Disabled {
			continue
		}
		wg.Add(1)
		go func(cfg ServerConfig) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, initBudget)
			defer cancel()
			conn, err := Connect(cctx, cfg)
			mu.Lock()
			if err != nil {
				errs[cfg.Name] = err
			} else {
				c.mu.Lock()
				c.conns[cfg.Name] = conn
				c.mu.Unlock()
			}
			mu.Unlock()
		}(cfg)
	}
	wg.Wait()
	mu.Lock()
	errsCopy := errs
	mu.Unlock()
	return errsCopy
}

// Close closes all server connections managed by Client.
func (c *Client) Close() map[string]error {
	c.mu.Lock()
	conns := make(map[string]*Conn, len(c.conns))
	for k, v := range c.conns {
		conns[k] = v
	}
	c.conns = map[string]*Conn{}
	c.mu.Unlock()
	errs := map[string]error{}
	for name, conn := range conns {
		if err := conn.Close(); err != nil {
			errs[name] = err
		}
	}
	return errs
}

// Conn returns a named server connection, or nil if absent.
func (c *Client) Conn(name string) *Conn {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conns[name]
}

// Tools returns all discovered MCP tools across all connected servers.
func (c *Client) Tools() []Tool {
	c.mu.Lock()
	conns := make([]*Conn, 0, len(c.conns))
	for _, conn := range c.conns {
		conns = append(conns, conn)
	}
	c.mu.Unlock()
	var out []Tool
	for _, conn := range conns {
		out = append(out, conn.Tools()...)
	}
	return out
}

// CallTool routes a prefixed `mcp__<server>__<tool>` invocation to the matching server.
func (c *Client) CallTool(ctx context.Context, fullName string, args map[string]any) (string, error) {
	if !strings.HasPrefix(fullName, "mcp__") {
		return "", fmt.Errorf("mcp: invalid prefixed tool name %q", fullName)
	}
	rest := strings.TrimPrefix(fullName, "mcp__")
	sep := strings.Index(rest, "__")
	if sep <= 0 {
		return "", fmt.Errorf("mcp: invalid prefixed tool name %q", fullName)
	}
	server := rest[:sep]
	conn := c.Conn(server)
	if conn == nil {
		return "", fmt.Errorf("mcp: server %q not connected", server)
	}
	return conn.CallTool(ctx, fullName, args)
}

// Prompts returns all discovered MCP prompts across all connected servers.
func (c *Client) Prompts() []Prompt {
	c.mu.Lock()
	conns := make([]*Conn, 0, len(c.conns))
	for _, conn := range c.conns {
		conns = append(conns, conn)
	}
	c.mu.Unlock()
	var out []Prompt
	for _, conn := range conns {
		out = append(out, conn.Prompts()...)
	}
	return out
}

// GetPrompt resolves an MCP prompt into expanded message text on the named server.
func (c *Client) GetPrompt(ctx context.Context, server, name string, args map[string]string) (string, error) {
	conn := c.Conn(server)
	if conn == nil {
		return "", fmt.Errorf("mcp: server %q not connected", server)
	}
	return conn.GetPrompt(ctx, name, args)
}

// Connect opens one server connection and performs the initialize handshake.
func Connect(ctx context.Context, cfg ServerConfig) (*Conn, error) {
	conn := &Conn{
		cfg:      cfg,
		pending:  map[int64]chan rpcResult{},
		closedCh: make(chan struct{}),
	}
	var err error
	switch cfg.Transport {
	case "", "stdio":
		err = conn.startStdio()
	case "http", "sse":
		err = conn.startHTTP()
	default:
		err = fmt.Errorf("unknown transport %q", cfg.Transport)
	}
	if err != nil {
		return nil, err
	}
	// initialize handshake
	initParams := map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "affer", "version": "0.0.1"},
	}
	initRaw, err := conn.rpc(ctx, "initialize", initParams)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("initialize: %w", err)
	}
	_ = conn.notify("notifications/initialized", map[string]any{})
	// tools/list
	res, err := conn.rpc(ctx, "tools/list", map[string]any{})
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("tools/list: %w", err)
	}
	var tl struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(res, &tl); err != nil {
		conn.Close()
		return nil, err
	}
	for _, t := range tl.Tools {
		conn.tools = append(conn.tools, Tool{
			Name:        "mcp__" + cfg.Name + "__" + t.Name,
			Server:      cfg.Name,
			Description: t.Description,
			Schema:      t.InputSchema,
		})
	}
	// Best-effort prompts/list only when server advertises prompts capability.
	var initInfo struct {
		Capabilities map[string]any `json:"capabilities"`
	}
	if json.Unmarshal(initRaw, &initInfo) == nil && initInfo.Capabilities["prompts"] != nil {
		if pRaw, perr := conn.rpc(ctx, "prompts/list", map[string]any{}); perr == nil {
			var pl struct {
				Prompts []struct {
					Name        string           `json:"name"`
					Description string           `json:"description"`
					Arguments   []PromptArgument `json:"arguments"`
				} `json:"prompts"`
			}
			if json.Unmarshal(pRaw, &pl) == nil {
				for _, p := range pl.Prompts {
					conn.prompts = append(conn.prompts, Prompt{
						Name:        p.Name,
						Server:      cfg.Name,
						Description: p.Description,
						Arguments:   p.Arguments,
					})
				}
			}
		}
	}
	return conn, nil
}

func (c *Conn) startStdio() error {
	cmd := exec.Command(c.cfg.Command, c.cfg.Args...)
	cmd.Env = os.Environ()
	for k, v := range c.cfg.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		return err
	}
	c.cmd = cmd
	c.stdin = stdin
	c.stdout = bufio.NewReaderSize(stdout, 1024*1024)
	// background stderr tail drainer keeping up to 32KB without blocking child
	if stderr != nil {
		go func() {
			buf := make([]byte, 4096)
			tail := make([]byte, 0, 32*1024)
			for {
				n, err := stderr.Read(buf)
				if n > 0 {
					tail = append(tail, buf[:n]...)
					if len(tail) > 32*1024 {
						tail = tail[len(tail)-32*1024:]
					}
				}
				if err != nil {
					return
				}
			}
		}()
	}
	go c.readLoop()
	return nil
}

func (c *Conn) readLoop() {
	for {
		line, err := c.stdout.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			var msg struct {
				ID     *int64          `json:"id"`
				Method string          `json:"method"`
				Result json.RawMessage `json:"result"`
				Error  *RPCError       `json:"error"`
			}
			if json.Unmarshal([]byte(trimmed), &msg) == nil && msg.Method == "" && msg.ID != nil {
				c.pendMu.Lock()
				ch, ok := c.pending[*msg.ID]
				delete(c.pending, *msg.ID)
				c.pendMu.Unlock()
				if ok {
					ch <- rpcResult{result: msg.Result, err: msg.Error}
				}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				c.failPending(err)
			} else {
				c.failPending(io.EOF)
			}
			return
		}
	}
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
	c.mu.Lock()
	defer c.mu.Unlock()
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

	if err := c.write(ctx, id, body, true); err != nil {
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return nil, err
	}
	timeout := callTimeout
	timer := time.NewTimer(timeout)
	defer timer.Stop()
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
	case <-timer.C:
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return nil, fmt.Errorf("rpc %s timed out after %s", method, timeout)
	}
}

func (c *Conn) write(ctx context.Context, reqID int64, body []byte, expectReply bool) error {
	if c.cfg.Transport == "" || c.cfg.Transport == "stdio" {
		c.writeMu.Lock()
		defer c.writeMu.Unlock()
		_, err := c.stdin.Write(append(body, '\n'))
		return err
	}
	return c.httpWrite(ctx, reqID, body, expectReply)
}

func (c *Conn) notify(method string, params any) error {
	req := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	body, _ := json.Marshal(req)
	return c.write(context.Background(), 0, body, false)
}

// Tools returns discovered tools.
func (c *Conn) Tools() []Tool { return c.tools }

// Prompts returns discovered MCP prompts on this connection.
func (c *Conn) Prompts() []Prompt { return c.prompts }

// GetPrompt fetches and concatenates text messages for a named MCP prompt.
func (c *Conn) GetPrompt(ctx context.Context, name string, args map[string]string) (string, error) {
	params := map[string]any{"name": name}
	if len(args) > 0 {
		params["arguments"] = args
	}
	res, err := c.rpc(ctx, "prompts/get", params)
	if err != nil {
		return "", err
	}
	var out struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, m := range out.Messages {
		switch c := m.Content.(type) {
		case string:
			if c != "" {
				if b.Len() > 0 {
					b.WriteString("\n\n")
				}
				b.WriteString(c)
			}
		case map[string]any:
			if txt, ok := c["text"].(string); ok && txt != "" {
				if b.Len() > 0 {
					b.WriteString("\n\n")
				}
				b.WriteString(txt)
			}
		}
	}
	return strings.TrimSpace(b.String()), nil
}

// CallTool invokes an MCP tool and returns the text output.
func (c *Conn) CallTool(ctx context.Context, toolName string, args map[string]any) (string, error) {
	// strip the mcp__server__ prefix cleanly even if the tool name contains "__"
	local := toolName
	if pfx := "mcp__" + c.cfg.Name + "__"; c.cfg.Name != "" && strings.HasPrefix(toolName, pfx) {
		local = strings.TrimPrefix(toolName, pfx)
	} else if strings.HasPrefix(toolName, "mcp__") {
		rest := strings.TrimPrefix(toolName, "mcp__")
		if idx := strings.Index(rest, "__"); idx >= 0 {
			local = rest[idx+2:]
		}
	}
	res, err := c.rpc(ctx, "tools/call", map[string]any{"name": local, "arguments": args})
	if err != nil {
		return "", err
	}
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, c := range out.Content {
		b.WriteString(c.Text)
	}
	text := b.String()
	if len(text) > maxTruncate {
		text = utf8CutPrefix(text, maxTruncate*2/3) + fmt.Sprintf("\n[... %d chars truncated ...]\n", len(text)-maxTruncate) + utf8CutSuffix(text, maxTruncate/3)
	}
	if out.IsError {
		return text, fmt.Errorf("tool error: %s", text)
	}
	return text, nil
}

func utf8CutPrefix(s string, maxBytes int) string {
	if maxBytes >= len(s) {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

func utf8CutSuffix(s string, maxBytes int) string {
	if maxBytes >= len(s) {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// Close rejects all in-flight pending RPCs BEFORE killing the child process.
func (c *Conn) Close() error {
	c.pendMu.Lock()
	if c.closed {
		c.pendMu.Unlock()
		return nil
	}
	c.closed = true
	c.pendMu.Unlock()
	c.failPending(fmt.Errorf("connection closed"))
	close(c.closedCh)
	var err error
	if c.cmd != nil {
		if c.stdin != nil {
			c.writeMu.Lock()
			_ = c.stdin.Close()
			c.writeMu.Unlock()
		}
		waitDone := make(chan error, 1)
		go func() { waitDone <- c.cmd.Wait() }()
		select {
		case err = <-waitDone:
		case <-time.After(150 * time.Millisecond):
			if c.cmd.Process != nil {
				err = c.cmd.Process.Kill()
			}
			<-waitDone
		}
	}
	return err
}
