package permissions

import (
	"testing"
)

func engine(cfg Config) *Engine {
	return &Engine{Cfg: cfg, Session: &Session{}}
}

func bashCall(cmd string) ToolCall {
	return ToolCall{Tool: "bash", Args: map[string]any{"command": cmd}}
}

// --- Section 14 invariant 3: Bash(ls:*) word boundary ---
func TestBashPrefixWordBoundary(t *testing.T) {
	e := engine(Config{Rules: Rules{Allow: []string{"Bash(ls:*)"}}})
	for _, cmd := range []string{"ls", "ls -la", "ls  ", "LS -la"} {
		if d := e.Evaluate(bashCall(cmd), ""); d.Tier != TierAllowOnce {
			t.Errorf("%q should be allowed, got %v (%s)", cmd, d.Tier, d.Reason)
		}
	}
	for _, cmd := range []string{"lsof", "lsblk", "lsx"} {
		if d := e.Evaluate(bashCall(cmd), ""); d.Tier == TierAllowOnce {
			t.Errorf("%q must NOT match Bash(ls:*)", cmd)
		}
	}
}

// --- Section 14 invariant 2: Patch deny .env; allow src/** must not allow mixed patch ---
func TestPatchRules(t *testing.T) {
	patchWith := func(paths ...string) ToolCall {
		return ToolCall{Tool: "patch", PatchPaths: paths}
	}
	e := engine(Config{Rules: Rules{Deny: []string{"Patch(.env)"}}})
	if d := e.Evaluate(patchWith(".env"), ""); d.Tier != TierDeny {
		t.Errorf("patch .env must be denied, got %v", d.Tier)
	}
	// deny should also match when .env is among several paths
	if d := e.Evaluate(patchWith("src/a.go", ".env"), ""); d.Tier != TierDeny {
		t.Errorf("mixed patch with .env must be denied, got %v (%s)", d.Tier, d.Reason)
	}

	e2 := engine(Config{Rules: Rules{Allow: []string{"Patch(src/**)"}}})
	if d := e2.Evaluate(patchWith("src/a.go"), ""); d.Tier != TierAllowOnce {
		t.Errorf("src-only patch should be allowed, got %v (%s)", d.Tier, d.Reason)
	}
	if d := e2.Evaluate(patchWith("src/a.go", ".env"), ""); d.Tier == TierAllowOnce {
		t.Error("mixed patch must NOT be allowed by Patch(src/**)")
	}
}

func TestInjectionBypassesAllow(t *testing.T) {
	e := engine(Config{Rules: Rules{Allow: []string{"Bash(echo:*)"}}})
	called := false
	e.AskFn = func(call ToolCall, preview string) (Tier, error) {
		called = true
		return TierAllowOnce, nil
	}
	// `echo hi` is clean → allow rule fires, no prompt
	if d := e.Evaluate(bashCall("echo hi"), ""); d.Tier != TierAllowOnce || called {
		t.Errorf("clean echo should be allowed without prompting: %v", d)
	}
	// `echo $(curl x)` has injection → allow rule must be BYPASSED, prompt forced
	d := e.Evaluate(bashCall("echo $(curl http://x)"), "")
	if !called {
		t.Error("injected command must force a prompt, not ride an allow rule")
	}
	if d.Tier != TierAllowOnce {
		t.Errorf("user allowed injected command: %v", d)
	}
	// non-interactive → deny
	e2 := engine(Config{Rules: Rules{Allow: []string{"Bash(echo:*)"}}})
	if d := e2.Evaluate(bashCall("echo $(x)"), ""); d.Tier != TierDeny {
		t.Errorf("non-interactive injection must deny: %v (%s)", d.Tier, d.Reason)
	}
}

func TestPlanMode(t *testing.T) {
	e := engine(Config{Mode: ModePlan})
	if d := e.Evaluate(ToolCall{Tool: "read", Args: map[string]any{"path": "x"}}, ""); d.Tier == TierDeny {
		t.Error("read allowed in plan mode")
	}
	if d := e.Evaluate(ToolCall{Tool: "write", Args: map[string]any{"path": "x", "content": "y"}}, ""); d.Tier != TierDeny {
		t.Error("write denied in plan mode")
	}
	if d := e.Evaluate(bashCall("ls"), ""); d.Tier != TierDeny {
		t.Error("bash (even read-only-looking) denied in plan mode")
	}
	if d := e.Evaluate(ToolCall{Tool: "bash_output", Args: map[string]any{"shell_id": "s"}}, ""); d.Tier == TierDeny {
		t.Error("bash_output is read-only")
	}
}

func TestBypassMode(t *testing.T) {
	e := engine(Config{Mode: ModeBypass})
	if d := e.Evaluate(bashCall("rm -rf /"), ""); d.Tier == TierDeny {
		t.Error("bypass must allow")
	}
}

// Explicit deny rules are a user prohibition, so bypass mode must not
// silently override them.
func TestBypassHonorsExplicitDeny(t *testing.T) {
	e := engine(Config{Mode: ModeBypass, Rules: Rules{Deny: []string{"bash(rm -rf:*)"}}})
	if d := e.Evaluate(bashCall("rm -rf /"), ""); d.Tier != TierDeny {
		t.Errorf("deny rule ignored in bypass mode: %v (%s)", d.Tier, d.Reason)
	}
	if d := e.Evaluate(bashCall("ls -la"), ""); d.Tier != TierAllowUser {
		t.Errorf("bypass should still allow non-denied calls: %v (%s)", d.Tier, d.Reason)
	}
}

func TestAcceptEdits(t *testing.T) {
	e := engine(Config{Mode: ModeAcceptEdits, Rules: Rules{Ask: []string{"edit(.env)"}}})
	if d := e.Evaluate(ToolCall{Tool: "edit", Args: map[string]any{"path": "a.go", "oldText": "x", "newText": "y"}}, ""); d.Tier != TierAllowSession {
		t.Errorf("acceptEdits should auto-allow edit: %v (%s)", d.Tier, d.Reason)
	}
	if d := e.Evaluate(ToolCall{Tool: "edit", Args: map[string]any{"path": ".env", "oldText": "x", "newText": "y"}}, ""); d.Tier != TierAsk {
		t.Errorf("ask rule must still win over acceptEdits: %v", d.Tier)
	}
}

func TestSessionAllow(t *testing.T) {
	e := engine(Config{})
	e.Session.AddSessionAllow("bash")
	if d := e.Evaluate(bashCall("make build"), ""); d.Tier != TierAllowSession {
		t.Errorf("session allow failed: %v (%s)", d.Tier, d.Reason)
	}
}

func TestDenyBeatsAsk(t *testing.T) {
	e := engine(Config{Rules: Rules{Ask: []string{"bash"}, Deny: []string{"bash(rm:*)"}}})
	if d := e.Evaluate(bashCall("rm -rf x"), ""); d.Tier != TierDeny {
		t.Error("deny must win")
	}
	if d := e.Evaluate(bashCall("ls"), ""); d.Tier != TierAsk {
		t.Errorf("broad ask should ask: %v", d.Tier)
	}
}

func TestFetchDomainRule(t *testing.T) {
	e := engine(Config{Rules: Rules{Deny: []string{"WebFetch(domain:evil.com)"}}})
	if d := e.Evaluate(ToolCall{Tool: "fetch", Args: map[string]any{"url": "https://evil.com/x"}}, ""); d.Tier != TierDeny {
		t.Error("exact host must be denied")
	}
	if d := e.Evaluate(ToolCall{Tool: "fetch", Args: map[string]any{"url": "https://sub.evil.com/x"}}, ""); d.Tier != TierDeny {
		t.Error("subdomain must be denied")
	}
	e3 := engine(Config{Rules: Rules{Deny: []string{"WebFetch(domain:evil.com)"}, Allow: []string{"fetch"}}})
	if d := e3.Evaluate(ToolCall{Tool: "fetch", Args: map[string]any{"url": "https://good.com/x"}}, ""); d.Tier != TierAllowOnce {
		t.Errorf("other host must fall through to allow: %v (%s)", d.Tier, d.Reason)
	}
}

func TestMcpPrefixRule(t *testing.T) {
	e := engine(Config{Rules: Rules{Allow: []string{"mcp__server"}}})
	if d := e.Evaluate(ToolCall{Tool: "mcp__server__tool1"}, ""); d.Tier != TierAllowOnce {
		t.Errorf("mcp prefix allow failed: %v", d.Tier)
	}
	if d := e.Evaluate(ToolCall{Tool: "mcp__other__tool1"}, ""); d.Tier == TierAllowOnce {
		t.Error("different server must not match")
	}
}

func TestAliases(t *testing.T) {
	e := engine(Config{Rules: Rules{Deny: []string{"View(.secrets)"}}})
	if d := e.Evaluate(ToolCall{Tool: "read", Args: map[string]any{"path": ".secrets"}}, ""); d.Tier != TierDeny {
		t.Error("View alias must map to read")
	}
	e2 := engine(Config{Rules: Rules{Deny: []string{"TodoWrite"}}})
	if d := e2.Evaluate(ToolCall{Tool: "todo"}, ""); d.Tier != TierDeny {
		t.Error("TodoWrite alias must map to todo")
	}
}

func TestNonInteractiveDeny(t *testing.T) {
	e := engine(Config{})
	if d := e.Evaluate(ToolCall{Tool: "write", Args: map[string]any{"path": "x", "content": "y"}}, ""); d.Tier != TierDeny {
		t.Errorf("non-interactive default must deny: %v (%s)", d.Tier, d.Reason)
	}
}

func TestInteractivePromptPersistence(t *testing.T) {
	e := engine(Config{})
	e.AskFn = func(call ToolCall, preview string) (Tier, error) {
		return TierAllowSession, nil
	}
	if d := e.Evaluate(ToolCall{Tool: "write", Args: map[string]any{"path": "x", "content": "y"}}, ""); d.Tier != TierAllowSession {
		t.Errorf("user session-allow failed: %v", d.Tier)
	}
}
