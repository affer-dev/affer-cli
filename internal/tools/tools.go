// Package tools implements affer's 15 built-in tools plus the registry.
package tools

import (
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// Result is a tool execution outcome.
type Result struct {
	Output string
	IsErr  bool
}

// Def is a tool JSON-Schema definition.
type Def struct {
	Name        string
	Description string
	Params      map[string]any
}

// Context carries per-run state and host callbacks a tool may need.
type Context struct {
	Root      string // project root (absolute)
	SessionID string
	Cwd       *string // persisted bash cwd
	// Ask prompts the user interactively; nil in headless mode.
	Ask func(questions []AskQuestion) ([]AskAnswer, error)
	// Task spawns a subagent; nil disables the tool.
	Task func(description, prompt, agent string) (string, error)
	// Diagnostics gathers LSP diagnostics; nil disables the tool.
	Diagnostics func(path string) (string, error)
	// OnBeforeFileWrite is called immediately before any file mutation with
	// this context's session ID (checkpoint pre-edit snapshot hook). It must
	// run before mkdir/write/remove.
	OnBeforeFileWrite func(sessionID, path string)
	// OnFileWrite is called after any mutating tool with the active session ID
	// (checkpoint/LSP hook).
	OnFileWrite func(sessionID, path string)
	// OnFileTouch is called when a tool reads/touches a path.
	OnFileTouch func(path string)
	// Todos persists todo state; nil disables persistence.
	Todos func(todosJSON string) error

	// ShellPath overrides the shell binary (e.g. bash.exe on Windows).
	ShellPath string
	// Banned overrides the default banned-command list.
	Banned []string
	// Shells tracks background shells (auto-initialized by bash).
	Shells *ShellTable

	mtimesMu sync.Mutex
	mtimes   map[string]int64 // last-seen read mtimes (stale-edit guard)
}

// AskQuestion / AskAnswer drive the ask tool.
type AskQuestion struct {
	Question string
	Header   string
	Options  []string
}

type AskAnswer struct {
	Answer  string `json:"answer"`
	Index   int    `json:"index"`
	Aborted bool   `json:"aborted,omitempty"`
}

// Registry holds tool implementations.
type Registry struct {
	defs map[string]Def
	impl map[string]func(ctx *Context, args map[string]any) Result
}

// NewRegistry returns a registry with all built-in tools.
func NewRegistry() *Registry {
	r := &Registry{defs: map[string]Def{}, impl: map[string]func(*Context, map[string]any) Result{}}
	registerRead(r)
	registerWrite(r)
	registerEdit(r)
	registerPatch(r)
	registerBash(r)
	registerBashOutput(r)
	registerKillShell(r)
	registerGlob(r)
	registerGrep(r)
	registerLs(r)
	registerFetch(r)
	registerTodo(r)
	registerTask(r)
	registerDiagnostics(r)
	registerAsk(r)
	return r
}

// Names returns sorted tool names.
func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.defs))
	for n := range r.defs {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Get returns a tool's definition.
func (r *Registry) Get(name string) (Def, bool) {
	d, ok := r.defs[name]
	return d, ok
}

// Defs returns all definitions sorted by name.
func (r *Registry) Defs() []Def {
	names := r.Names()
	out := make([]Def, 0, len(names))
	for _, n := range names {
		out = append(out, r.defs[n])
	}
	return out
}

// Run executes a tool by name with raw JSON args.
func (r *Registry) Run(ctx *Context, name, rawArgs string) Result {
	impl, ok := r.impl[name]
	if !ok {
		return Result{IsErr: true, Output: fmt.Sprintf("unknown tool %q", name)}
	}
	args, err := parseArgs(rawArgs)
	if err != nil {
		return Result{IsErr: true, Output: fmt.Sprintf("invalid arguments: %v", err)}
	}
	return impl(ctx, args)
}

// Add registers an external or dynamic tool (for example from MCP servers).
func (r *Registry) Add(d Def, impl func(*Context, map[string]any) Result) {
	r.add(d, impl)
}

func (r *Registry) add(d Def, impl func(*Context, map[string]any) Result) {
	r.defs[d.Name] = d
	r.impl[d.Name] = impl
}

func strP(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func objSchema(props map[string]any, required ...string) map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": props,
		"required":   toAny(required),
	}
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// argStr / argInt / argBool helpers with aliases.
func argStr(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := args[k].(string); ok {
			return v
		}
	}
	return ""
}

func argInt(args map[string]any, keys ...string) (int, bool) {
	for _, k := range keys {
		switch v := args[k].(type) {
		case float64:
			return int(v), true
		case int:
			return v, true
		}
	}
	return 0, false
}

func argBool(args map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := args[k].(bool); ok && v {
			return true
		}
	}
	return false
}

func argAny(args map[string]any, key string) any { return args[key] }

// utf8Prefix truncates s to at most maxBytes without splitting a multi-byte UTF-8 rune.
func utf8Prefix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// utf8Suffix keeps the trailing at most maxBytes of s without splitting a multi-byte UTF-8 rune.
func utf8Suffix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// truncatedOutput cuts long output with an explicit marker on UTF-8 rune boundaries.
func truncatedOutput(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	head := limit * 2 / 3
	tail := limit / 3
	prefix := utf8Prefix(s, head)
	suffix := utf8Suffix(s, tail)
	dropped := len(s) - len(prefix) - len(suffix)
	if dropped <= 0 {
		return s
	}
	return prefix + fmt.Sprintf("\n[... %d characters truncated ...]\n", dropped) + suffix
}

// normalizeMSYSDrive translates MSYS/Git-Bash paths like "/c/Users/foo" or "/c"
// into Windows drive paths ("C:\Users\foo", "C:\"). Non-matching paths are returned unchanged.
func normalizeMSYSDrive(p string) string {
	if len(p) < 2 || p[0] != '/' {
		return p
	}
	drive := p[1]
	isASCIIAlpha := (drive >= 'a' && drive <= 'z') || (drive >= 'A' && drive <= 'Z')
	if !isASCIIAlpha {
		return p
	}
	if len(p) == 2 {
		return strings.ToUpper(string(drive)) + `:\`
	}
	if p[2] != '/' {
		return p
	}
	rest := strings.ReplaceAll(p[3:], "/", `\`)
	return strings.ToUpper(string(drive)) + `:\` + rest
}

// snapshotBefore records the current on-disk state before a mutation. Like
// OnFileWrite, snapshot failures are advisory: hooks are best-effort and must
// not change the tool's result (the permission engine still gates the edit).
func (c *Context) snapshotBefore(path string) {
	if c != nil && c.OnBeforeFileWrite != nil {
		c.OnBeforeFileWrite(c.SessionID, path)
	}
}

func absPath(ctx *Context, p string) string {
	root := ""
	if ctx != nil && ctx.Root != "" {
		root = filepath.Clean(ctx.Root)
	}
	if p == "" {
		return root
	}
	if runtime.GOOS == "windows" {
		if converted := normalizeMSYSDrive(p); converted != p {
			return filepath.Clean(converted)
		}
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	rel := filepath.FromSlash(p)
	if root == "" {
		return filepath.Clean(rel)
	}
	return filepath.Join(root, rel)
}
