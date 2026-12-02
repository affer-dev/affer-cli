// Package schema holds the immutable domain contracts every other
// package communicates through: messages, parts, events, usage/cost math.
package schema

import "fmt"

// Role is a message author.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// PartType discriminates the Part union.
type PartType string

const (
	PartText PartType = "text"
	// PartContext is host-provided turn metadata, replayed to the model but
	// excluded from the user's visible prompt and assistant text.
	PartContext    PartType = "context"
	PartToolCall   PartType = "tool_call"
	PartToolResult PartType = "tool_result"
	PartFinish     PartType = "finish"
	PartReasoning  PartType = "reasoning"
	PartAttachment PartType = "attachment"
)

// FinishReason values for a "finish" part.
type FinishReason string

const (
	FinishEndTurn          FinishReason = "end_turn"
	FinishMaxTokens        FinishReason = "max_tokens"
	FinishToolUse          FinishReason = "tool_use"
	FinishCanceled         FinishReason = "canceled"
	FinishError            FinishReason = "error"
	FinishPermissionDenied FinishReason = "permission_denied"
)

// StopReason values for AiEvent "end".
type StopReason string

const (
	StopEndTurn   StopReason = "end_turn"
	StopToolUse   StopReason = "tool_use"
	StopMaxTokens StopReason = "max_tokens"
	StopOther     StopReason = "other"
	StopTruncated StopReason = "truncated"
)

// AgentPhase values for AgentEvent "status".
type AgentPhase string

const (
	PhaseThinking          AgentPhase = "thinking"
	PhaseTool              AgentPhase = "tool"
	PhaseGenerating        AgentPhase = "generating"
	PhaseWaitingPermission AgentPhase = "waiting-permission"
	PhaseDone              AgentPhase = "done"
	PhaseError             AgentPhase = "error"
)

// CompletionReason values for AgentEvent "complete".
type CompletionReason string

const (
	CompleteDone             CompletionReason = "done"
	CompleteAborted          CompletionReason = "aborted"
	CompleteError            CompletionReason = "error"
	CompleteMaxRounds        CompletionReason = "max_rounds"
	CompleteMaxTokens        CompletionReason = "max_tokens"
	CompletePermissionDenied CompletionReason = "permission_denied"
)

// ToolCallData holds either parsed args or the raw invalid JSON.
type ToolCallData struct {
	CallID       string `json:"callID"`
	Tool         string `json:"tool"`
	Args         any    `json:"args,omitempty"`
	InvalidArgs  string `json:"invalidArgs,omitempty"`
	ExtraContent any    `json:"extraContent,omitempty"`
}

// ToolResultData is a tool result payload.
type ToolResultData struct {
	CallID  string `json:"callID"`
	Output  string `json:"output"`
	IsError bool   `json:"isError"`
}

// FinishData marks the end of an assistant turn; never replayed to providers.
type FinishData struct {
	Reason FinishReason `json:"reason"`
	Time   int64        `json:"time"`
}

// AttachmentData references a file on disk; encoded to base64 at wire time.
type AttachmentData struct {
	Path string `json:"path"`
	Mime string `json:"mime"`
	Text string `json:"text,omitempty"`
}

// Part is the discriminated union of message content pieces.
type Part struct {
	ID           string       `json:"id"`
	Type         PartType     `json:"type"`
	Text         string       `json:"text,omitempty"`
	CallID       string       `json:"callID,omitempty"`
	Tool         string       `json:"tool,omitempty"`
	Args         any          `json:"args,omitempty"`
	InvalidArgs  string       `json:"invalidArgs,omitempty"`
	ExtraContent any          `json:"extraContent,omitempty"`
	Output       string       `json:"output,omitempty"`
	IsError      bool         `json:"isError,omitempty"`
	Reason       FinishReason `json:"reason,omitempty"`
	Time         int64        `json:"time,omitempty"`
	Path         string       `json:"path,omitempty"`
	Mime         string       `json:"mime,omitempty"`
}

// Message is one conversation entry with ordered parts.
type Message struct {
	ID          string `json:"id"`
	SessionID   string `json:"sessionID,omitempty"`
	Role        Role   `json:"role"`
	TimeCreated int64  `json:"timeCreated"`
	Parts       []Part `json:"parts"`
}

// ModelPrice is USD per 1M tokens plus metadata.
type ModelPrice struct {
	Input  float64 `json:"input"`
	Output float64 `json:"output"`
	// PricingUnknown distinguishes missing rates from verified free models.
	PricingUnknown      bool    `json:"pricingUnknown,omitempty"`
	CacheIn             float64 `json:"cacheIn,omitempty"`
	CacheOut            float64 `json:"cacheOut,omitempty"`
	ContextWindow       int     `json:"contextWindow,omitempty"`
	DefaultMaxTokens    int     `json:"defaultMaxTokens,omitempty"`
	CanReason           bool    `json:"canReason,omitempty"`
	SupportsAttachments bool    `json:"supportsAttachments,omitempty"`
}

// Usage is token accounting for one response.
type Usage struct {
	Input         int     `json:"input"`
	Output        int     `json:"output"`
	CacheCreation int     `json:"cacheCreation,omitempty"`
	CacheRead     int     `json:"cacheRead,omitempty"`
	Cost          float64 `json:"cost"`
	// PricingUnknown means Cost excludes usage whose rates are unverified.
	PricingUnknown bool `json:"pricingUnknown,omitempty"`
}

// ContextTokens includes cached reads and newly cached input: all of these
// occupy the context window even though they have different billing rates.
func (u Usage) ContextTokens() int {
	return u.Input + u.CacheRead + u.CacheCreation
}

// ComputeCost computes USD using the spec formula with rate fallbacks.
func (u Usage) ComputeCost(p ModelPrice) float64 {
	if p.PricingUnknown {
		return 0
	}
	in := u.Input
	out := u.Output
	cacheW := u.CacheCreation
	cacheR := u.CacheRead
	cacheWriteRate := p.CacheIn
	if cacheWriteRate == 0 {
		cacheWriteRate = p.Input * 1.25
	}
	cacheReadRate := p.CacheOut
	if cacheReadRate == 0 {
		cacheReadRate = p.Input * 0.10
	}
	return (float64(in)*p.Input + float64(out)*p.Output +
		float64(cacheW)*cacheWriteRate + float64(cacheR)*cacheReadRate) / 1e6
}

// AiEvent is one streaming event from a provider.
type AiEvent struct {
	Type         string     `json:"type"` // text_delta reasoning_delta tool_call usage end error
	Text         string     `json:"text,omitempty"`
	CallID       string     `json:"callID,omitempty"`
	Tool         string     `json:"tool,omitempty"`
	Args         any        `json:"args,omitempty"`
	InvalidArgs  string     `json:"invalidArgs,omitempty"`
	ExtraContent any        `json:"extraContent,omitempty"`
	Usage        *Usage     `json:"usage,omitempty"`
	StopReason   StopReason `json:"stopReason,omitempty"`
	Message      string     `json:"message,omitempty"`
	Status       int        `json:"status,omitempty"`
}

// AgentEvent is one event from the agent loop.
type AgentEvent struct {
	Type      string           `json:"type"`
	SessionID string           `json:"sessionID,omitempty"`
	MessageID string           `json:"messageID,omitempty"`
	Text      string           `json:"text,omitempty"`
	Status    AgentPhase       `json:"status,omitempty"`
	Tool      string           `json:"tool,omitempty"`
	CallID    string           `json:"callID,omitempty"`
	Args      any              `json:"args,omitempty"`
	Output    string           `json:"output,omitempty"`
	IsError   bool             `json:"isError,omitempty"`
	Reason    CompletionReason `json:"reason,omitempty"`
	Usage     *Usage           `json:"usage,omitempty"`
	Message   string           `json:"message,omitempty"`
}

// Session is the persistence-level session record.
type Session struct {
	ID                  string   `json:"id"`
	ParentID            string   `json:"parentID,omitempty"`
	ParentSessionID     string   `json:"parentSessionID,omitempty"`
	Title               string   `json:"title"`
	ProjectDir          string   `json:"projectDir"`
	TimeCreated         int64    `json:"timeCreated"`
	TimeUpdated         int64    `json:"timeUpdated"`
	SummaryMessageID    string   `json:"summaryMessageID,omitempty"`
	Model               string   `json:"model,omitempty"`
	PromptTokens        int64    `json:"promptTokens"`
	CompletionTokens    int64    `json:"completionTokens"`
	CacheReadTokens     int64    `json:"cacheReadTokens"`
	Cost                float64  `json:"cost"`
	PricingUnknown      bool     `json:"pricingUnknown,omitempty"`
	FinishedAt          int64    `json:"finishedAt,omitempty"`
	TodosJSON           string   `json:"todosJSON,omitempty"`
	LastInputTokens     int64    `json:"lastInputTokens"`
	SessionID           string   `json:"sessionID,omitempty"`
	ForkedFromID        string   `json:"forkedFromID,omitempty"`
	RolloutPath         string   `json:"rolloutPath,omitempty"`
	HistoryMode         string   `json:"historyMode,omitempty"`
	Source              string   `json:"source,omitempty"`
	Originator          string   `json:"originator,omitempty"`
	CLIVersion          string   `json:"cliVersion,omitempty"`
	FirstUserMessage    string   `json:"firstUserMessage,omitempty"`
	Preview             string   `json:"preview,omitempty"`
	Archived            bool     `json:"archived,omitempty"`
	ArchivedAt          int64    `json:"archivedAt,omitempty"`
	IsPinned            bool     `json:"isPinned,omitempty"`
	RecencyAt           int64    `json:"recencyAt,omitempty"`
	GitBranch           string   `json:"gitBranch,omitempty"`
	GitSHA              string   `json:"gitSHA,omitempty"`
	AgentRole           string   `json:"agentRole,omitempty"`
	AgentNickname       string   `json:"agentNickname,omitempty"`
	AgentDepth          int      `json:"agentDepth,omitempty"`
	Ephemeral           bool     `json:"ephemeral,omitempty"`
	PermissionMode      string   `json:"permissionMode,omitempty"`
	SessionAllowedTools []string `json:"sessionAllowedTools,omitempty"`
	HarnessVersion      string   `json:"harnessVersion,omitempty"`
}

// Snapshot is a checkpoint file snapshot.
type Snapshot struct {
	ID          string `json:"id"`
	SessionID   string `json:"sessionID"`
	MessageID   string `json:"messageID"`
	Path        string `json:"path"`
	Content     string `json:"content"`
	Version     string `json:"version"` // "initial", "initial:absent", "vN"
	TimeCreated int64  `json:"timeCreated"`
}

// NewTextPart builds a text part.
func NewTextPart(id, text string) Part {
	return Part{ID: id, Type: PartText, Text: text}
}

// Describe renders a short human label for a part.
func (p Part) Describe() string {
	switch p.Type {
	case PartText:
		return p.Text
	case PartToolCall:
		return fmt.Sprintf("%s(%s)", p.Tool, p.CallID)
	case PartToolResult:
		return p.Output
	case PartFinish:
		return string(p.Reason)
	case PartReasoning:
		return p.Text
	case PartAttachment:
		return p.Path
	}
	return ""
}
