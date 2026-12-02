package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreToolUseExit2Blocks(t *testing.T) {
	dir := t.TempDir()
	hooks := []Hook{{Event: PreToolUse, ToolName: "bash", Command: "exit 2"}}
	dec := Dispatch(context.Background(), hooks, PreToolUse, Payload{Event: "PreToolUse", ToolName: "bash"}, dir)
	if dec == nil || !dec.Blocked {
		t.Fatalf("exit 2 must block: %+v", dec)
	}
}

func TestJSONBlockDecision(t *testing.T) {
	dir := t.TempDir()
	hooks := []Hook{{Event: PreToolUse, Command: `echo '{"decision":"block","reason":"no writes on friday"}'`}}
	dec := Dispatch(context.Background(), hooks, PreToolUse, Payload{ToolName: "write"}, dir)
	if dec == nil || !dec.Blocked || !strings.Contains(dec.Reason, "friday") {
		t.Fatalf("JSON block failed: %+v", dec)
	}
}

func TestPermissionDenyDecision(t *testing.T) {
	dir := t.TempDir()
	hooks := []Hook{{Event: PreToolUse, Command: `echo '{"permissionDecision":"deny","reason":"nope"}'`}}
	dec := Dispatch(context.Background(), hooks, PreToolUse, Payload{ToolName: "bash"}, dir)
	if dec == nil || !dec.Blocked {
		t.Fatalf("permissionDecision deny must block: %+v", dec)
	}
}

func TestToolNameRegexFilter(t *testing.T) {
	dir := t.TempDir()
	hooks := []Hook{{Event: PreToolUse, ToolName: "^bash$", Command: "exit 2"}}
	dec := Dispatch(context.Background(), hooks, PreToolUse, Payload{ToolName: "read"}, dir)
	if dec != nil {
		t.Fatal("read must not trigger bash-scoped hook")
	}
}

func TestNonZeroNonTwoExitDoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	hooks := []Hook{{Event: PreToolUse, Command: "exit 1"}}
	dec := Dispatch(context.Background(), hooks, PreToolUse, Payload{ToolName: "bash"}, dir)
	if dec != nil && dec.Blocked {
		t.Fatal("exit 1 must not block")
	}
}

func TestFailedHookCannotBlockThroughJSON(t *testing.T) {
	dec := Dispatch(context.Background(), []Hook{{Event: PreToolUse, Command: `echo '{"decision":"block","reason":"failed output"}'; exit 1`}}, PreToolUse, Payload{}, t.TempDir())
	if dec != nil && dec.Blocked {
		t.Fatalf("failed hook JSON blocked: %+v", dec)
	}
}

func TestPayloadAliasesResponseAndDispatchEvent(t *testing.T) {
	payload := Payload{Event: string(PostToolUse), SessionID: "session", ToolName: "read", Args: map[string]any{"path": "file"}, Output: map[string]any{"output": "result", "is_error": false}}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"event", "hook_event_name", "session_id", "sessionID", "tool_name", "toolName", "tool_input", "args", "tool_response"} {
		if _, ok := got[key]; !ok {
			t.Errorf("payload missing %s", key)
		}
	}
	dec := Dispatch(context.Background(), []Hook{{Event: SessionStart, Command: "printf 'payload: '; cat"}}, SessionStart, Payload{}, t.TempDir())
	if dec == nil || !strings.Contains(dec.Context, `"hook_event_name":"SessionStart"`) {
		t.Fatalf("dispatch event missing: %+v", dec)
	}
}

func TestNestedHookDenyHasUsefulFallbackReason(t *testing.T) {
	dec := Dispatch(context.Background(), []Hook{{Event: PreToolUse, Command: `echo '{"hookSpecificOutput":{"permissionDecision":"deny"}}'`}}, PreToolUse, Payload{}, t.TempDir())
	if dec == nil || !dec.Blocked || dec.Reason == "" {
		t.Fatalf("empty block reason: %+v", dec)
	}
}

func TestPayloadOnStdinAndEnv(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "hook.sh")
	os.WriteFile(script, []byte(`[ -n "$AFFER_PROJECT_DIR" ] && cat | grep -q SessionStart && exit 0 || exit 3`), 0o755)
	hooks := []Hook{{Event: SessionStart, Command: script}}
	dec := Dispatch(context.Background(), hooks, SessionStart, Payload{Event: "SessionStart", SessionID: "s1"}, dir)
	if dec != nil && dec.Blocked {
		t.Fatalf("payload/env test failed: %+v", dec)
	}
}
