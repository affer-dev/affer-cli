package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/affer-dev/affer/internal/agent"
	"github.com/affer-dev/affer/internal/ai"
	"github.com/affer-dev/affer/internal/commands"
	"github.com/affer-dev/affer/internal/compact"
	"github.com/affer-dev/affer/internal/config"
	afercontext "github.com/affer-dev/affer/internal/context"
	"github.com/affer-dev/affer/internal/hooks"
	"github.com/affer-dev/affer/internal/paths"
	"github.com/affer-dev/affer/internal/permissions"
	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/store"
	"github.com/affer-dev/affer/internal/subagents"
	"github.com/affer-dev/affer/internal/tools"
)

// Options carries everything the CLI wiring passes to RunInteractive.
type Options struct {
	// Config is a loaded configuration; nil loads the default layered
	// config from the current directory.
	Config *config.Config
	// DataDir overrides the data directory (state.db parent).
	DataDir string
	// SessionID resumes this session; empty creates a new one.
	SessionID string
	// InitialPrompt is submitted automatically after startup.
	InitialPrompt string
	// PipedMode runs headless (stdin not a TTY): run the initial prompt
	// or piped stdin and print the stream instead of starting Bubble Tea.
	PipedMode bool
}

// App is the live TUI application state; it implements Controller.
type App struct {
	Cfg       *config.Config
	Store     *store.Store
	Agent     *agent.Agent
	Theme     Theme
	VM        *ViewModel
	sessionID string
	Root      string
	Custom    []commands.Command

	permEngine *permissions.Engine

	// Input is the current input buffer (TUI).
	Input string

	mu           sync.Mutex
	cancel       context.CancelFunc
	running      bool
	exitReq      bool
	themeName    string
	sessionTitle string
	modelRef     string
	cost         float64
	inTok        int64
	outTok       int64
	cacheTok     int64
	mcpNames     []string
	resolveProv  func(modelRef string) (ai.Provider, schema.ModelPrice, error)

	// submitAsync, when set (by the Bubble Tea model), routes prompt
	// submission through the event loop; nil runs synchronously.
	submitAsync func(text string)

	// UI request channel: permission prompts and ask-tool questions.
	reqCh chan uiRequest
}

// uiRequest is a blocking question from the agent/tools to the UI.
type uiRequest struct {
	kind     string // "permission" | "ask"
	call     permissions.ToolCall
	preview  string
	question tools.AskQuestion
	reply    chan uiReply
}

type uiReply struct {
	tier   permissions.Tier
	answer string
	abort  bool
}

// newID generates a prefixed pseudo-unique id (time-based, mirrors the
// agent's internal scheme).
func newID(prefix string) string {
	var rnd [8]byte
	n := time.Now().UnixNano()
	for i := range rnd {
		rnd[i] = "0123456789abcdef"[byte(n>>(uint(i)*4))&0xf]
	}
	return fmt.Sprintf("%s_%x_%d", prefix, rnd, n)
}

// NewApp builds the full runtime stack (store, agent, permissions,
// tools registry, hooks, memory, compact summarizer).
func NewApp(opts Options) (*App, error) {
	cfg := opts.Config
	if cfg == nil {
		loaded, err := config.Load(config.Options{Dir: "."})
		if err != nil {
			return nil, err
		}
		cfg = loaded
	}
	root, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if pr := paths.FindProjectRoot(root); pr != "" {
		root = pr
	}
	dataDir := opts.DataDir
	if dataDir == "" {
		dataDir = cfg.Data.Directory
	}
	if dataDir == "" {
		dataDir = paths.DataDir()
	}
	st, err := store.Open(paths.DefaultDBPath(dataDir))
	if err != nil {
		return nil, err
	}

	app := &App{
		Cfg:       cfg,
		Store:     st,
		VM:        NewViewModel(),
		sessionID: opts.SessionID,
		Root:      root,
		themeName: cfg.TUI.Theme,
		modelRef:  cfg.Model.String(),
		reqCh:     make(chan uiRequest, 8),
	}
	app.Theme = GetTheme(app.themeName)
	if app.themeName == "" {
		app.themeName = config.DefaultTheme
	}
	app.resolveProv = app.providerResolver(paths.DataDir())

	if app.sessionID == "" {
		app.sessionID = newID("sess")
	}
	now := time.Now().UnixMilli()
	if sess, err := st.GetSession(app.sessionID); err == nil {
		app.modelRef = sess.Model
		app.inTok, app.outTok, app.cacheTok = sess.PromptTokens, sess.CompletionTokens, sess.CacheReadTokens
		app.cost = sess.Cost
		app.sessionTitle = sess.Title
	} else {
		if _, err := st.CreateSession(&schema.Session{
			ID: app.sessionID, ProjectDir: root, Model: app.modelRef,
			TimeCreated: now, TimeUpdated: now,
		}); err != nil {
			st.Close()
			return nil, err
		}
	}

	app.setupPermissions()

	summarizerModel := cfg.SmallModel.String()
	if a, ok := cfg.Agents["summarizer"]; ok && !a.Model.IsZero() {
		summarizerModel = a.Model.String()
	}
	titleModel := cfg.SmallModel.String()
	if a, ok := cfg.Agents["title"]; ok && !a.Model.IsZero() {
		titleModel = a.Model.String()
	}

	registry := tools.NewRegistry()

	aopts := agent.Options{
		Model:             app.modelRef,
		TitleModel:        titleModel,
		System:            "You are affer, a coding assistant running in the user's terminal.",
		ProjectDir:        root,
		Store:             st,
		Perm:              app.permEngine,
		Registry:          registry,
		ResolveProvider:   app.resolveProv,
		Hooks:             parseConfigHooks(cfg.Hooks),
		MemoryLoader:      app.memoryLoader(),
		SubtreeLoader:     afercontext.LoadSubtree,
		CompactSummarizer: app.makeSummarizer(summarizerModel),
		AutoCompact:       cfg.AutoCompact,
		Ask:               app.askFn(),
		AskPermission:     app.askPermissionFn(),
		Task:              app.taskFn(registry),
	}
	app.Agent = agent.New(aopts)
	app.Custom = commands.Load(filepath.Join(paths.GlobalConfigDir(), "commands"), filepath.Join(root, ".affer", "commands"))
	app.mcpNames = listMCPServers(cfg)
	return app, nil
}

// Close releases the store.
func (a *App) Close() { a.Store.Close() }

// --- provider resolver ---

func (a *App) providerResolver(dataDir string) func(modelRef string) (ai.Provider, schema.ModelPrice, error) {
	catalog := ai.LoadCatalog(dataDir)
	return func(modelRef string) (ai.Provider, schema.ModelPrice, error) {
		provName, modelID := ai.ParseModelRef(modelRef)
		if modelID == "" {
			return nil, schema.ModelPrice{}, fmt.Errorf("invalid model ref %q", modelRef)
		}
		var pcfg ai.ProviderConfig
		if cp, ok := a.Cfg.Providers[provName]; ok && cp != nil {
			base := cp.BaseURL
			if base == "" {
				if p, ok := ai.Presets[provName]; ok {
					base = p.BaseURL
				}
			}
			typ := string(cp.Type)
			if typ == "" {
				typ = "openai-compatible"
			}
			pcfg = ai.ProviderConfig{
				Type: typ, Name: provName, BaseURL: base,
				Headers:  cp.ResolveHeaders(os.Getenv),
				Disabled: cp.Disabled,
			}
			pcfg.APIKey = config.ResolveKey(provName, a.Cfg, nil, paths.AuthPath()).Key
		} else {
			p, ok := ai.Presets[provName]
			if !ok {
				return nil, schema.ModelPrice{}, fmt.Errorf("unknown provider %q", provName)
			}
			pcfg = p
			if key := config.ResolveKey(provName, a.Cfg, nil, paths.AuthPath()).Key; key != "" {
				pcfg.APIKey = key
			}
		}
		prov, err := ai.NewProvider(pcfg)
		if err != nil {
			return nil, schema.ModelPrice{}, err
		}
		return prov, catalog[provName+"/"+modelID], nil
	}
}

func (a *App) makeSummarizer(modelRef string) compact.Summarizer {
	if modelRef == "" {
		return nil
	}
	return func(ctx context.Context, transcript string) (string, error) {
		prov, price, err := a.resolveProv(modelRef)
		if err != nil {
			return "", err
		}
		defer prov.Close()
		_, modelID := ai.ParseModelRef(modelRef)
		maxTokens := price.DefaultMaxTokens
		if maxTokens <= 0 {
			maxTokens = 8192
		}
		stream, err := prov.Chat(ctx, ai.ChatRequest{
			Model: modelID,
			System: "Summarize the conversation transcript for context continuation. " +
				"Preserve key decisions, file paths, and open tasks. Be concise.",
			Messages: []schema.Message{{
				ID: newID("msg"), Role: schema.RoleUser, TimeCreated: time.Now().UnixMilli(),
				Parts: []schema.Part{{ID: newID("part"), Type: schema.PartText, Text: transcript}},
			}},
			MaxTokens: maxTokens,
		})
		if err != nil {
			return "", err
		}
		var b strings.Builder
		for ae := range stream {
			if ae.Type == "text_delta" {
				b.WriteString(ae.Text)
			}
		}
		return b.String(), nil
	}
}

// --- permissions ---

func (a *App) setupPermissions() {
	pc := a.Cfg.Permissions
	mode := permissions.ModeDefault
	if pc.DefaultMode != "" {
		mode = permissions.Mode(pc.DefaultMode)
	}
	toolModes := map[string]permissions.Mode{}
	for t, m := range pc.Modes {
		toolModes[t] = permissions.Mode(m)
	}
	a.permEngine = &permissions.Engine{
		Cfg: permissions.Config{
			Mode:           mode,
			Rules:          permissions.Rules{Allow: pc.Rules.Allow, Ask: pc.Rules.Ask, Deny: pc.Rules.Deny},
			BashAllow:      pc.BashAllow,
			ToolModes:      toolModes,
			AdditionalDirs: pc.AdditionalDirectories,
		},
		Session: &permissions.Session{Allowed: map[string]bool{}},
	}
}

func (a *App) askPermissionFn() func(permissions.ToolCall, string) (permissions.Tier, error) {
	return func(call permissions.ToolCall, preview string) (permissions.Tier, error) {
		reply := make(chan uiReply, 1)
		a.reqCh <- uiRequest{kind: "permission", call: call, preview: preview, reply: reply}
		r := <-reply
		if r.tier == permissions.TierAllowSession {
			a.permEngine.Session.Allowed[call.Tool] = true
		}
		return r.tier, nil
	}
}

func (a *App) askFn() func([]tools.AskQuestion) ([]tools.AskAnswer, error) {
	return func(questions []tools.AskQuestion) ([]tools.AskAnswer, error) {
		out := make([]tools.AskAnswer, 0, len(questions))
		for _, q := range questions {
			reply := make(chan uiReply, 1)
			a.reqCh <- uiRequest{kind: "ask", question: q, reply: reply}
			r := <-reply
			if r.abort {
				return out, nil
			}
			out = append(out, tools.AskAnswer{Answer: r.answer})
		}
		return out, nil
	}
}

// --- memory / hooks / mcp ---

func (a *App) memoryLoader() func(string) ([]afercontext.MemoryFile, error) {
	return func(root string) ([]afercontext.MemoryFile, error) {
		return afercontext.Load(afercontext.Options{
			Root:           root,
			Home:           paths.GlobalConfigDir(),
			ContextPaths:   a.Cfg.ContextPaths,
			AdditionalDirs: a.Cfg.Permissions.AdditionalDirectories,
		})
	}
}

// parseConfigHooks converts cfg.Hooks (map[string]any) into hook list.
func parseConfigHooks(raw map[string]any) []hooks.Hook {
	var out []hooks.Hook
	for event, v := range raw {
		list, ok := v.([]any)
		if !ok {
			continue
		}
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			h := hooks.Hook{Event: hooks.Event(event)}
			if s, ok := m["command"].(string); ok {
				h.Command = s
			}
			if s, ok := m["matcher"].(string); ok {
				h.ToolName = s
			} else if s, ok := m["toolName"].(string); ok {
				h.ToolName = s
			}
			if n, ok := m["timeout"].(float64); ok {
				h.Timeout = int(n)
			}
			if h.Command != "" {
				out = append(out, h)
			}
		}
	}
	return out
}

func listMCPServers(cfg *config.Config) []string {
	names := make([]string, 0, len(cfg.MCPServers))
	for name := range cfg.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// --- subagent task spawning ---

func (a *App) taskFn(registry *tools.Registry) func(description, prompt, agentName string) (string, error) {
	return func(description, prompt, agentName string) (string, error) {
		def, ok := subagents.Get(paths.GlobalConfigDir(), filepath.Join(a.Root, ".affer", "agents"), agentName)
		if !ok {
			b := subagents.Builtin()
			def = &b
		}
		model := def.Model
		if model == "" {
			model = a.modelRef
		}
		child := agent.New(agent.Options{
			Model:               model,
			System:              def.System,
			ProjectDir:          a.Root,
			Store:               a.Store,
			Perm:                a.permEngine,
			Registry:            registry,
			ResolveProvider:     a.resolveProv,
			MaxRounds:           def.MaxRounds,
			IsSubagent:          true,
			SessionAllowedTools: def.Tools,
		})
		sessID := newID("sess")
		now := time.Now().UnixMilli()
		if _, err := a.Store.CreateSession(&schema.Session{
			ID: sessID, ProjectDir: a.Root, Model: model,
			TimeCreated: now, TimeUpdated: now,
		}); err != nil {
			return "", err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		ch, err := child.RunSession(ctx, sessID, prompt, nil)
		if err != nil {
			return "", err
		}
		var events []schema.AgentEvent
		for ev := range ch {
			events = append(events, ev)
		}
		return Stitch(events).LatestAssistantText(), nil
	}
}

// --- generation lifecycle ---

// SubmitPrompt sends a user prompt to the agent. The returned channel
// streams events (usage already recorded); it closes when the run ends.
// Returns (nil, false) if a generation is already running.
func (a *App) SubmitPrompt(text string) (<-chan schema.AgentEvent, bool) {
	a.mu.Lock()
	if a.running {
		a.mu.Unlock()
		return nil, false
	}
	a.running = true
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.mu.Unlock()

	rawCh, err := a.Agent.RunSession(ctx, a.sessionID, text, nil)
	if err != nil {
		a.mu.Lock()
		a.running = false
		a.mu.Unlock()
		cancel()
		return nil, false
	}
	out := make(chan schema.AgentEvent, 256)
	go func() {
		defer cancel()
		defer close(out)
		for ev := range rawCh {
			a.recordUsage(ev)
			out <- ev
		}
		a.mu.Lock()
		a.running = false
		a.mu.Unlock()
	}()
	return out, true
}

// recordUsage accumulates cost/tokens and persists to the session.
func (a *App) recordUsage(ev schema.AgentEvent) {
	if ev.Type != "round_end" || ev.Usage == nil {
		return
	}
	_, price, err := a.resolveProv(a.modelRef)
	if err != nil {
		price = schema.ModelPrice{}
	}
	cost := ev.Usage.ComputeCost(price)
	a.mu.Lock()
	a.inTok += int64(ev.Usage.Input)
	a.outTok += int64(ev.Usage.Output)
	a.cacheTok += int64(ev.Usage.CacheRead)
	a.cost += cost
	a.mu.Unlock()
	a.Store.AddUsage(a.sessionID, int64(ev.Usage.Input), int64(ev.Usage.Output), int64(ev.Usage.CacheRead), cost, false)
}

// Interrupt cancels the running generation.
func (a *App) Interrupt() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
	}
}

// IsRunning reports whether a generation is active.
func (a *App) IsRunning() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.running
}

// --- Controller impl ---

func (a *App) Print(msg string) { a.VM.Notice = msg }

func (a *App) Submit(text string) {
	if a.submitAsync != nil {
		a.submitAsync(text)
		return
	}
	// Synchronous fallback (piped mode / tests): apply events to VM.
	ch, ok := a.SubmitPrompt(text)
	if !ok {
		a.Print("a generation is already running")
		return
	}
	for ev := range ch {
		a.VM.Apply(ev)
	}
}

func (a *App) ClearMessages()          { a.VM = NewViewModel() }
func (a *App) Exit()                   { a.exitReq = true }
func (a *App) NotImplemented(n string) { a.Print("/" + n + ": not implemented yet") }
func (a *App) SessionID() string       { return a.sessionID }

func (a *App) SetSessionTitle(title string) {
	a.Store.SetTitle(a.sessionID, title, time.Now().UnixMilli())
	a.sessionTitle = title
}

func (a *App) SessionTitle() string { return a.sessionTitle }

func (a *App) ThemeName() string { return a.themeName }

func (a *App) SetTheme(name string) bool {
	for _, n := range ThemeNames() {
		if n == name {
			a.themeName = name
			a.Theme = GetTheme(name)
			return true
		}
	}
	return false
}

func (a *App) ModelRef() string { return a.modelRef }

// PermMode returns the active permissions mode ("" → default).
func (a *App) PermMode() string {
	if a.permEngine == nil {
		return string(permissions.ModeDefault)
	}
	return string(a.permEngine.Cfg.Mode)
}

func (a *App) SetModel(ref string) {
	a.modelRef = ref
	a.Store.SetSessionMeta(a.sessionID, "", ref, "", 0)
}

func (a *App) CostAndTokens() (float64, int64, int64, int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cost, a.inTok, a.outTok, a.cacheTok
}

func (a *App) ListSessions() []SessionInfo {
	ss, err := a.Store.ListSessions(a.Root, 20, false)
	if err != nil {
		return nil
	}
	out := make([]SessionInfo, 0, len(ss))
	for _, s := range ss {
		out = append(out, SessionInfo{ID: s.ID, Title: s.Title})
	}
	return out
}

// NewSession creates a fresh session and switches the app to it.
func (a *App) NewSession() {
	a.mu.Lock()
	if a.running {
		a.mu.Unlock()
		a.Print("cannot start a new session while generation is running")
		return
	}
	a.mu.Unlock()
	sid := newID("sess")
	now := time.Now().UnixMilli()
	if _, err := a.Store.CreateSession(&schema.Session{
		ID: sid, ProjectDir: a.Root, TimeCreated: now, TimeUpdated: now,
	}); err != nil {
		a.Print("new session failed: " + err.Error())
		return
	}
	a.sessionID = sid
	a.sessionTitle = ""
	a.VM = NewViewModel()
	a.Print("new session " + sid)
}

func (a *App) ForkSession() error {
	base := ""
	if s, err := a.Store.GetSession(a.sessionID); err == nil {
		base = s.Title
	}
	title := store.SuggestForkTitle(base)
	newSID := newID("sess")
	if err := a.Store.ForkSession(a.sessionID, newSID, title); err != nil {
		return err
	}
	a.sessionID = newSID
	a.sessionTitle = title
	a.Print("forked to " + newSID)
	return nil
}

func (a *App) ExportTranscript(path string) error {
	msgs, err := a.Store.History(a.sessionID, false)
	if err != nil {
		return err
	}
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(string(m.Role) + ":\n")
		for _, p := range m.Parts {
			switch p.Type {
			case schema.PartText:
				b.WriteString(p.Text + "\n")
			case schema.PartToolCall:
				b.WriteString("  [tool] " + p.Tool + "\n")
			case schema.PartToolResult:
				b.WriteString("  [result] " + previewLine(p.Output, 200) + "\n")
			}
		}
		b.WriteString("\n")
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func (a *App) CompactSession() error {
	_, price, err := a.resolveProv(a.modelRef)
	if err != nil {
		return err
	}
	summarizerModel := a.Cfg.SmallModel.String()
	if ag, ok := a.Cfg.Agents["summarizer"]; ok && !ag.Model.IsZero() {
		summarizerModel = ag.Model.String()
	}
	_, err = compact.Compact(context.Background(), compact.Options{
		Store: a.Store, SessionID: a.sessionID, ContextWindow: price.ContextWindow,
		Summarizer: a.makeSummarizer(summarizerModel), Price: price,
	})
	return err
}

func (a *App) ToolNames() []string { return tools.NewRegistry().Names() }

func (a *App) SubagentNames() []string {
	defs := subagents.LoadAll(paths.GlobalConfigDir(), filepath.Join(a.Root, ".affer", "agents"))
	names := make([]string, 0, len(defs))
	for _, d := range defs {
		names = append(names, d.Name)
	}
	sort.Strings(names)
	return names
}

func (a *App) MCPServerNames() []string { return a.mcpNames }

func (a *App) HookDescriptions() []string {
	hs := parseConfigHooks(a.Cfg.Hooks)
	out := make([]string, 0, len(hs))
	for _, h := range hs {
		out = append(out, fmt.Sprintf("%s: %s", h.Event, h.Command))
	}
	return out
}

func (a *App) LSPServerNames() []string {
	names := make([]string, 0, len(a.Cfg.LSP))
	for name := range a.Cfg.LSP {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (a *App) ConfigSummary() string {
	return fmt.Sprintf("model %s  theme %s  autoCompact %v  data %s",
		a.modelRef, a.themeName, a.Cfg.AutoCompact, paths.DefaultDBPath(paths.DataDir()))
}

func (a *App) MemorySummary() string {
	files, err := a.memoryLoader()(a.Root)
	if err != nil || len(files) == 0 {
		return "no memory files loaded"
	}
	var b strings.Builder
	b.WriteString("memory files:\n")
	for _, f := range files {
		fmt.Fprintf(&b, "  [%s] %s\n", f.Source, f.Path)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func (a *App) CustomCommands() []string {
	names := make([]string, 0, len(a.Custom))
	for _, c := range a.Custom {
		names = append(names, c.Name)
	}
	return names
}

func (a *App) RunCustomCommand(name, args string) (string, bool) {
	cmd, ok := commands.Find(a.Custom, name)
	if !ok {
		return "", false
	}
	out, err := commands.Expand(cmd, commands.ExpandOptions{ProjectRoot: a.Root, Args: args})
	if err != nil {
		return "command expansion failed: " + err.Error(), true
	}
	return out, true
}
