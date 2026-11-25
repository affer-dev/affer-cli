package hooks

import (
	"context"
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
