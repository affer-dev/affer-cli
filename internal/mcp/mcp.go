// Package mcp implements affer's Model Context Protocol client.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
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

// Tool is a discovered MCP tool.
type Tool struct {
	Name        string
	Server      string
	Description string
	Schema      map[string]any
}

// Conn is one live server connection.
type Conn struct {
	cfg      ServerConfig
	tools    []Tool
	pending  map[int64]chan rpcResult
	pendMu   sync.Mutex
	seq      int64
	mu       sync.Mutex
	writeMu  sync.Mutex
	stdin    io.WriteCloser
	stdout   *bufio.Reader
	cmd      *exec.Cmd
	sessionID string // http/sse
	closed   bool
	closedCh chan struct{}
	stderrDrain io.ReadCloser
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
	return errs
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
		"clientInfo":      map[string]any{"name": "affer", "version": "0.2.0"},
	}
	if _, err := conn.rpc(ctx, "initialize", initParams); err != nil {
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
	// background stderr tail drainer capped at 32KB
	if stderr != nil {
		c.stderrDrain = stderr
		go func() {
			buf := make([]byte, 4096)
			total := 0
			for {
				n, err := stderr.Read(buf)
				total += n
				if total > 32*1024 || err != nil {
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
		if err != nil {
			c.failPending(err)
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var msg struct {
			ID     int64           `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *RPCError       `json:"error"`
		}
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		c.pendMu.Lock()
		ch, ok := c.pending[msg.ID]
		delete(c.pending, msg.ID)
		c.pendMu.Unlock()
		if ok {
			ch <- rpcResult{result: msg.Result, err: msg.Error}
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

	if err := c.write(body); err != nil {
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return nil, err
	}
	timeout := callTimeout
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
	case <-time.After(timeout):
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return nil, fmt.Errorf("rpc %s timed out after %s", method, timeout)
	}
}

func (c *Conn) write(body []byte) error {
	if c.cfg.Transport == "" || c.cfg.Transport == "stdio" {
		c.writeMu.Lock()
		defer c.writeMu.Unlock()
		_, err := c.stdin.Write(append(body, '\n'))
		return err
	}
	return c.httpWrite(body)
}

func (c *Conn) notify(method string, params any) error {
	req := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	body, _ := json.Marshal(req)
	return c.write(body)
}

// Tools returns discovered tools.
func (c *Conn) Tools() []Tool { return c.tools }

// CallTool invokes an MCP tool and returns the text output.
func (c *Conn) CallTool(ctx context.Context, toolName string, args map[string]any) (string, error) {
	// strip the mcp__server__ prefix for the wire
	local := toolName
	if i := strings.LastIndex(toolName, "__"); i >= 0 {
		local = toolName[i+2:]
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
		text = text[:maxTruncate*2/3] + fmt.Sprintf("\n[... %d chars truncated ...]\n", len(text)-maxTruncate) + text[len(text)-maxTruncate/3:]
	}
	if out.IsError {
		return text, fmt.Errorf("tool error: %s", text)
	}
	return text, nil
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
			_ = c.stdin.Close()
		}
		if c.cmd.Process != nil {
			err = c.cmd.Process.Kill()
		}
		_ = c.cmd.Wait()
	}
	return err
}

var reSessionID = regexp.MustCompile(`[Mm][Cc][Pp]-[Ss]ession-[Ii][Dd]:\s*(\S+)`)
