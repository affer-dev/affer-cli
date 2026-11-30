// Package agent implements the core agent loop: session lifecycle,
// streaming rounds, tool execution with parallel read-only batches,
// permission/hook integration, auto-compaction and title generation.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/affer-dev/affer/internal/ai"
	"github.com/affer-dev/affer/internal/compact"
	afercontext "github.com/affer-dev/affer/internal/context"
	"github.com/affer-dev/affer/internal/eventbus"
	"github.com/affer-dev/affer/internal/harness"
	"github.com/affer-dev/affer/internal/hooks"
	"github.com/affer-dev/affer/internal/permissions"
	"github.com/affer-dev/affer/internal/schema"
	storepkg "github.com/affer-dev/affer/internal/store"
	"github.com/affer-dev/affer/internal/telemetry"
	"github.com/affer-dev/affer/internal/tools"
	"github.com/google/uuid"
)

// DefaultMaxRounds is the default per-session round limit.
const DefaultMaxRounds = 25

// Options configure an Agent.
type Options struct {
	// Model is the primary model reference ("provider/model-id").
	Model string
	// TitleModel is the model ref used for title generation; empty disables.
	TitleModel string
	MaxRounds  int
	MaxTokens  int
	// System is the explicit base system prompt override (memory is appended per round).
	System string
	// SystemAppend is appended immediately after the base prompt section.
	SystemAppend string
	// Harness provides an immutable Tier-1 prompt specification. Optional.
	Harness *harness.Spec
	// HarnessLoader resolves the live Tier-1 harness spec per turn; takes precedence over Harness.
	HarnessLoader func() *harness.Spec
	ProjectDir    string

	Store           *storepkg.Store
	Bus             *eventbus.Bus
	Hooks           []hooks.Hook
	Perm            *permissions.Engine
	Registry        *tools.Registry
	ResolveProvider func(modelRef string) (ai.Provider, schema.ModelPrice, error)

	// MemoryLoader loads the root memory hierarchy.
	MemoryLoader func(root string) ([]afercontext.MemoryFile, error)
	// SubtreeLoader lazily loads memory for a touched path.
	SubtreeLoader func(root, touchedPath string) []afercontext.MemoryFile
	// CompactSummarizer summarizes transcripts for compaction.
	CompactSummarizer compact.Summarizer

	AutoCompact bool
	IsSubagent  bool
	// SessionAllowedTools restricts exposed tools; empty = all.
	SessionAllowedTools []string

	// Ask prompts the user for interactive decisions (ask tool).
	Ask func(questions []tools.AskQuestion) ([]tools.AskAnswer, error)
	// AskPermission is the interactive permission prompt wired into Perm.
	AskPermission func(call permissions.ToolCall, preview string) (permissions.Tier, error)
	// Diagnostics gathers LSP diagnostics.
	Diagnostics func(path string) (string, error)
	// Task spawns a subagent; nil disables the task tool.
	Task func(description, prompt, agentName string) (string, error)
	// TaskWithParent spawns a subagent with parent session and turn lineage.
	TaskWithParent func(parentSessionID, parentTurnID, description, prompt, agentName string) (string, error)
	// OnBeforeFileWrite is called before mutating tools with the active
	// session ID (checkpoint hook).
	OnBeforeFileWrite func(sessionID, path string)
	// OnFileWrite is called after mutating tools with the active session ID
	// (checkpoint/LSP hook).
	OnFileWrite func(sessionID, path string)
	// Shells shares background shells across sessions; optional.
	Shells *tools.ShellTable
	// Telemetry records sanitized turn, provider, and failure signals; optional.
	Telemetry *telemetry.Recorder
	// SessionKind labels telemetry turns ("tui", "run", "serve", "subagent").
	SessionKind string
	// Ephemeral marks ephemeral sessions in telemetry records.
	Ephemeral bool
}

// Agent runs agent sessions.
type Agent struct {
	opts        Options
	cwd         *string
	shells      *tools.ShellTable
	permMu      sync.Mutex
	roundDenied bool
	mu          sync.Mutex
	active      map[string]bool

	subtreeMu sync.Mutex
	subtrees  map[string][]afercontext.MemoryFile
}

// New builds an Agent from options.
func New(opts Options) *Agent {
	if opts.MaxRounds <= 0 {
		opts.MaxRounds = DefaultMaxRounds
	}
	if opts.Registry == nil {
		opts.Registry = tools.NewRegistry()
	}
	cwd := opts.ProjectDir
	a := &Agent{
		opts:     opts,
		cwd:      &cwd,
		active:   map[string]bool{},
		subtrees: map[string][]afercontext.MemoryFile{},
	}
	// Shells is auto-initialized if nil so background shells persist across calls.
	if opts.Shells != nil {
		a.shells = opts.Shells
	} else {
		a.shells = tools.NewShellTable()
	}
	if opts.Perm != nil && opts.AskPermission != nil {
		permMu := &a.permMu
		denied := &a.roundDenied
		opts.Perm.AskFn = func(call permissions.ToolCall, preview string) (permissions.Tier, error) {
			permMu.Lock()
			defer permMu.Unlock()
			if *denied {
				return permissions.TierDeny, nil
			}
			tier, err := opts.AskPermission(call, preview)
			if err != nil || tier == permissions.TierDeny {
				*denied = true
			}
			return tier, err
		}
	}
	return a
}

// SetModel updates the primary model reference used on subsequent runs.
func (a *Agent) SetModel(model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.opts.Model = model
}

// RunSession runs one user prompt through the agent loop. Returns an
// event channel; the channel is closed when the session completes.
// Concurrent runs on the same session ID are rejected.
func (a *Agent) RunSession(ctx context.Context, sessionID, prompt string, attachments []schema.AttachmentData) (<-chan schema.AgentEvent, error) {
	a.mu.Lock()
	if a.active[sessionID] {
		a.mu.Unlock()
		return nil, fmt.Errorf("agent: session %s is already running", sessionID)
	}
	a.active[sessionID] = true
	a.mu.Unlock()

	ch := make(chan schema.AgentEvent, 1024)
	go func() {
		defer close(ch)
		defer func() {
			a.mu.Lock()
			delete(a.active, sessionID)
			a.mu.Unlock()
		}()
		a.run(ctx, ch, sessionID, prompt, attachments)
	}()
	return ch, nil
}

func effectiveHarness(opts Options) *harness.Spec {
	if opts.HarnessLoader != nil {
		if spec := opts.HarnessLoader(); spec != nil {
			return spec
		}
	}
	return opts.Harness
}

// --- helpers ---

func (a *Agent) emit(ch chan<- schema.AgentEvent, ev schema.AgentEvent) {
	if ev.SessionID == "" {
		// filled by caller
	}
	select {
	case ch <- ev:
	case <-time.After(30 * time.Second):
	}
}

func (a *Agent) publish(source, msg string) {
	if a.opts.Bus != nil {
		a.opts.Bus.PublishInfo(source, msg)
	}
}

func newID(prefix string) string {
	return prefix + "_" + uuid.NewString()
}

func newUUIDv7() string {
	if u, err := uuid.NewV7(); err == nil {
		return u.String()
	}
	return uuid.NewString()
}

func hookDispatch(ctx context.Context, a *Agent, ev hooks.Event, payload hooks.Payload) *hooks.Decision {
	if len(a.opts.Hooks) == 0 {
		return nil
	}
	return hooks.Dispatch(ctx, a.opts.Hooks, ev, payload, a.opts.ProjectDir)
}

// --- main loop ---

func (a *Agent) run(ctx context.Context, ch chan<- schema.AgentEvent, sessionID, prompt string, attachments []schema.AttachmentData) {
	a.mu.Lock()
	opts := a.opts
	a.mu.Unlock()
	store := opts.Store
	now := time.Now().UnixMilli()

	ev := func(e schema.AgentEvent) { e.SessionID = sessionID; a.emit(ch, e) }

	provider, price, err := opts.ResolveProvider(opts.Model)
	if err != nil {
		ev(schema.AgentEvent{Type: "error", Message: err.Error()})
		ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteError, Message: err.Error()})
		return
	}
	defer provider.Close()

	store.RepairTrailingToolCalls(sessionID, now)

	hookDispatch(ctx, a, hooks.SessionStart, hooks.Payload{Event: string(hooks.SessionStart), SessionID: sessionID})

	// UserPromptSubmit hook may block the prompt.
	if d := hookDispatch(ctx, a, hooks.UserPromptSubmit, hooks.Payload{Event: string(hooks.UserPromptSubmit), SessionID: sessionID, Prompt: prompt}); d != nil && d.Blocked {
		ev(schema.AgentEvent{Type: "notice", Message: "prompt blocked by UserPromptSubmit hook: " + d.Reason})
		ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteDone})
		return
	}

	spec := effectiveHarness(opts)
	harnessVersion := ""
	if spec != nil {
		harnessVersion = spec.Version
	}

	turnStart := time.Now()
	permModeStr := ""
	if opts.Perm != nil {
		permModeStr = string(opts.Perm.Mode())
	}
	var turnInTok, turnOutTok, turnCacheTok int64
	var turnCostUSD float64
	var turnRounds, turnToolCalls, turnToolErrors int
	finalReason := string(schema.CompleteError)

	turnID := newUUIDv7()
	turnStatus := "error"
	if store != nil {
		var dynTools []string
		for _, td := range a.toolDefs() {
			dynTools = append(dynTools, td.Name)
		}
		_ = store.BeginTurnWithContext(sessionID, storepkg.TurnOptions{
			TurnID:         turnID,
			UserInput:      prompt,
			Model:          opts.Model,
			Cwd:            opts.ProjectDir,
			HarnessVersion: harnessVersion,
			DynamicTools:   dynTools,
		})
	}
	defer func() {
		if store != nil {
			if ctx.Err() != nil {
				turnStatus = "aborted"
			}
			_ = store.CompleteTurn(sessionID, turnID, turnStatus)
		}
		if opts.Telemetry != nil {
			telStatus := finalReason
			if ctx.Err() != nil {
				telStatus = string(schema.CompleteAborted)
			}
			opts.Telemetry.RecordTurnUsage(telemetry.TurnUsageInput{
				SessionKind:    opts.SessionKind,
				Ephemeral:      opts.Ephemeral,
				ModelRef:       opts.Model,
				HarnessVersion: harnessVersion,
				PermissionMode: permModeStr,
				InputTokens:    turnInTok,
				OutputTokens:   turnOutTok,
				CacheTokens:    turnCacheTok,
				CostUSD:        turnCostUSD,
				DurationMs:     time.Since(turnStart).Milliseconds(),
				Rounds:         turnRounds,
				ToolCalls:      turnToolCalls,
				ToolErrors:     turnToolErrors,
				TurnStatus:     telStatus,
			})
		}
	}()

	// Persist the user message (text + attachment parts).
	parts := []schema.Part{{ID: newID("part"), Type: schema.PartText, Text: prompt}}
	for _, att := range attachments {
		parts = append(parts, schema.Part{ID: newID("part"), Type: schema.PartAttachment, Path: att.Path, Mime: att.Mime})
	}
	userMsg := &schema.Message{ID: newID("msg"), SessionID: sessionID, Role: schema.RoleUser, TimeCreated: time.Now().UnixMilli(), Parts: parts}
	if err := store.AppendMessage(userMsg); err != nil {
		ev(schema.AgentEvent{Type: "error", Message: err.Error()})
		ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteError, Message: err.Error()})
		return
	}
	ev(schema.AgentEvent{Type: "user_message", MessageID: userMsg.ID, Text: prompt})

	// Title generation (separate resolution; never reuses the primary
	// provider unless the refs are identical).
	var titleDone chan struct{}
	if opts.TitleModel != "" && opts.ResolveProvider != nil {
		if sess, err := store.GetSession(sessionID); err == nil && sess.Title == "" {
			titleDone = make(chan struct{})
			go func() {
				defer close(titleDone)
				title := GenerateTitle(context.Background(), opts.ResolveProvider, opts.TitleModel, prompt)
				if title != "" {
					_ = store.SetTitle(sessionID, title, time.Now().UnixMilli())
				}
			}()
		}
	}
	if titleDone != nil {
		defer func() {
			t := time.NewTimer(3 * time.Second)
			defer t.Stop()
			select {
			case <-titleDone:
			case <-t.C:
			case <-ctx.Done():
			}
		}()
	}

	// Memory is loaded once per session run.
	var memText string
	memoryLoaded := false

	maxTokens := opts.MaxTokens
	if maxTokens <= 0 {
		maxTokens = price.DefaultMaxTokens
		if maxTokens <= 0 {
			maxTokens = 8192
		}
	}

	modelID := opts.Model
	if _, mid := ai.ParseModelRef(opts.Model); mid != "" {
		modelID = mid
	}

	tctx := &tools.Context{
		Root:              opts.ProjectDir,
		SessionID:         sessionID,
		Cwd:               a.cwd,
		Ask:               opts.Ask,
		Diagnostics:       opts.Diagnostics,
		OnBeforeFileWrite: opts.OnBeforeFileWrite,
		OnFileWrite:       opts.OnFileWrite,
		OnFileTouch:       a.touchFile,
		Todos: func(todosJSON string) error {
			return store.SetSessionTodos(sessionID, todosJSON)
		},
		Shells: a.shells,
	}
	if !opts.IsSubagent {
		if opts.TaskWithParent != nil {
			tctx.Task = func(description, taskPrompt, agentName string) (string, error) {
				return opts.TaskWithParent(sessionID, turnID, description, taskPrompt, agentName)
			}
		} else {
			tctx.Task = opts.Task
		}
	}

	recovered413 := false
	invalidRounds := 0
	var contextTokens int64
	lastErrTool := ""
	errToolStreak := 0

	for round := 1; round <= opts.MaxRounds; round++ {
		if ctx.Err() != nil {
			turnStatus = "aborted"
			a.finishAborted(ctx, ch, sessionID, ev)
			return
		}
		turnRounds++
		roundStart := time.Now()
		retries := 0
		a.resetRoundDenied()
		ev(schema.AgentEvent{Type: "status", Status: schema.PhaseGenerating})

		// Load memory once; budget from the price's context window.
		if !memoryLoaded && opts.MemoryLoader != nil {
			memoryLoaded = true
			files, merr := opts.MemoryLoader(opts.ProjectDir)
			if merr == nil {
				budget := afercontext.ComputeContextBudget(price.ContextWindow, maxTokens)
				memText = afercontext.Render(files, budget)
			}
		}
		planMode := a.isPlanMode()
		var system string
		if spec != nil {
			system = spec.Compose(harness.ComposeOptions{
				Model:          opts.Model,
				PlanMode:       planMode,
				BaseOverride:   opts.System,
				Append:         opts.SystemAppend,
				IncludeDefault: true,
			})
		} else {
			system = harness.DefaultSpec().Compose(harness.ComposeOptions{
				Model:        opts.Model,
				PlanMode:     planMode,
				BaseOverride: opts.System,
				Append:       opts.SystemAppend,
			})
		}
		if memText != "" {
			if system != "" {
				system += "\n\n"
			}
			system += memText
		}
		if sub := a.renderSubtrees(); sub != "" {
			if system != "" {
				system += "\n\n"
			}
			system += sub
		}

		msgs, err := store.History(sessionID, false)
		if err != nil {
			ev(schema.AgentEvent{Type: "error", Message: err.Error()})
			ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteError, Message: err.Error()})
			return
		}

		req := ai.ChatRequest{
			Model:     modelID,
			Messages:  msgs,
			System:    system,
			Tools:     a.toolDefs(),
			MaxTokens: maxTokens,
			OnRetry: func(info ai.RetryInfo) {
				retries++
				waitStr := info.Wait.Round(100 * time.Millisecond).String()
				if info.Wait >= time.Second {
					waitStr = info.Wait.Round(time.Second).String()
				}
				msg := fmt.Sprintf("retrying (%s) in %s · attempt %d/%d", info.Reason, waitStr, info.Attempt, info.MaxAttempts)
				ev(schema.AgentEvent{Type: "status", Status: schema.PhaseGenerating, Message: msg})
			},
			OnStatus: func(msg string) {
				ev(schema.AgentEvent{Type: "status", Status: schema.PhaseGenerating, Message: msg})
			},
		}

		stream, err := provider.Chat(ctx, req)
		if err != nil {
			if ctx.Err() != nil {
				a.finishAborted(ctx, ch, sessionID, ev)
				return
			}
			opts.Telemetry.RecordProviderCall(telemetry.ProviderCallInput{
				ModelRef:   opts.Model,
				ErrorKind:  telemetry.ClassifyProviderErrorKind(0, err.Error()),
				RetryCount: retries,
				LatencyMs:  time.Since(roundStart).Milliseconds(),
			})
			ev(schema.AgentEvent{Type: "error", Message: err.Error()})
			ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteError, Message: err.Error()})
			return
		}

		var text strings.Builder
		var textExtra any
		type reasonChunk struct {
			text  string
			extra any
		}
		var reasoning []reasonChunk
		var calls []schema.ToolCallData
		var usage *schema.Usage
		stopReason := schema.StopEndTurn
		var errMsg string
		lastErrStatus := 0
		status413 := false
		curPhase := schema.PhaseGenerating

		for ae := range stream {
			switch ae.Type {
			case "text_delta":
				if curPhase != schema.PhaseGenerating {
					curPhase = schema.PhaseGenerating
					ev(schema.AgentEvent{Type: "status", Status: schema.PhaseGenerating})
				}
				text.WriteString(ae.Text)
				if ae.ExtraContent != nil {
					textExtra = ae.ExtraContent
				}
				ev(schema.AgentEvent{Type: "text_delta", Text: ae.Text})
			case "reasoning_delta":
				if ae.Text != "" || ae.ExtraContent != nil {
					reasoning = append(reasoning, reasonChunk{text: ae.Text, extra: ae.ExtraContent})
				}
				if ae.Text != "" {
					if curPhase != schema.PhaseThinking {
						curPhase = schema.PhaseThinking
						ev(schema.AgentEvent{Type: "status", Status: schema.PhaseThinking})
					}
					ev(schema.AgentEvent{Type: "reasoning_delta", Text: ae.Text})
				}
			case "tool_call":
				calls = append(calls, schema.ToolCallData{CallID: ae.CallID, Tool: ae.Tool, Args: ae.Args, InvalidArgs: ae.InvalidArgs, ExtraContent: ae.ExtraContent})
			case "usage":
				usage = ae.Usage
			case "end":
				stopReason = ae.StopReason
			case "error":
				if ae.Status != 0 {
					lastErrStatus = ae.Status
				}
				if ae.Status == 413 {
					status413 = true
				} else if errMsg == "" {
					errMsg = ae.Message
				}
			}
		}

		// Context exhausted: recover once, then retry the round.
		if status413 {
			opts.Telemetry.RecordProviderCall(telemetry.ProviderCallInput{
				ModelRef:   opts.Model,
				HTTPStatus: 413,
				ErrorKind:  "context_overflow",
				RetryCount: retries,
				LatencyMs:  time.Since(roundStart).Milliseconds(),
			})
			if recovered413 {
				msg := "context window exhausted again after recovery"
				ev(schema.AgentEvent{Type: "error", Message: msg})
				ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteError, Message: msg})
				return
			}
			recovered413 = true
			ev(schema.AgentEvent{Type: "notice", Message: "context exhausted; recovering context (keepLastUserTurn)"})
			summ := opts.CompactSummarizer
			if summ == nil {
				summ = func(context.Context, string) (string, error) { return "", nil }
			}
			_, cerr := compact.RecoverContext(ctx, compact.Options{
				Store: store, SessionID: sessionID, ContextWindow: price.ContextWindow,
				Summarizer: summ, Price: price,
			})
			if cerr != nil {
				ev(schema.AgentEvent{Type: "error", Message: "context recovery failed: " + cerr.Error()})
				ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteError, Message: cerr.Error()})
				return
			}
			continue // retry the round
		}
		if errMsg != "" {
			opts.Telemetry.RecordProviderCall(telemetry.ProviderCallInput{
				ModelRef:   opts.Model,
				HTTPStatus: lastErrStatus,
				ErrorKind:  telemetry.ClassifyProviderErrorKind(lastErrStatus, errMsg),
				RetryCount: retries,
				LatencyMs:  time.Since(roundStart).Milliseconds(),
			})
			opts.Telemetry.RecordFailureSignal(telemetry.FailureSignalInput{
				FailureClass:   "finish_error",
				ModelRef:       opts.Model,
				HarnessVersion: harnessVersion,
				PermissionMode: permModeStr,
				Signature:      "finish:error",
			})
			ev(schema.AgentEvent{Type: "error", Message: errMsg})
			ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteError, Message: errMsg})
			return
		}

		// Extract closed think tags outside fenced code blocks.
		cleanText, extracted := extractThinking(text.String())
		var allReason []reasonChunk
		for _, r := range extracted {
			if r != "" {
				allReason = append(allReason, reasonChunk{text: r})
			}
		}
		allReason = append(allReason, reasoning...)
		text.Reset()
		text.WriteString(cleanText)

		if len(calls) == 0 && strings.TrimSpace(cleanText) == "" && len(allReason) == 0 && stopReason == schema.StopTruncated {
			opts.Telemetry.RecordProviderCall(telemetry.ProviderCallInput{
				ModelRef:   opts.Model,
				ErrorKind:  "stream_drop",
				RetryCount: retries,
				LatencyMs:  time.Since(roundStart).Milliseconds(),
			})
			opts.Telemetry.RecordFailureSignal(telemetry.FailureSignalInput{
				FailureClass:   "finish_error",
				ModelRef:       opts.Model,
				HarnessVersion: harnessVersion,
				PermissionMode: permModeStr,
				Signature:      "finish:truncated",
			})
			msg := "response stream ended before producing output — try retrying or switch /model"
			ev(schema.AgentEvent{Type: "error", Message: msg})
			ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteError, Message: msg})
			return
		}

		opts.Telemetry.RecordProviderCall(telemetry.ProviderCallInput{
			ModelRef:   opts.Model,
			HTTPStatus: 200,
			ErrorKind:  "ok",
			RetryCount: retries,
			LatencyMs:  time.Since(roundStart).Milliseconds(),
		})

		// Persist the assistant turn atomically.
		var aparts []schema.Part
		if cleanText != "" {
			aparts = append(aparts, schema.Part{ID: newID("part"), Type: schema.PartText, Text: cleanText, ExtraContent: textExtra})
		}
		// Coalesce contiguous reasoning chunks while preserving signature ExtraContent.
		if len(allReason) > 0 {
			var rBuf strings.Builder
			var rExtra any
			for _, rc := range allReason {
				rBuf.WriteString(rc.text)
				if rc.extra != nil {
					rExtra = rc.extra
				}
			}
			if rBuf.Len() > 0 || rExtra != nil {
				aparts = append(aparts, schema.Part{ID: newID("part"), Type: schema.PartReasoning, Text: rBuf.String(), ExtraContent: rExtra})
			}
		}
		for _, c := range calls {
			aparts = append(aparts, schema.Part{ID: newID("part"), Type: schema.PartToolCall, CallID: c.CallID, Tool: c.Tool, Args: c.Args, InvalidArgs: c.InvalidArgs, ExtraContent: c.ExtraContent})
		}
		finishReason := schema.FinishEndTurn
		if len(calls) > 0 {
			finishReason = schema.FinishToolUse
		} else if stopReason == schema.StopMaxTokens {
			finishReason = schema.FinishMaxTokens
		}
		aparts = append(aparts, schema.Part{ID: newID("part"), Type: schema.PartFinish, Reason: finishReason, Time: time.Now().UnixMilli()})
		asstMsg := &schema.Message{ID: newID("msg"), SessionID: sessionID, Role: schema.RoleAssistant, TimeCreated: time.Now().UnixMilli(), Parts: aparts}
		if err := store.AppendMessage(asstMsg); err != nil {
			ev(schema.AgentEvent{Type: "error", Message: err.Error()})
			ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteError, Message: err.Error()})
			return
		}
		ev(schema.AgentEvent{Type: "round_end", MessageID: asstMsg.ID, Usage: usage})

		// Record usage for this round (updateLastInput=true).
		if usage != nil {
			roundCost := usage.ComputeCost(price)
			store.AddUsage(sessionID, int64(usage.Input), int64(usage.Output), int64(usage.CacheRead), roundCost, true)
			contextTokens = int64(usage.Input)
			turnInTok += int64(usage.Input)
			turnOutTok += int64(usage.Output)
			turnCacheTok += int64(usage.CacheRead)
			turnCostUSD += roundCost
		}

		if len(calls) == 0 {
			// Stop hook may continue the loop.
			if d := hookDispatch(ctx, a, hooks.Stop, hooks.Payload{Event: string(hooks.Stop), SessionID: sessionID, Prompt: cleanText}); d != nil && d.Blocked {
				opts.Telemetry.RecordFailureSignal(telemetry.FailureSignalInput{
					FailureClass:   "hook_block",
					ModelRef:       opts.Model,
					HarnessVersion: harnessVersion,
					PermissionMode: permModeStr,
					Signature:      "[Stop Hook Feedback]: " + d.Reason,
				})
				fb := &schema.Message{
					ID: newID("msg"), SessionID: sessionID, Role: schema.RoleUser,
					TimeCreated: time.Now().UnixMilli(),
					Parts:       []schema.Part{{ID: newID("part"), Type: schema.PartText, Text: "[Stop Hook Feedback]: " + d.Reason}},
				}
				store.AppendMessage(fb)
				ev(schema.AgentEvent{Type: "notice", Message: "[Stop Hook Feedback]: " + d.Reason})
				continue
			}

			// Auto-compact check.
			if usage != nil {
				contextTokens = int64(usage.Input)
			}
			if sess, err := store.GetSession(sessionID); err == nil && sess.LastInputTokens > contextTokens {
				contextTokens = sess.LastInputTokens
			}
			if opts.AutoCompact && !opts.IsSubagent && price.ContextWindow > 0 &&
				float64(contextTokens) >= compact.AUTO_COMPACT_THRESHOLD*float64(price.ContextWindow) && opts.CompactSummarizer != nil {
				ev(schema.AgentEvent{Type: "status", Status: schema.PhaseThinking})
				if _, cerr := compact.Compact(ctx, compact.Options{
					Store: store, SessionID: sessionID, ContextWindow: price.ContextWindow,
					Summarizer: opts.CompactSummarizer, SummarizerUsage: usage, Price: price,
				}); cerr != nil {
					ev(schema.AgentEvent{Type: "error", Message: "auto-compact failed: " + cerr.Error()})
				} else {
					ev(schema.AgentEvent{Type: "compact", Message: "session compacted"})
				}
			}

			if stopReason == schema.StopMaxTokens {
				turnStatus = "completed"
				finalReason = string(schema.CompleteMaxTokens)
				opts.Telemetry.RecordFailureSignal(telemetry.FailureSignalInput{
					FailureClass:   "finish_error",
					ModelRef:       opts.Model,
					HarnessVersion: harnessVersion,
					PermissionMode: permModeStr,
					Signature:      "finish:max_tokens",
				})
				msg := "generation truncated: max_tokens reached"
				ev(schema.AgentEvent{Type: "error", Message: msg})
				ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteMaxTokens, Message: msg})
				return
			}
			// Mark session finished.
			turnStatus = "completed"
			finalReason = string(schema.CompleteDone)
			store.SetSessionFinishedAt(sessionID, time.Now().UnixMilli())
			hookDispatch(ctx, a, hooks.SessionEnd, hooks.Payload{Event: string(hooks.SessionEnd), SessionID: sessionID})
			ev(schema.AgentEvent{Type: "status", Status: schema.PhaseDone})
			ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteDone})
			return
		}

		// --- tool execution round ---
		ev(schema.AgentEvent{Type: "status", Status: schema.PhaseTool})

		allInvalid := true
		for _, c := range calls {
			if c.InvalidArgs == "" {
				allInvalid = false
				break
			}
		}

		results := a.executeCalls(ctx, ch, sessionID, calls, tctx)

		// Feed results back as a user message.
		var rparts []schema.Part
		allDenied := len(results) > 0
		for _, r := range results {
			turnToolCalls++
			if r.isError {
				turnToolErrors++
				if r.failClass != "" {
					opts.Telemetry.RecordFailureSignal(telemetry.FailureSignalInput{
						FailureClass:   r.failClass,
						ModelRef:       opts.Model,
						Tool:           r.tool,
						HarnessVersion: harnessVersion,
						PermissionMode: permModeStr,
						Signature:      r.failSig,
					})
					if r.failClass == "tool_error" && r.tool != "" {
						if r.tool == lastErrTool {
							errToolStreak++
						} else {
							lastErrTool = r.tool
							errToolStreak = 1
						}
						if errToolStreak == 3 {
							opts.Telemetry.RecordFailureSignal(telemetry.FailureSignalInput{
								FailureClass:   "tool_loop",
								ModelRef:       opts.Model,
								Tool:           r.tool,
								HarnessVersion: harnessVersion,
								PermissionMode: permModeStr,
								Signature:      "consecutive_tool_errors:" + strings.ToLower(r.tool),
							})
						}
					}
				}
			} else if r.tool != "" && r.tool == lastErrTool {
				lastErrTool = ""
				errToolStreak = 0
			}
			rparts = append(rparts, schema.Part{ID: newID("part"), Type: schema.PartToolResult, CallID: r.callID, Tool: r.tool, Output: r.output, IsError: r.isError})
			if !r.denied {
				allDenied = false
			}
		}
		if len(results) == 0 {
			allDenied = false
		}
		resMsg := &schema.Message{ID: newID("msg"), SessionID: sessionID, Role: schema.RoleUser, TimeCreated: time.Now().UnixMilli(), Parts: rparts}
		if err := store.AppendMessage(resMsg); err != nil {
			ev(schema.AgentEvent{Type: "error", Message: err.Error()})
			ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteError, Message: err.Error()})
			return
		}

		if allInvalid {
			invalidRounds++
			if invalidRounds >= 3 {
				msg := "aborting: 3 consecutive rounds contained only invalid tool arguments"
				ev(schema.AgentEvent{Type: "error", Message: msg})
				ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteError, Message: msg})
				return
			}
		} else {
			invalidRounds = 0
		}

		if allDenied {
			turnStatus = "aborted"
			finalReason = string(schema.CompletePermissionDenied)
			store.SetSessionFinishedAt(sessionID, time.Now().UnixMilli())
			ev(schema.AgentEvent{Type: "complete", Reason: schema.CompletePermissionDenied, Message: "all tool calls in the round were denied"})
			return
		}
	}

	// Max rounds exhausted.
	turnStatus = "completed"
	finalReason = string(schema.CompleteMaxRounds)
	ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteMaxRounds, Message: "max rounds reached"})
}

func (a *Agent) finishAborted(ctx context.Context, ch chan<- schema.AgentEvent, sessionID string, ev func(schema.AgentEvent)) {
	a.opts.Store.RepairTrailingToolCalls(sessionID, time.Now().UnixMilli())
	ev(schema.AgentEvent{Type: "status", Status: schema.PhaseDone})
	ev(schema.AgentEvent{Type: "complete", Reason: schema.CompleteAborted, Message: "canceled"})
}

// --- tool execution ---

type execResult struct {
	callID           string
	tool             string
	output           string
	isError          bool
	denied           bool
	finishPermDenied bool
	failClass        string
	failSig          string
}

var parallelReadTools = map[string]bool{"read": true, "glob": true, "grep": true, "ls": true}

func (a *Agent) isToolAllowed(name string) bool {
	if len(a.opts.SessionAllowedTools) == 0 {
		return true
	}
	for _, t := range a.opts.SessionAllowedTools {
		if t == name {
			return true
		}
	}
	return false
}

func (a *Agent) isPlanMode() bool {
	return a.opts.Perm != nil && a.opts.Perm.IsPlanMode()
}

func (a *Agent) toolDefs() []ai.ToolDef {
	planMode := a.isPlanMode()
	var out []ai.ToolDef
	for _, d := range a.opts.Registry.Defs() {
		if !a.isToolAllowed(d.Name) {
			continue
		}
		if planMode && !permissions.IsReadOnly(d.Name) {
			continue
		}
		out = append(out, ai.ToolDef{Name: d.Name, Description: d.Description, Parameters: d.Params})
	}
	return out
}

// executeCalls runs one round of tool calls, parallelizing read-only
// batches (cap 4) and task batches (cap 3), running everything else
// sequentially.
func (a *Agent) executeCalls(ctx context.Context, ch chan<- schema.AgentEvent, sessionID string, calls []schema.ToolCallData, tctx *tools.Context) []execResult {
	ev := func(e schema.AgentEvent) { e.SessionID = sessionID; a.emit(ch, e) }

	allRead := len(calls) > 0
	allTask := len(calls) > 0
	for _, c := range calls {
		if !parallelReadTools[c.Tool] {
			allRead = false
		}
		if c.Tool != "task" {
			allTask = false
		}
	}

	results := make([]execResult, len(calls))
	if allRead && len(calls) > 1 {
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for i := range calls {
			wg.Add(1)
			sem <- struct{}{}
			go func(i int) {
				defer wg.Done()
				defer func() { <-sem }()
				results[i] = a.executeOne(ctx, ch, sessionID, calls[i], tctx, ev)
			}(i)
		}
		wg.Wait()
	} else if allTask && len(calls) > 1 {
		sem := make(chan struct{}, 3)
		var wg sync.WaitGroup
		for i := range calls {
			wg.Add(1)
			sem <- struct{}{}
			go func(i int) {
				defer wg.Done()
				defer func() { <-sem }()
				results[i] = a.executeOne(ctx, ch, sessionID, calls[i], tctx, ev)
			}(i)
		}
		wg.Wait()
	} else {
		for i := range calls {
			results[i] = a.executeOne(ctx, ch, sessionID, calls[i], tctx, ev)
		}
	}
	return results
}

func (a *Agent) executeOne(ctx context.Context, ch chan<- schema.AgentEvent, sessionID string, call schema.ToolCallData, tctx *tools.Context, ev func(schema.AgentEvent)) execResult {
	argsMap, _ := call.Args.(map[string]any)
	ev(schema.AgentEvent{Type: "tool_start", Tool: call.Tool, CallID: call.CallID, Args: call.Args})

	if !a.isToolAllowed(call.Tool) {
		out := fmt.Sprintf("[permission denied]: tool %q not in session allowed tools", call.Tool)
		ev(schema.AgentEvent{Type: "tool_result", Tool: call.Tool, CallID: call.CallID, Output: out, IsError: true})
		return execResult{callID: call.CallID, tool: call.Tool, output: out, isError: true, denied: true, finishPermDenied: true, failClass: "permission_denial", failSig: out}
	}

	// PreToolUse hook may block.
	if d := hookDispatch(ctx, a, hooks.PreToolUse, hooks.Payload{Event: string(hooks.PreToolUse), ToolName: call.Tool, SessionID: sessionID, Args: argsMap}); d != nil && d.Blocked {
		out := "[PreToolUse Hook Blocked]: " + d.Reason
		ev(schema.AgentEvent{Type: "tool_result", Tool: call.Tool, CallID: call.CallID, Output: out, IsError: true})
		return execResult{callID: call.CallID, tool: call.Tool, output: out, isError: true, failClass: "hook_block", failSig: out}
	}

	// Permission evaluation (AskFn inside the engine is serialized via
	// the wrapped AskFn; an interactive denial cancels the rest of the round,
	// whereas plan mode blocks mutating tools without canceling allowed read-only calls).
	if a.opts.Perm != nil {
		if a.roundDeniedLocked() {
			out := "[permission denied]: another call in this round was denied"
			ev(schema.AgentEvent{Type: "tool_result", Tool: call.Tool, CallID: call.CallID, Output: out, IsError: true})
			return execResult{callID: call.CallID, tool: call.Tool, output: out, isError: true, denied: true, failClass: "plan_mode_denial", failSig: out}
		}
		d := a.opts.Perm.Evaluate(permissions.ToolCall{Tool: call.Tool, Args: argsMap}, previewFor(call))
		if d.Tier == permissions.TierDeny || d.Tier == permissions.TierAsk {
			cls := "permission_denial"
			if a.isPlanMode() {
				cls = "plan_mode_denial"
			} else {
				a.setRoundDenied()
			}
			out := "[permission denied]: " + d.Reason
			ev(schema.AgentEvent{Type: "tool_result", Tool: call.Tool, CallID: call.CallID, Output: out, IsError: true})
			return execResult{callID: call.CallID, tool: call.Tool, output: out, isError: true, denied: true, finishPermDenied: true, failClass: cls, failSig: out}
		}
	}

	res := a.runTool(ctx, tctx, call)

	// PostToolUse hook (non-blocking).
	hookDispatch(ctx, a, hooks.PostToolUse, hooks.Payload{Event: string(hooks.PostToolUse), ToolName: call.Tool, SessionID: sessionID, Args: argsMap})

	ev(schema.AgentEvent{Type: "tool_result", Tool: call.Tool, CallID: call.CallID, Output: res.Output, IsError: res.IsErr})
	var failClass, failSig string
	if res.IsErr {
		if call.InvalidArgs != "" {
			failClass = "invalid_tool_args"
			failSig = "invalid_json_args:" + strings.ToLower(call.Tool)
		} else {
			failClass = "tool_error"
			failSig = res.Output
		}
	}
	return execResult{callID: call.CallID, tool: call.Tool, output: res.Output, isError: res.IsErr, failClass: failClass, failSig: failSig}
}

func previewFor(call schema.ToolCallData) string {
	if m, ok := call.Args.(map[string]any); ok {
		if c, ok := m["content"].(string); ok {
			return c
		}
		if t, ok := m["newText"].(string); ok {
			return t
		}
		if t, ok := m["new_string"].(string); ok {
			return t
		}
	}
	return ""
}

func (a *Agent) runTool(ctx context.Context, tctx *tools.Context, call schema.ToolCallData) tools.Result {
	raw := ""
	if call.InvalidArgs != "" {
		raw = call.InvalidArgs
	} else if call.Args != nil {
		if b, err := json.Marshal(call.Args); err == nil {
			raw = string(b)
		}
	}

	if call.InvalidArgs != "" {
		return tools.Result{
			IsErr:  true,
			Output: "invalid JSON arguments for " + call.Tool + " (emit one valid JSON object per tool call): " + call.InvalidArgs,
		}
	}

	// Lazy-load subtree memory for path-like args.
	if m, ok := call.Args.(map[string]any); ok {
		if p, ok := m["path"].(string); ok && p != "" {
			a.touchFile(p)
		}
	}
	return a.opts.Registry.Run(tctx, call.Tool, raw)
}

func (a *Agent) touchFile(path string) {
	if a.opts.SubtreeLoader == nil {
		return
	}
	a.subtreeMu.Lock()
	if _, ok := a.subtrees[path]; ok {
		a.subtreeMu.Unlock()
		return
	}
	files := a.opts.SubtreeLoader(a.opts.ProjectDir, path)
	a.subtrees[path] = files
	a.subtreeMu.Unlock()
	a.publish("agent", "lazy-loaded subtree memory for "+path)
}

func (a *Agent) renderSubtrees() string {
	a.subtreeMu.Lock()
	defer a.subtreeMu.Unlock()
	var b strings.Builder
	for _, files := range a.subtrees {
		for _, f := range files {
			b.WriteString("<!-- subtree: " + f.Path + " -->\n" + f.Content + "\n\n")
		}
	}
	return strings.TrimSpace(b.String())
}

// --- round-denied coordination (serialized with AskFn) ---

func (a *Agent) setRoundDenied() {
	a.permMu.Lock()
	a.roundDenied = true
	a.permMu.Unlock()
}

func (a *Agent) roundDeniedLocked() bool {
	a.permMu.Lock()
	defer a.permMu.Unlock()
	return a.roundDenied
}

func (a *Agent) resetRoundDenied() {
	a.permMu.Lock()
	a.roundDenied = false
	a.permMu.Unlock()
}

// --- think-tag extraction ---

var thinkTagNames = []string{"think", "thinking", "thought"}

// extractThinking pulls closed <think>/<thinking>/<thought> blocks out
// of text into reasoning parts, but only outside fenced code blocks.
// Unclosed tags are left in the text.
func extractThinking(text string) (string, []string) {
	fences := fenceIntervals(text)
	type span struct {
		start, end int
		body       string
	}
	var spans []span
	// Go RE2 has no backreferences; match each tag name literally so the
	// closing tag always matches the opening one.
	for _, name := range thinkTagNames {
		re := regexp.MustCompile(`(?s)<` + name + `>(.*?)</` + name + `>`)
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			if inAny(fences, m[0]) {
				continue // inside a code fence: keep verbatim
			}
			spans = append(spans, span{m[0], m[1], strings.TrimSpace(text[m[2]:m[3]])})
		}
	}
	if len(spans) == 0 {
		return text, nil
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	var reasoning []string
	var b strings.Builder
	last := 0
	for _, s := range spans {
		if s.start < last {
			continue
		}
		reasoning = append(reasoning, s.body)
		b.WriteString(text[last:s.start])
		last = s.end
	}
	b.WriteString(text[last:])
	return strings.TrimSpace(b.String()), reasoning
}

// fenceIntervals returns byte ranges of ``` fenced code blocks.
func fenceIntervals(text string) [][2]int {
	var out [][2]int
	var start = -1
	offset := 0
	for _, line := range strings.SplitAfter(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if start < 0 {
				start = offset
			} else {
				out = append(out, [2]int{start, offset + len(line)})
				start = -1
			}
		}
		offset += len(line)
	}
	if start >= 0 {
		out = append(out, [2]int{start, len(text)})
	}
	return out
}

func inAny(ranges [][2]int, pos int) bool {
	for _, r := range ranges {
		if pos >= r[0] && pos < r[1] {
			return true
		}
	}
	return false
}

// --- title generation ---

// GenerateTitle produces a short conversation title from the first user
// prompt using the title model's own provider (resolved separately via
// factory), with a 3-second deadline. Returns "" on any failure.
func GenerateTitle(ctx context.Context, factory func(modelRef string) (ai.Provider, schema.ModelPrice, error), model, firstPrompt string) string {
	if factory == nil || model == "" || strings.TrimSpace(firstPrompt) == "" {
		return ""
	}
	tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	provider, _, err := factory(model)
	if err != nil {
		return ""
	}
	defer provider.Close()
	providerName, modelID := ai.ParseModelRef(model)
	if modelID == "" {
		return ""
	}
	_ = providerName
	stream, err := provider.Chat(tctx, ai.ChatRequest{
		Model:  modelID,
		System: "You generate concise chat session titles. Reply with the title only: max 6 words, no quotes, no punctuation at the end.",
		Messages: []schema.Message{{
			ID: newID("msg"), Role: schema.RoleUser, TimeCreated: time.Now().UnixMilli(),
			Parts: []schema.Part{{ID: newID("part"), Type: schema.PartText, Text: firstPrompt}},
		}},
		MaxTokens: 32,
	})
	if err != nil {
		return ""
	}
	var b strings.Builder
	for ae := range stream {
		if ae.Type == "text_delta" {
			b.WriteString(ae.Text)
		}
	}
	title := strings.TrimSpace(b.String())
	title = strings.Trim(title, "\"'` \t\n.")
	title = strings.ReplaceAll(title, "\n", " ")
	if len(title) > 80 {
		title = title[:80]
	}
	return title
}
