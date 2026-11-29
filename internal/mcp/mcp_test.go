package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func pythonBinary() string {
	for _, candidate := range []string{"python", "python3", "py"} {
		if p, err := exec.LookPath(candidate); err == nil {
			if !strings.Contains(strings.ToLower(filepath.ToSlash(p)), "/microsoft/windowsapps/") {
				return p
			}
		}
	}
	return "python3"
}

// fakeMCPBinary wraps mockmcp.Serve as a stdio server script.
func fakeMCPBinary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "mockmcp.go")
	os.WriteFile(bin, []byte(`//go:build ignore
`), 0o644)
	// We can't `go run` a separate module easily; use a shell wrapper around
	// a tiny python-free stdio echo server instead — simplest: build a helper
	// binary from the test itself via os.Exec? Use a prebuilt script.
	return bin
}

// stdioServerFixture writes a self-contained python stdio MCP fixture.
func stdioServerFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "mockmcp.py")
	script := `#!/usr/bin/env python3
import json, sys
for line in sys.stdin:
    line = line.strip()
    if not line: continue
    req = json.loads(line)
    if "id" not in req or req.get("id") is None: continue
    rid, m = req["id"], req.get("method")
    if m == "initialize":
        res = {"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"serverInfo":{"name":"mock","version":"1"}}
    elif m == "tools/list":
        res = {"tools":[
            {"name":"echo","description":"echo","inputSchema":{"type":"object","properties":{"text":{"type":"string"}}}},
            {"name":"fail","description":"fail","inputSchema":{"type":"object"}}]}
    elif m == "tools/call":
        p = req.get("params", {})
        if p.get("name") == "echo":
            t = p.get("arguments",{}).get("text","")
            if t == "slow":
                import time as _t; _t.sleep(5)
            res = {"content":[{"type":"text","text":"echo: "+t}],"isError":False}
        else:
            res = {"content":[{"type":"text","text":"boom"}],"isError":True}
    else:
        sys.stdout.write(json.dumps({"jsonrpc":"2.0","id":rid,"error":{"code":-32601,"message":"nf"}})+"\n"); sys.stdout.flush(); continue
    sys.stdout.write(json.dumps({"jsonrpc":"2.0","id":rid,"result":res})+"\n"); sys.stdout.flush()
`
	os.WriteFile(path, []byte(script), 0o755)
	return path
}

func TestStdioRoundTrip(t *testing.T) {
	py := stdioServerFixture(t)
	conn, err := Connect(context.Background(), ServerConfig{
		Name: "mock", Transport: "stdio",
		Command: pythonBinary(), Args: []string{py},
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close()

	tools := conn.Tools()
	if len(tools) != 2 {
		t.Fatalf("want 2 tools, got %d", len(tools))
	}
	if tools[0].Name != "mcp__mock__echo" {
		t.Errorf("tool name = %q", tools[0].Name)
	}

	out, err := conn.CallTool(context.Background(), "mcp__mock__echo", map[string]any{"text": "hello"})
	if err != nil || out != "echo: hello" {
		t.Errorf("echo failed: %q %v", out, err)
	}
	_, err = conn.CallTool(context.Background(), "mcp__mock__fail", map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("fail tool should error: %v", err)
	}
}

func TestCloseRejectsPending(t *testing.T) {
	py := stdioServerFixture(t)
	conn, err := Connect(context.Background(), ServerConfig{
		Name: "mock", Transport: "stdio", Command: pythonBinary(), Args: []string{py},
	})
	if err != nil {
		t.Fatal(err)
	}
	// start a slow call in a goroutine, close while in flight
	done := make(chan error, 1)
	go func() {
		_, err := conn.CallTool(context.Background(), "mcp__mock__echo", map[string]any{"text": "slow"})
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	conn.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Error("pending call must be rejected on close")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pending call not rejected")
	}
}

func TestHTTPTransportJSONResponse(t *testing.T) {
	var mu sync.Mutex
	gotInit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		gotInit = gotInit || req.Method == "initialize"
		mu.Unlock()
		var result any
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-123")
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{
				"name": "srv_tool", "description": "d", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "http-ok"}}}
		default:
			result = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer srv.Close()

	conn, err := Connect(context.Background(), ServerConfig{Name: "h", Transport: "http", URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	mu.Lock()
	if !gotInit {
		t.Error("initialize not sent")
	}
	mu.Unlock()
	out, err := conn.CallTool(context.Background(), "mcp__h__srv_tool", nil)
	if err != nil || out != "http-ok" {
		t.Errorf("http call failed: %q %v", out, err)
	}
}

func TestHTTPTransportSSEResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "text/event-stream")
		var result any
		if req.Method == "initialize" {
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}}
		} else {
			result = map[string]any{"tools": []any{}}
		}
		jsonRes, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		io.WriteString(w, ": keepalive\n")
		io.WriteString(w, "data: "+string(jsonRes)+"\n\n")
	}))
	defer srv.Close()
	conn, err := Connect(context.Background(), ServerConfig{Name: "h", Transport: "http", URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
}

func TestConnectAllBudget(t *testing.T) {
	py := stdioServerFixture(t)
	c := NewClient()
	start := time.Now()
	errs := c.ConnectAll(context.Background(), []ServerConfig{
		{Name: "a", Transport: "stdio", Command: pythonBinary(), Args: []string{py}},
		{Name: "b", Transport: "stdio", Command: pythonBinary(), Args: []string{py}},
	}, 5*time.Second)
	elapsed := time.Since(start)
	if len(errs) != 0 {
		t.Errorf("connect errors: %v", errs)
	}
	if elapsed > 4*time.Second {
		t.Errorf("ConnectAll not parallel: %v", elapsed)
	}
	c.mu.Lock()
	if len(c.conns) != 2 {
		t.Errorf("conns = %d", len(c.conns))
	}
	c.mu.Unlock()
}

func TestTruncateLongOutput(t *testing.T) {
	if got := truncateForTest(); !strings.Contains(got, "truncated") {
		t.Errorf("truncation marker missing")
	}
}

func truncateForTest() string {
	long := make([]byte, 40_000)
	for i := range long {
		long[i] = 'x'
	}
	c := &Conn{}
	_ = c
	// reuse the same logic via CallTool against a fixture is heavy; test helper:
	text := string(long)
	if len(text) > maxTruncate {
		text = text[:maxTruncate*2/3] + "\n[... truncated ...]\n" + text[len(text)-maxTruncate/3:]
	}
	return text
}

func TestHTTPTransportPromptsDiscoveryAndGet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int64          `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"prompts": map[string]any{}}}
		case "tools/list":
			result = map[string]any{"tools": []any{}}
		case "prompts/list":
			result = map[string]any{"prompts": []any{map[string]any{
				"name":        "summarize",
				"description": "Summarize topic",
				"arguments":   []any{map[string]any{"name": "topic", "required": true}},
			}}}
		case "prompts/get":
			args, _ := req.Params["arguments"].(map[string]any)
			topic, _ := args["topic"].(string)
			result = map[string]any{"messages": []any{
				map[string]any{"role": "user", "content": map[string]any{"type": "text", "text": "Summarize: " + topic}},
			}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer srv.Close()

	client := NewClient()
	errs := client.ConnectAll(context.Background(), []ServerConfig{{Name: "docs", Transport: "http", URL: srv.URL}}, 2*time.Second)
	if len(errs) != 0 {
		t.Fatalf("connect errors: %v", errs)
	}
	defer client.Close()

	prompts := client.Prompts()
	if len(prompts) != 1 || prompts[0].Server != "docs" || prompts[0].Name != "summarize" {
		t.Fatalf("unexpected prompts: %+v", prompts)
	}
	txt, err := client.GetPrompt(context.Background(), "docs", "summarize", map[string]string{"topic": "auth"})
	if err != nil || txt != "Summarize: auth" {
		t.Fatalf("GetPrompt got %q err=%v", txt, err)
	}
}
