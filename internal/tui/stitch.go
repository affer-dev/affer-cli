package tui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/affer-dev/affer/internal/schema"
)

// ToolRowState is the lifecycle state of one tool call row.
type ToolRowState string

const (
	ToolPending ToolRowState = "pending"
	ToolRunning ToolRowState = "running"
	ToolDone    ToolRowState = "done"
	ToolFailed  ToolRowState = "failed"
)

// ToolRow is the view-model for one tool call: icon + name + short arg
// summary, plus the collapsed result preview.
type ToolRow struct {
	CallID     string
	Tool       string
	Args       string
	State      ToolRowState
	Result     string
	FullResult string
	IsError    bool
	Expanded   bool
	owner      *MessageView
}

// ThinkingBlock is a collapsible reasoning block.
type ThinkingBlock struct {
	Text     string
	Expanded bool
	// buf accumulates streamed reasoning deltas so Text stays a cheap
	// zero-copy view of the builder's buffer instead of an O(n²) concat.
	buf strings.Builder
}

// MessageView is a rendered conversation entry.
type MessageView struct {
	ID        string
	Role      schema.Role // "user", "assistant" or "" for status/notice rows
	Text      string      // final/stitched text (assistant accumulates deltas)
	Usage     *schema.Usage
	ToolRows  []*ToolRow
	Thinking  *ThinkingBlock
	Interrupt bool // completion was aborted
	// textBuf accumulates streamed text deltas; Text mirrors buf.String()
	// (zero-copy) so each delta is O(delta) rather than O(message).
	textBuf strings.Builder
}

// ViewModel is the pure stitched state of the conversation.
type ViewModel struct {
	Messages     []*MessageView // ordered chronologically
	Status       schema.AgentPhase
	StatusDetail string
	Done         bool
	Error        string
	Notice       string

	// Cost/tokens accumulated across rounds (for /cost, /tokens).
	InputTokens, OutputTokens, CacheTokens int64
	PricingUnknown                         bool
	turnOutputTokens                       int64
	CompleteReason                         schema.CompletionReason

	// openAssistant indexes the in-flight assistant message, -1 if none.
	openAssistant  int
	noticeEmbedded bool
	rows           map[string]*ToolRow
}

// NewViewModel returns an empty view model.
func NewViewModel() *ViewModel {
	return &ViewModel{openAssistant: -1, rows: map[string]*ToolRow{}}
}

// AddNotice records a notice chronologically in Messages so subsequent
// assistant responses always appear below it at the bottom of the chat.
func (vm *ViewModel) AddNotice(msg string) {
	vm.Notice = msg
	if strings.TrimSpace(msg) == "" {
		vm.noticeEmbedded = false
		return
	}
	vm.closeAssistant()
	vm.Messages = append(vm.Messages, &MessageView{Role: "", Text: msg})
	vm.noticeEmbedded = true
}

// Stitch converts a slice of agent events into a view model (pure).
func Stitch(events []schema.AgentEvent) *ViewModel {
	vm := NewViewModel()
	for _, ev := range events {
		vm.Apply(ev)
	}
	return vm
}

// Apply folds one agent event into the view model.
func (vm *ViewModel) Apply(ev schema.AgentEvent) {
	switch ev.Type {
	case "user_message":
		vm.closeAssistant()
		vm.Error = "" // a new turn clears the previous error banner
		vm.Notice = ""
		vm.StatusDetail = ""
		vm.turnOutputTokens = 0
		vm.noticeEmbedded = false
		vm.Done = false
		// The UI applies its own user_message on submit; skip the
		// agent's duplicate echo of the same text.
		if n := len(vm.Messages); n > 0 && vm.Messages[n-1].Role == schema.RoleUser && vm.Messages[n-1].Text == ev.Text {
			return
		}
		vm.Messages = append(vm.Messages, &MessageView{Role: schema.RoleUser, Text: ev.Text})
	case "text_delta":
		vm.StatusDetail = ""
		m := vm.openOrNewAssistant()
		if ev.MessageID != "" && m.ID == "" {
			m.ID = ev.MessageID
		}
		if m.textBuf.Len() == 0 && m.Text != "" {
			m.textBuf.WriteString(m.Text)
		}
		m.textBuf.WriteString(ev.Text)
		m.Text = m.textBuf.String()
	case "reasoning_delta":
		vm.StatusDetail = ""
		m := vm.openOrNewAssistant()
		if ev.MessageID != "" && m.ID == "" {
			m.ID = ev.MessageID
		}
		if m.Thinking == nil {
			m.Thinking = &ThinkingBlock{}
		}
		if m.Thinking.buf.Len() == 0 && m.Thinking.Text != "" {
			m.Thinking.buf.WriteString(m.Thinking.Text)
		}
		m.Thinking.buf.WriteString(ev.Text)
		m.Thinking.Text = m.Thinking.buf.String()
	case "tool_start":
		vm.StatusDetail = ""
		// Keep consecutive parallel tool calls grouped in one message; only
		// start a new assistant block if the open one already holds text/thinking.
		if vm.openAssistant >= 0 && vm.openAssistant < len(vm.Messages) {
			cur := vm.Messages[vm.openAssistant]
			if cur.Text != "" || (cur.Thinking != nil && cur.Thinking.Text != "") {
				vm.closeAssistant()
			}
		}
		row := &ToolRow{CallID: ev.CallID, Tool: ev.Tool, Args: shortArgs(ev.Args), State: ToolRunning}
		vm.rows[ev.CallID] = row
		m := vm.openOrNewAssistant()
		if ev.MessageID != "" && m.ID == "" {
			m.ID = ev.MessageID
		}
		row.owner = m
		m.ToolRows = append(m.ToolRows, row)
	case "tool_result":
		row, ok := vm.rows[ev.CallID]
		if !ok {
			// Result without a start (e.g. replayed history): synthesize.
			row = &ToolRow{CallID: ev.CallID, Tool: ev.Tool, State: ToolPending}
			vm.rows[ev.CallID] = row
			m := vm.openOrNewAssistant()
			row.owner = m
			m.ToolRows = append(m.ToolRows, row)
		}
		row.Result = previewLine(ev.Output, 120)
		row.FullResult = ev.Output
		row.IsError = ev.IsError
		if ev.IsError {
			row.State = ToolFailed
		} else {
			row.State = ToolDone
		}
	case "round_end":
		if ev.Usage != nil {
			vm.PricingUnknown = vm.PricingUnknown || ev.Usage.PricingUnknown
			m := vm.assistantByID(ev.MessageID)
			if m != nil {
				m.Usage = ev.Usage
			}
			vm.InputTokens += int64(ev.Usage.Input)
			vm.OutputTokens += int64(ev.Usage.Output)
			vm.turnOutputTokens += int64(ev.Usage.Output)
			vm.CacheTokens += int64(ev.Usage.CacheRead)
		}
		vm.closeAssistant()
	case "status":
		vm.Status = ev.Status
		vm.StatusDetail = ev.Message
		if ev.Status == schema.PhaseDone {
			vm.Done = true
			vm.StatusDetail = ""
		}
	case "notice":
		vm.AddNotice(ev.Message)
	case "error":
		vm.StatusDetail = ""
		vm.Error = ev.Message
	case "compact":
		vm.AddNotice(ev.Message)
	case "complete":
		vm.Done = true
		vm.Status = schema.PhaseDone // clear the stale running/thinking status
		vm.StatusDetail = ""
		vm.CompleteReason = ev.Reason
		if ev.Reason == schema.CompleteAborted {
			if m := vm.openOrNewAssistant(); m != nil {
				m.Interrupt = true
			}
		}
		if ev.Message != "" && ev.Reason != schema.CompleteDone {
			vm.Error = ev.Message
		}
		vm.closeAssistant()
	}
}

func (vm *ViewModel) assistantByID(id string) *MessageView {
	if id != "" {
		for i := len(vm.Messages) - 1; i >= 0; i-- {
			if vm.Messages[i].Role == schema.RoleAssistant && vm.Messages[i].ID == id {
				return vm.Messages[i]
			}
		}
	}
	if vm.openAssistant >= 0 && vm.openAssistant < len(vm.Messages) {
		if m := vm.Messages[vm.openAssistant]; m.Role == schema.RoleAssistant {
			return m
		}
	}
	for i := len(vm.Messages) - 1; i >= 0; i-- {
		if vm.Messages[i].Role == schema.RoleAssistant {
			return vm.Messages[i]
		}
	}
	return nil
}

func (vm *ViewModel) openOrNewAssistant() *MessageView {
	// Only reuse the open assistant message if it is still the latest entry
	// in Messages; if a notice or other entry was appended after it, start a
	// fresh assistant entry at the bottom of the chat.
	if vm.openAssistant >= 0 && vm.openAssistant == len(vm.Messages)-1 {
		return vm.Messages[vm.openAssistant]
	}
	m := &MessageView{Role: schema.RoleAssistant}
	vm.Messages = append(vm.Messages, m)
	vm.openAssistant = len(vm.Messages) - 1
	return m
}

func (vm *ViewModel) closeAssistant() {
	if vm.openAssistant >= 0 {
		// Re-order tool rows into the message they belong to (already
		// appended there); just close the streaming window.
		vm.openAssistant = -1
	}
}

// LatestUserPrompt returns the last user message text ("" if none).
func (vm *ViewModel) LatestUserPrompt() string {
	for i := len(vm.Messages) - 1; i >= 0; i-- {
		if vm.Messages[i].Role == schema.RoleUser {
			return vm.Messages[i].Text
		}
	}
	return ""
}

// LatestAssistantText returns the final text of the last assistant
// message ("" if none) — used to collect subagent output.
func (vm *ViewModel) LatestAssistantText() string {
	for i := len(vm.Messages) - 1; i >= 0; i-- {
		if vm.Messages[i].Role == schema.RoleAssistant {
			return vm.Messages[i].Text
		}
	}
	return ""
}

// shortArgs renders a compact one-line summary of tool arguments.
func shortArgs(args any) string {
	if args == nil {
		return ""
	}
	m, ok := args.(map[string]any)
	if !ok {
		b, err := json.Marshal(args)
		if err != nil {
			return ""
		}
		return truncate(string(b), 60)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		v := m[k]
		switch tv := v.(type) {
		case string:
			s := strings.ReplaceAll(tv, "\n", "\\n")
			parts = append(parts, k+"="+truncate(s, 40))
		default:
			b, err := json.Marshal(v)
			if err != nil {
				continue
			}
			parts = append(parts, k+"="+truncate(string(b), 40))
		}
	}
	return truncate(strings.Join(parts, " "), 80)
}

func previewLine(s string, max int) string {
	s = strings.ReplaceAll(s, "\r", "")
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " …"
	}
	return truncate(strings.TrimSpace(s), max)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return string(r[:n])
	}
	return string(r[:n-1]) + "…"
}

func humanTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprintf("%d", n)
	}
}
