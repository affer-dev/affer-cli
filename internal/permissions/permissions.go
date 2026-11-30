// Package permissions implements affer's permission engine.
package permissions

import (
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/affer-dev/affer/internal/tools"
)

// Mode is a permission mode.
type Mode string

const (
	ModeDefault     Mode = "default"
	ModePlan        Mode = "plan"
	ModeAcceptEdits Mode = "acceptEdits"
	ModeBypass      Mode = "bypassPermissions"
)

// NormalizeMode canonicalizes user-facing permission mode aliases.
func NormalizeMode(m Mode) Mode {
	return normalizeMode(m)
}

func normalizeMode(m Mode) Mode {
	switch strings.ToLower(strings.TrimSpace(string(m))) {
	case "accept-edits", "acceptedits":
		return ModeAcceptEdits
	case "bypass-permissions", "bypasspermissions":
		return ModeBypass
	case "plan":
		return ModePlan
	case "default", "":
		return ModeDefault
	default:
		return m
	}
}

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
	Mode           Mode
	Rules          Rules
	BashAllow      []string        // bash prefix patterns considered safe
	ToolModes      map[string]Mode // per-tool fallback mode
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
	mu      sync.RWMutex
	Cfg     Config
	Session *Session
	// AskFn prompts the user; nil means non-interactive (deny).
	AskFn func(call ToolCall, preview string) (Tier, error)
}

// Mode returns the canonical active permission mode.
func (e *Engine) Mode() Mode {
	if e == nil {
		return ModeDefault
	}
	e.mu.RLock()
	m := normalizeMode(e.Cfg.Mode)
	e.mu.RUnlock()
	return m
}

// SetMode updates the engine's permission mode safely.
func (e *Engine) SetMode(m Mode) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.Cfg.Mode = normalizeMode(m)
	e.mu.Unlock()
}

// IsPlanMode reports whether the engine is currently in read-only plan mode.
func (e *Engine) IsPlanMode() bool {
	return e.Mode() == ModePlan
}

// AddSessionAllow records a tool as allowed for the remainder of the session.
func (e *Engine) AddSessionAllow(tool string) {
	if e == nil || strings.TrimSpace(tool) == "" {
		return
	}
	e.mu.Lock()
	if e.Session == nil {
		e.Session = &Session{Allowed: map[string]bool{}}
	}
	e.Session.AddSessionAllow(tool)
	e.mu.Unlock()
}

// SetSessionAllowed replaces the engine's session-scoped tool allow set.
func (e *Engine) SetSessionAllowed(allowed []string) {
	if e == nil {
		return
	}
	next := make(map[string]bool, len(allowed))
	for _, t := range allowed {
		if k := strings.ToLower(strings.TrimSpace(t)); k != "" {
			next[k] = true
		}
	}
	e.mu.Lock()
	if e.Session == nil {
		e.Session = &Session{}
	}
	e.Session.Allowed = next
	e.mu.Unlock()
}

// SessionAllowedList returns the sorted list of tools explicitly allowed for this session.
func (e *Engine) SessionAllowedList() []string {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.Session == nil || len(e.Session.Allowed) == 0 {
		return nil
	}
	out := make([]string, 0, len(e.Session.Allowed))
	for k, v := range e.Session.Allowed {
		if v && k != "" {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// AddAdditionalDir appends a directory to AdditionalDirs under lock.
func (e *Engine) AddAdditionalDir(absDir string) {
	if e == nil || absDir == "" {
		return
	}
	e.mu.Lock()
	e.Cfg.AdditionalDirs = append(e.Cfg.AdditionalDirs, absDir)
	e.mu.Unlock()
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

func hasBashChain(cmd string) bool {
	var inS, inD bool
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case c == '\'' && !inD:
			inS = !inS
		case c == '"' && !inS:
			inD = !inD
		case c == '\\' && !inS:
			i++
		case (c == ';' || c == '|' || c == '&' || c == '\n' || c == '\r') && !inS && !inD:
			return true
		}
	}
	return false
}

func bashPrefixMatches(prefix, cmd string) bool {
	prefix = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(prefix, ":*"), "*"))
	if prefix == "" {
		return false
	}
	cmdTrim := strings.TrimSpace(cmd)
	if hasBashChain(cmdTrim) {
		return false
	}
	pLow := strings.ToLower(prefix)
	cLow := strings.ToLower(cmdTrim)
	if cLow == pLow {
		return true
	}
	return len(cLow) > len(pLow) && strings.HasPrefix(cLow, pLow) && isSpaceOrTab(rune(cLow[len(pLow)]))
}

func patchPathsForCall(call ToolCall) []string {
	if len(call.PatchPaths) > 0 {
		return call.PatchPaths
	}
	txt := argStr(call.Args, "patch_text")
	if txt == "" {
		txt = argStr(call.Args, "patch")
	}
	if txt == "" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, rawLine := range strings.Split(strings.ReplaceAll(txt, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		for _, pfx := range []string{"*** Update File: ", "*** Add File: ", "*** Delete File: ", "*** Move to: "} {
			if strings.HasPrefix(line, pfx) {
				add(strings.TrimPrefix(line, pfx))
				break
			}
		}
	}
	return out
}

func specMatches(tool, spec string, call ToolCall) bool {
	switch {
	case tool == "bash" || tool == "run_shell":
		// Bash(prefix:*) enforces a word boundary and rejects chained commands.
		return bashPrefixMatches(spec, argStr(call.Args, "command"))
	case tool == "patch":
		// any path matching for deny/ask; caller decides allow semantics
		g := spec
		for _, p := range patchPathsForCall(call) {
			if globMatch(g, p) {
				return true
			}
		}
		return false
	case tool == "fetch":
		domain := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(spec, "domain:"), "."))
		u := argStr(call.Args, "url")
		if u == "" || domain == "" {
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
	p := strings.TrimPrefix(filepath.ToSlash(pattern), "./")
	t := strings.TrimPrefix(filepath.ToSlash(path), "./")
	ok, _ := matchesDoublestar(p, t)
	return ok
}

// matchesDoublestar delegates to doublestar.
func matchesDoublestar(pattern, path string) (bool, error) {
	return doublestar.Match(pattern, path)
}

func extractHost(u string) string {
	raw := strings.TrimSpace(u)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
}

// Evaluate runs the engine for one call.
func (e *Engine) Evaluate(call ToolCall, preview string) Decision {
	return e.evaluate(call, preview, true)
}

// EvaluateNonInteractive evaluates call without prompting via AskFn.
func (e *Engine) EvaluateNonInteractive(call ToolCall, preview string) Decision {
	return e.evaluate(call, preview, false)
}

func (e *Engine) evaluate(call ToolCall, preview string, allowAsk bool) Decision {
	e.mu.RLock()
	mode := normalizeMode(e.Cfg.Mode)
	rules := e.Cfg.Rules
	bashAllow := e.Cfg.BashAllow
	toolModes := e.Cfg.ToolModes
	sessionAllowed := false
	if e.Session != nil {
		sessionAllowed = e.Session.Allowed[strings.ToLower(call.Tool)]
	}
	askFn := e.AskFn
	e.mu.RUnlock()
	if !allowAsk {
		askFn = nil
	}

	// 1. Explicit deny rules always apply, including bypassPermissions.
	// Bypass removes prompts and sandbox friction; it must not silently
	// override a user's explicit prohibition.
	for _, r := range rules.Deny {
		rt, rs := parseRule(r)
		if applies, matched := matchRule(rt, rs, call); applies && (rs == "" || matched) {
			return Decision{Tier: TierDeny, Reason: "matched deny rule: " + r}
		}
	}

	// 2. bypass
	if mode == ModeBypass {
		return Decision{Tier: TierAllowUser, Reason: "bypassPermissions mode"}
	}
	// 2. plan mode: only read-only tools
	if mode == ModePlan {
		if readOnly(call.Tool) {
			return Decision{Tier: TierAllowSession, Reason: "plan mode read-only"}
		}
		return Decision{Tier: TierDeny, Reason: "plan mode denies mutating tools"}
	}

	injection := call.Tool == "bash" && tools.HasBashInjection(argStr(call.Args, "command"))

	// 4. Explicit ask rules (deny was handled above).
	for _, r := range rules.Ask {
		rt, rs := parseRule(r)
		if applies, matched := matchRule(rt, rs, call); applies && (rs == "" || matched) && !injection {
			if askFn != nil {
				return e.askInteractive(askFn, call, preview, "matched ask rule: "+r)
			}
			return Decision{Tier: TierAsk, Reason: "matched ask rule: " + r}
		}
	}
	// allow rules: for patch, require ALL paths matched; injection bypasses allow
	for _, r := range rules.Allow {
		rt, rs := parseRule(r)
		applies, matched := matchRule(rt, rs, call)
		if !applies || (rs != "" && !matched) {
			continue
		}
		if injection {
			continue // injection forces a prompt, bypassing allow rules
		}
		if rt == "patch" && len(patchPathsForCall(call)) > 0 {
			if allPatchPathsAllowed(r, call) {
				return Decision{Tier: TierAllowOnce, Reason: "matched allow rule (all paths): " + r}
			}
			continue
		}
		return Decision{Tier: TierAllowOnce, Reason: "matched allow rule: " + r}
	}

	// 4. injection forces interactive prompt or denial
	if injection {
		if askFn == nil {
			return Decision{Tier: TierDeny, Reason: "shell injection detected and non-interactive"}
		}
		return e.askInteractive(askFn, call, preview, "injection prompt")
	}

	// 5. session allow set
	if sessionAllowed {
		return Decision{Tier: TierAllowSession, Reason: "session-allowed tool"}
	}
	// acceptEdits auto-allows safe editing tools
	if mode == ModeAcceptEdits && acceptEditTool(call.Tool) {
		return Decision{Tier: TierAllowSession, Reason: "acceptEdits mode"}
	}
	// per-tool mode fallback
	if m, ok := toolModes[strings.ToLower(call.Tool)]; ok {
		switch normalizeMode(m) {
		case ModeBypass, ModeAcceptEdits:
			return Decision{Tier: TierAllowSession, Reason: "per-tool mode " + string(m)}
		case ModePlan:
			return Decision{Tier: TierDeny, Reason: "per-tool plan mode"}
		}
	}
	// bashAllow patterns
	if call.Tool == "bash" {
		cmd := argStr(call.Args, "command")
		for _, pat := range bashAllow {
			if bashPrefixMatches(pat, cmd) {
				return Decision{Tier: TierAllowSession, Reason: "bashAllow pattern " + pat}
			}
		}
	}

	// 6. interactive ask
	if askFn == nil {
		return Decision{Tier: TierDeny, Reason: "non-interactive: no AskFn"}
	}
	return e.askInteractive(askFn, call, preview, "user decision")
}

func (e *Engine) askInteractive(askFn func(call ToolCall, preview string) (Tier, error), call ToolCall, preview, reason string) Decision {
	tier, err := askFn(call, preview)
	if err != nil {
		return Decision{Tier: TierDeny, Reason: "ask failed: " + err.Error()}
	}
	if tier == TierAllowSession {
		e.AddSessionAllow(call.Tool)
	}
	return Decision{Tier: tier, Reason: reason}
}

// allPatchPathsAllowed parses the rule's glob and requires EVERY patch path match.
func allPatchPathsAllowed(rule string, call ToolCall) bool {
	_, spec := parseRule(rule)
	paths := patchPathsForCall(call)
	for _, p := range paths {
		if !globMatch(spec, p) {
			return false
		}
	}
	return len(paths) > 0
}

// IsReadOnly reports whether tool is permitted in read-only plan mode.
func IsReadOnly(tool string) bool {
	return readOnly(tool)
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
