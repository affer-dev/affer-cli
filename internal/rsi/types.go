// Package rsi implements Phase 1 of affer's harness Recursive Self-Improvement:
// read-only failure harvesting from SQLite session history into a persistent
// Self-Improvement Memory (SIM) ledger.
package rsi

// FailureClass categorizes harness friction observed in session transcripts.
type FailureClass string

const (
	FailurePlanModeDenial   FailureClass = "plan_mode_denial"
	FailurePermissionDenial FailureClass = "permission_denial"
	FailureInvalidToolArgs  FailureClass = "invalid_tool_args"
	FailureToolError        FailureClass = "tool_error"
	FailureToolLoop         FailureClass = "tool_loop"
	FailureHookBlock        FailureClass = "hook_block"
	FailureFinishError      FailureClass = "finish_error"
)

// EntryStatus tracks lifecycle progression of a SIM entry.
const (
	StatusOpen     = "open"
	StatusProposed = "proposed"
	StatusVerified = "verified"
	StatusPruned   = "pruned"
)

// IsValidStatus reports whether s is a supported SIM entry lifecycle state.
func IsValidStatus(s string) bool {
	switch s {
	case StatusOpen, StatusProposed, StatusVerified, StatusPruned:
		return true
	}
	return false
}

// Signal is one raw failure or friction event extracted from a session turn.
type Signal struct {
	EvidenceID     string       `json:"evidenceID"`
	SessionID      string       `json:"sessionID"`
	ProjectDir     string       `json:"projectDir,omitempty"`
	Model          string       `json:"model,omitempty"`
	ModelFamily    string       `json:"modelFamily,omitempty"`
	HarnessVersion string       `json:"harnessVersion,omitempty"`
	PermissionMode string       `json:"permissionMode,omitempty"`
	Class          FailureClass `json:"class"`
	Tool           string       `json:"tool,omitempty"`
	MessageID      string       `json:"messageID,omitempty"`
	CallID         string       `json:"callID,omitempty"`
	Signature      string       `json:"signature"`
	Summary        string       `json:"summary"`
	TraceExcerpt   string       `json:"traceExcerpt,omitempty"`
	TargetLayer    string       `json:"targetLayer"`
	Hypothesis     string       `json:"hypothesis"`
	Timestamp      int64        `json:"timestamp"`
}

// SIMEntry is one deduplicated cluster in Self-Improvement Memory (SIM).
type SIMEntry struct {
	ID             string       `json:"id"`
	Key            string       `json:"key"`
	FailureClass   FailureClass `json:"failureClass"`
	ModelFamily         string       `json:"modelFamily,omitempty"`
	ModelsSeen          []string     `json:"modelsSeen,omitempty"`
	HarnessVersion      string       `json:"harnessVersion,omitempty"`
	HarnessVersionsSeen []string     `json:"harnessVersionsSeen,omitempty"`
	Tool                string       `json:"tool,omitempty"`
	PermissionMode string       `json:"permissionMode,omitempty"`
	ModesSeen      []string     `json:"modesSeen,omitempty"`
	Signature      string       `json:"signature"`
	ProblemSummary string       `json:"problemSummary"`
	SampleTrace    string       `json:"sampleTrace,omitempty"`
	TargetLayer    string       `json:"targetLayer"`
	Hypothesis     string       `json:"hypothesis"`
	Status         string       `json:"status"`
	Occurrences    int          `json:"occurrences"`
	SessionIDs     []string     `json:"sessionIDs,omitempty"`
	EvidenceIDs    []string     `json:"evidenceIDs,omitempty"`
	FirstSeenAt    int64        `json:"firstSeenAt"`
	LastSeenAt     int64        `json:"lastSeenAt"`
}

// FilterOptions narrows SIM entries returned by Ledger.Entries.
type FilterOptions struct {
	Class       FailureClass
	ModelFamily string
	Status      string
	Limit       int
}

// HarvestOptions configures how HarvestStore scans SQLite sessions.
type HarvestOptions struct {
	ProjectDir      string
	AllProjects     bool
	IncludeArchived bool
	Limit           int
	SinceMs         int64
}

// HarvestReport summarizes one failure-harvesting pass over the store.
type HarvestReport struct {
	SessionsScanned     int                  `json:"sessionsScanned"`
	SessionsWithSignals int                  `json:"sessionsWithSignals"`
	SignalsFound        int                  `json:"signalsFound"`
	EntriesCreated      int                  `json:"entriesCreated"`
	EntriesUpdated      int                  `json:"entriesUpdated"`
	TotalLedgerEntries  int                  `json:"totalLedgerEntries"`
	LedgerPath          string               `json:"ledgerPath,omitempty"`
	ClassCounts         map[FailureClass]int `json:"classCounts,omitempty"`
	TopEntries          []SIMEntry           `json:"topEntries,omitempty"`
}
