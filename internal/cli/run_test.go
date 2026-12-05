package cli

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/affer-dev/affer/internal/schema"
)

// TestConsumeEventsNDJSON verifies stream-json envelopes are one JSON
// object per line from a fake agent event channel.
func TestConsumeEventsNDJSON(t *testing.T) {
	ch := make(chan schema.AgentEvent, 8)
	ch <- schema.AgentEvent{Type: "session", SessionID: "s1"}
	ch <- schema.AgentEvent{Type: "text_delta", Text: "he"}
	ch <- schema.AgentEvent{Type: "text_delta", Text: "llo"}
	ch <- schema.AgentEvent{Type: "tool_start", Tool: "read"}
	ch <- schema.AgentEvent{Type: "tool_result", Tool: "read", Output: "ok"}
	ch <- schema.AgentEvent{Type: "complete", Reason: schema.CompleteDone}
	close(ch)

	var out strings.Builder
	c := New(IO{Stdout: &out, Stderr: &out}, nil)
	res := c.consumeEvents(&out, &out, ch, &RunFlags{OutputFormat: "stream-json"})
	if res.Text != "hello" {
		t.Fatalf("text = %q", res.Text)
	}
	sc := bufio.NewScanner(strings.NewReader(out.String()))
	n := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("line %d is not a JSON object: %q", n+1, line)
		}
		if _, ok := obj["type"]; !ok {
			t.Fatalf("envelope %d missing type: %v", n+1, obj)
		}
		n++
	}
	if n != 6 {
		t.Fatalf("emitted %d envelopes, want 6", n)
	}
}

// TestConsumeEventsTextMode verifies deltas are stitched in text mode.
func TestConsumeEventsTextMode(t *testing.T) {
	ch := make(chan schema.AgentEvent, 4)
	ch <- schema.AgentEvent{Type: "text_delta", Text: "a"}
	ch <- schema.AgentEvent{Type: "text_delta", Text: "b"}
	ch <- schema.AgentEvent{Type: "complete", Reason: schema.CompleteDone}
	close(ch)
	var out strings.Builder
	c := New(IO{Stdout: &out, Stderr: &out}, nil)
	res := c.consumeEvents(&out, &out, ch, &RunFlags{OutputFormat: "text"})
	if res.Text != "ab" || !strings.Contains(out.String(), "ab") {
		t.Fatalf("text=%q out=%q", res.Text, out.String())
	}
	if res.Reason != string(schema.CompleteDone) {
		t.Fatalf("reason = %q", res.Reason)
	}
}

// TestPipedStdinRequiresPrompt ensures an empty piped stdin is a usage
// error rather than an empty agent call.
func TestPipedStdinRequiresPrompt(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp+"/cfg")
	t.Setenv("AFFER_DATA_DIR", tmp+"/data")
	t.Setenv("HOME", tmp)
	var out strings.Builder
	c := New(IO{Stdout: &out, Stderr: &out, Stdin: strings.NewReader("")}, []string{"run"})
	if code := c.Run(); code != ExitUsage {
		t.Fatalf("exit = %d, want 2 (out=%q)", code, out.String())
	}
}

// TestExpandRunPrompt covers slash-command semantics for `affer run`:
// builtins reject, custom .md commands expand, unknown "/..." passes through.
func TestExpandRunPrompt(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp+"/cfg")
	root := tmp + "/proj"
	cmdDir := root + "/.affer/commands"
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\ndescription: greet\n---\nSay hello to $1.\n"
	if err := os.WriteFile(cmdDir+"/hello.md", []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	// Non-slash input passes through untouched.
	if p, rej, err := expandRunPrompt(root, "fix the bug"); err != nil || rej != "" || p != "fix the bug" {
		t.Fatalf("plain prompt: %q %q %v", p, rej, err)
	}
	// Builtin interactive command is rejected by name.
	if p, rej, err := expandRunPrompt(root, "/recap"); err != nil || rej != "recap" || p != "" {
		t.Fatalf("builtin: %q %q %v", p, rej, err)
	}
	// Custom project command expands ($1 -> first arg).
	p, rej, err := expandRunPrompt(root, "/project:hello world")
	if err != nil || rej != "" {
		t.Fatalf("custom: rej=%q err=%v", rej, err)
	}
	if !strings.Contains(p, "Say hello") || !strings.Contains(p, "world") {
		t.Fatalf("expanded prompt = %q", p)
	}
	// Unknown slash input passes through unchanged (model sees literal text).
	if p, rej, err := expandRunPrompt(root, "/notacommand hi"); err != nil || rej != "" || p != "/notacommand hi" {
		t.Fatalf("unknown: %q %q %v", p, rej, err)
	}
}
