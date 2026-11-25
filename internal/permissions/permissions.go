// Package permissions implements affer's permission engine.
package permissions

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/affer-dev/affer/internal/tools"
)

// Mode is a permission mode.
type Mode string

const (
	ModeDefault         Mode = "default"
	ModePlan            Mode = "plan"
	ModeAcceptEdits     Mode = "acceptEdits"
	ModeBypass          Mode = "bypassPermissions"
)

// Persistence tier for an allow decision.
type Tier int

const (
	TierDeny Tier = iota
	TierAsk
	TierAllowOnce
	TierAllowSession
	TierAllowProject
	TierAllowUser
)

// Rules hold allow/ask/deny rule strings.
type Rules struct {
	Allow []string
	Ask   []string
	Deny  []string
}

// Config is the engine's input; the config package maps its affer.json
// into this struct.
type Config struct {
	Mode        Mode
	Rules       Rules
	BashAllow   []string            // bash prefix patterns considered safe
	ToolModes   map[string]Mode     // per-tool fallback mode
	AdditionalDirs []string
}

// ToolCall describes what a tool wants to do.
type ToolCall struct {
	Tool string
	Args map[string]any
	// PatchPaths is filled for patch calls (parsed affected paths).
	PatchPaths []string
}

// Decision is the engine's verdict.
type Decision struct {
	Tier   Tier
	Reason string
}

// Session holds in-memory session-scoped allows.
type Session struct {
	Allowed map[string]bool
}

// Engine evaluates permission requests in strict priority order.
type Engine struct {
	Cfg     Config
	Session *Session
	// AskFn prompts the user; nil means non-interactive (deny).
	AskFn func(call ToolCall, preview string) (Tier, error)
}

var aliasMap = map[string]string{
	"webfetch":        "fetch",
	"todowrite":       "todo",
	"agent":           "task",
	"askuserquestion": "ask",
	"view":            "read",
}

// parseRule splits `Tool(spec)` and applies case-insensitive aliases.
func parseRule(rule string) (tool, spec string) {
	rule = strings.TrimSpace(rule)
	if i := strings.Index(rule, "("); i >= 0 && strings.HasSuffix(rule, ")") {
		tool = strings.ToLower(rule[:i])
		spec = rule[i+1 : len(rule)-1]
	} else {
		tool = strings.ToLower(rule)
	}
	if a, ok := aliasMap[tool]; ok {
		tool = a
	}
	if strings.HasPrefix(tool, "mcp__") {
		// mcp__server prefix matching is case-sensitive in name but rule lower
		tool = rule[:len(rule)] // preserve original for prefix matching
		tool = strings.ToLower(rule)
	}
	return tool, spec
}

// matchRule reports whether a rule applies to the call and, when the rule
// has a spec, whether the spec matched.
func matchRule(ruleTool, ruleSpec string, call ToolCall) (applies bool, specMatched bool) {
	callLower := strings.ToLower(call.Tool)
	if ruleTool == strings.ToLower(strings.TrimSpace(call.Tool)) || ruleTool == callLower {
		if ruleSpec == "" {
			return true, true
		}
		return true, specMatches(ruleTool, ruleSpec, call)
	}
	// mcp__server prefix matching
	if strings.HasPrefix(ruleTool, "mcp__") && strings.HasPrefix(callLower, ruleTool) {
		return true, true
	}
	return false, false
}

func specMatches(tool, spec string, call ToolCall) bool {
	switch {
	case tool == "bash" || tool == "run_shell":
		// Bash(prefix:*) enforces a word boundary.
		prefix := strings.TrimSuffix(spec, ":*")
		prefix = strings.TrimSpace(strings.TrimSuffix(prefix, "*"))
		prefix = strings.TrimSpace(prefix)
		cmd, _ := call.Args["command"].(string)
		cmdLower := strings.ToLower(strings.TrimSpace(cmd))
		if cmdLower == strings.ToLower(prefix) {
			return true
		}
		return len(cmdLower) > len(prefix) &&
			strings.HasPrefix(cmdLower, strings.ToLower(prefix)) &&
			isSpaceOrTab(rune(cmdLower[len(prefix)]))
	case tool == "patch":
		// any path matching for deny/ask; caller decides allow semantics
		g := spec
		for _, p := range call.PatchPaths {
			if globMatch(g, p) {
				return true
			}
		}
		return false
	case tool == "fetch":
		domain := strings.TrimPrefix(spec, "domain:")
		u := argStr(call.Args, "url")
		if u == "" {
			return false
		}
		host := extractHost(u)
		return host == domain || strings.HasSuffix(host, "."+domain)
	case tool == "read":
		return globMatch(spec, argStr(call.Args, "path"))
	default:
		return globMatch(spec, argStr(call.Args, "path"))
	}
}

func isSpaceOrTab(r rune) bool { return r == ' ' || r == '\t' }

func argStr(args map[string]any, k string) string {
	if args == nil {
		return ""
	}
	s, _ := args[k].(string)
	return s
}

func globMatch(pattern, path string) bool {
	if pattern == "" || path == "" {
		return false
	}
	ok, _ := matchesDoublestar(pattern, path)
	return ok
}

// matchesDoublestar delegates to doublestar.
func matchesDoublestar(pattern, path string) (bool, error) {
	return doublestar.Match(pattern, path)
}

func extractHost(u string) string {
	s := strings.TrimPrefix(u, "http://")
	s = strings.TrimPrefix(s, "https://")
	if i := strings.Index(s, "/"); i >= 0 {
		s = s[:i]
	}
	return strings.ToLower(s)
}

// Evaluate runs the engine for one call.
func (e *Engine) Evaluate(call ToolCall, preview string) Decision {
	// 1. bypass
	if e.Cfg.Mode == ModeBypass {
		return Decision{Tier: TierAllowUser, Reason: "bypassPermissions mode"}
	}
	// 2. plan mode: only read-only tools
	if e.Cfg.Mode == ModePlan {
		if readOnly(call.Tool) {
			return Decision{Tier: TierAllowSession, Reason: "plan mode read-only"}
		}
		return Decision{Tier: TierDeny, Reason: "plan mode denies mutating tools"}
	}

	injection := call.Tool == "bash" && tools.HasBashInjection(argStr(call.Args, "command"))

	// 3. explicit rules: deny → ask (strict order)
	for _, tierRules := range []struct {
		tier  Tier
		rules []string
	}{
		{TierDeny, e.Cfg.Rules.Deny},
		{TierAsk, e.Cfg.Rules.Ask},
	} {
		for _, r := range tierRules.rules {
			rt, rs := parseRule(r)
			if applies, matched := matchRule(rt, rs, call); applies {
				if rs == "" || matched {
					if tierRules.tier == TierDeny {
						return Decision{Tier: TierDeny, Reason: "matched deny rule: " + r}
					}
					if !injection {
						return Decision{Tier: TierAsk, Reason: "matched ask rule: " + r}
					}
				}
			}
		}
	}
	// allow rules: for patch, require ALL paths matched; injection bypasses allow
	for _, r := range e.Cfg.Rules.Allow {
		rt, rs := parseRule(r)
		applies, matched := matchRule(rt, rs, call)
		if !applies || (rs != "" && !matched) {
			continue
		}
		if injection {
			continue // injection forces a prompt, bypassing allow rules
		}
		if rt == "patch" && len(call.PatchPaths) > 0 {
			if allPatchPathsAllowed(r, call) {
				return Decision{Tier: TierAllowOnce, Reason: "matched allow rule (all paths): " + r}
			}
			continue
		}
		return Decision{Tier: TierAllowOnce, Reason: "matched allow rule: " + r}
	}

	// 4. injection forces interactive prompt or denial
	if injection {
		if e.AskFn == nil {
			return Decision{Tier: TierDeny, Reason: "shell injection detected and non-interactive"}
		}
		tier, err := e.AskFn(call, preview)
		if err != nil {
			return Decision{Tier: TierDeny, Reason: "ask failed: " + err.Error()}
		}
		return Decision{Tier: tier, Reason: "injection prompt"}
	}

	// 5. session allow set
	if e.Session != nil && e.Session.Allowed[strings.ToLower(call.Tool)] {
		return Decision{Tier: TierAllowSession, Reason: "session-allowed tool"}
	}
	// acceptEdits auto-allows safe editing tools
	if e.Cfg.Mode == ModeAcceptEdits && acceptEditTool(call.Tool) {
		return Decision{Tier: TierAllowSession, Reason: "acceptEdits mode"}
	}
	// per-tool mode fallback
	if m, ok := e.Cfg.ToolModes[strings.ToLower(call.Tool)]; ok {
		switch m {
		case ModeBypass, ModeAcceptEdits:
			return Decision{Tier: TierAllowSession, Reason: "per-tool mode " + string(m)}
		case ModePlan:
			return Decision{Tier: TierDeny, Reason: "per-tool plan mode"}
		}
	}
	// bashAllow patterns
	if call.Tool == "bash" {
		for _, pat := range e.Cfg.BashAllow {
			prefix := strings.TrimSuffix(pat, ":*")
			cmd := strings.ToLower(strings.TrimSpace(argStr(call.Args, "command")))
			if cmd == strings.ToLower(prefix) || strings.HasPrefix(cmd, strings.ToLower(prefix)+" ") {
				return Decision{Tier: TierAllowSession, Reason: "bashAllow pattern " + pat}
			}
		}
	}

	// 6. interactive ask
	if e.AskFn == nil {
		return Decision{Tier: TierDeny, Reason: "non-interactive: no AskFn"}
	}
	tier, err := e.AskFn(call, preview)
	if err != nil {
		return Decision{Tier: TierDeny, Reason: "ask failed: " + err.Error()}
	}
	return Decision{Tier: tier, Reason: "user decision"}
}

// allPatchPathsAllowed parses the rule's glob and requires EVERY patch path match.
func allPatchPathsAllowed(rule string, call ToolCall) bool {
	_, spec := parseRule(rule)
	for _, p := range call.PatchPaths {
		if !globMatch(spec, p) {
			return false
		}
	}
	return len(call.PatchPaths) > 0
}

func readOnly(tool string) bool {
	switch strings.ToLower(tool) {
	case "read", "glob", "grep", "ls", "diagnostics", "todo", "ask", "task", "bash_output":
		return true
	}
	return false
}

func acceptEditTool(tool string) bool {
	switch strings.ToLower(tool) {
	case "read", "write", "edit", "patch", "ls", "glob", "grep", "todo", "diagnostics":
		return true
	}
	return false
}

// AddSessionAllow records a session-scoped allow.
func (s *Session) AddSessionAllow(tool string) {
	if s.Allowed == nil {
		s.Allowed = map[string]bool{}
	}
	s.Allowed[strings.ToLower(tool)] = true
}

var reBoundarySpace = regexp.MustCompile(`\s`)

var _ = fmt.Sprintf
