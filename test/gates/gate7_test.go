package gates

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/affer-dev/affer/internal/lsp"
	"github.com/affer-dev/affer/internal/mcp"
)

func findGatePython(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"python3", "python"} {
		if p, err := exec.LookPath(name); err == nil {
			if runtime.GOOS == "windows" && strings.Contains(strings.ToLower(p), "windowsapps") {
				continue
			}
			return p
		}
	}
	if runtime.GOOS == "windows" {
		for _, cand := range []string{
			`C:\Program Files\Python311\python.exe`,
			`C:\Program Files\Python312\python.exe`,
			`C:\Program Files\Python313\python.exe`,
		} {
			if _, err := os.Stat(cand); err == nil {
				return cand
			}
		}
	}
	t.Skip("real python interpreter not available")
	return ""
}

var (
	mcpOnce sync.Once
	mcpBin  string
	mcpErr  error
)

// buildMockMCP compiles the Go MCP fixture (test/mockmcp) as a stdio
// server binary.
func buildMockMCP(t *testing.T) string {
	t.Helper()
	if goMissing {
		t.Skip("go toolchain unavailable")
	}
	mcpOnce.Do(func() {
		dir, err := os.MkdirTemp("", "affer-gate-mcp")
		if err != nil {
			mcpErr = err
			return
		}
		name := "mockmcp"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		mcpBin = filepath.Join(dir, name)
		cmd := exec.Command(goTool(), "build", "-o", mcpBin, "./test/gates/mockmcpsrv")
		cmd.Dir = repoRoot(t)
		if out, err := cmd.CombinedOutput(); err != nil {
			mcpErr = err
			t.Logf("build mockmcp: %s", out)
		}
	})
	if mcpErr != nil {
		t.Fatalf("build mockmcp: %v", mcpErr)
	}
	return mcpBin
}

// TestGate7MCPStdioRoundTrip spawns test/mockmcp through the real MCP
// client, calls echo and fail.
func TestGate7MCPStdioRoundTrip(t *testing.T) {
	bin := buildMockMCP(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	conn, err := mcp.Connect(ctx, mcp.ServerConfig{
		Name: "mock", Transport: "stdio", Command: bin,
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close()

	// Tools are exposed with the mcp__server__ prefix.
	tools := conn.Tools()
	names := map[string]bool{}
	for _, tool := range tools {
		names[tool.Name] = true
	}
	if !names["mcp__mock__echo"] || !names["mcp__mock__fail"] {
		t.Fatalf("tools/list = %v, want mcp__mock__echo + mcp__mock__fail", tools)
	}

	out, err := conn.CallTool(ctx, "echo", map[string]any{"text": "ping"})
	if err != nil {
		t.Fatalf("echo: %v", err)
	}
	if out != "echo: ping" {
		t.Fatalf("echo result = %q, want %q", out, "echo: ping")
	}

	out, err = conn.CallTool(ctx, "fail", map[string]any{})
	if err == nil {
		t.Fatalf("fail tool returned no error (out=%q)", out)
	}
	if !strings.Contains(err.Error(), "tool error") || !strings.Contains(out, "boom") {
		t.Fatalf("fail tool result = %q err=%v", out, err)
	}

	// Gateway-prefixed names must route to the same tool.
	if out, err := conn.CallTool(ctx, "mcp__mock__echo", map[string]any{"text": "prefixed"}); err != nil || out != "echo: prefixed" {
		t.Fatalf("prefixed echo = %q err=%v", out, err)
	}
}

// TestGate7LSPDiagnostics drives the fake LSP server: didOpen a trigger
// file, merge both diagnostics and check the summary line.
func TestGate7LSPDiagnostics(t *testing.T) {
	py := findGatePython(t)
	script, err := filepath.Abs(filepath.Join("..", "..", "internal", "lsp", "testdata", "fake_lsp.py"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("fake_lsp.py: %v", err)
	}

	root := t.TempDir()
	logFile := filepath.Join(root, "lsp.log")
	m := lsp.NewManager(root)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	errs := m.StartAll(ctx, []lsp.ServerConfig{{
		Name: "fake", Command: py, Args: []string{script},
		Env: map[string]string{"AFFER_LSP_LOG": logFile},
	}})
	if e, ok := errs["fake"]; ok && e != nil {
		t.Fatalf("start lsp: %v", e)
	}
	defer m.Close()

	target := filepath.Join(root, "trigger.go")
	uri := lsp.PathToURI(target)
	m.DidOpenAll(uri, "go", "package main\n")

	deadline := time.Now().Add(10 * time.Second)
	var merged string
	for time.Now().Before(deadline) {
		merged = m.GetDiagnostics(target)
		if strings.Count(merged, "<file_diagnostics>") >= 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := strings.Count(merged, "<file_diagnostics>"); n != 2 {
		t.Fatalf("merged diagnostics = %d, want 2:\n%s", n, merged)
	}
	for _, want := range []string{"fake error one", "fake warning two", "<diagnostic_summary>", "2 diagnostic(s)"} {
		if !strings.Contains(merged, want) {
			t.Errorf("diagnostics blob missing %q:\n%s", want, merged)
		}
	}
	// Both severities present (error=1, warning=2).
	if !strings.Contains(merged, "error") || !strings.Contains(merged, "warning") {
		t.Errorf("severity mapping missing:\n%s", merged)
	}
}
