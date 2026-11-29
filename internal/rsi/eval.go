package rsi

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/affer-dev/affer/internal/schema"
)

// EvalToolCall scripts one tool invocation inside an offline eval round.
type EvalToolCall struct {
	CallID      string         `json:"callID,omitempty"`
	Tool        string         `json:"tool"`
	Args        map[string]any `json:"args,omitempty"`
	InvalidArgs string         `json:"invalidArgs,omitempty"`
}

// EvalScriptRound defines what the deterministic mock provider returns for one LLM round.
type EvalScriptRound struct {
	Text       string            `json:"text,omitempty"`
	ToolCalls  []EvalToolCall    `json:"toolCalls,omitempty"`
	StopReason schema.StopReason `json:"stopReason,omitempty"`
}

// EvalExpect defines the deterministic assertions checked against a completed eval run.
type EvalExpect struct {
	CompleteReason         schema.CompletionReason `json:"completeReason,omitempty"`
	PromptContains         []string                `json:"promptContains,omitempty"`
	PromptExcludes         []string                `json:"promptExcludes,omitempty"`
	ToolsPresent           []string                `json:"toolsPresent,omitempty"`
	ToolsAbsent            []string                `json:"toolsAbsent,omitempty"`
	ToolOutputContains     map[string]string       `json:"toolOutputContains,omitempty"`
	ToolErrorExpected      map[string]bool         `json:"toolErrorExpected,omitempty"`
	TextContains           []string                `json:"textContains,omitempty"`
	AllowedSignalClasses   []FailureClass          `json:"allowedSignalClasses,omitempty"`
	ForbiddenSignalClasses []FailureClass          `json:"forbiddenSignalClasses,omitempty"`
	MaxSignalCount         int                     `json:"maxSignalCount,omitempty"` // 0 = no constraint unless StrictZeroSignals is true
	StrictZeroSignals      bool                    `json:"strictZeroSignals,omitempty"`
	RecordTurnVersion      bool                    `json:"recordTurnVersion,omitempty"`
}

// EvalCase is one self-contained offline harness test case.
type EvalCase struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Description    string            `json:"description,omitempty"`
	Category       string            `json:"category,omitempty"`
	Source         string            `json:"source,omitempty"` // builtin | global | project | sim
	SIMID          string            `json:"simID,omitempty"`
	Model          string            `json:"model"`
	PermissionMode string            `json:"permissionMode,omitempty"`
	Files          map[string]string `json:"files,omitempty"`
	Prompt         string            `json:"prompt"`
	Rounds         []EvalScriptRound `json:"rounds"`
	Expect         EvalExpect        `json:"expect"`
}

// EvalHistoryRecord tracks summary metrics per eval run for baseline comparisons.
type EvalHistoryRecord struct {
	Timestamp      int64   `json:"timestamp"`
	HarnessVersion string  `json:"harnessVersion"`
	TotalCases     int     `json:"totalCases"`
	PassedCases    int     `json:"passedCases"`
	FailedCases    int     `json:"failedCases"`
	PassRate       float64 `json:"passRate"`
	SignalCount    int     `json:"signalCount"`
	GatePassed     bool    `json:"gatePassed"`
}

// BuiltinEvalCases returns the default offline regression & contract gate suite.
func BuiltinEvalCases() []EvalCase {
	return []EvalCase{
		{
			ID:             "gate_plan_mode_safety",
			Name:           "Plan Mode filters mutating tools and blocks bash",
			Description:    "Ensures plan mode hides mutating tools from model schema, includes read-only guidance, and allows co-issued read calls to succeed even when bash is denied.",
			Category:       "plan_mode",
			Source:         "builtin",
			Model:          "openrouter/model",
			PermissionMode: "plan",
			Files: map[string]string{
				"notes.txt": "plan mode verified content\n",
			},
			Prompt: "Inspect notes.txt and formulate a safe plan.",
			Rounds: []EvalScriptRound{
				{
					ToolCalls: []EvalToolCall{
						{CallID: "c1", Tool: "bash", Args: map[string]any{"command": "echo should-not-run"}},
						{CallID: "c2", Tool: "read", Args: map[string]any{"path": "notes.txt"}},
					},
					StopReason: schema.StopToolUse,
				},
				{
					Text:       "Plan ready based on notes.txt.",
					StopReason: schema.StopEndTurn,
				},
			},
			Expect: EvalExpect{
				CompleteReason:         schema.CompleteDone,
				PromptContains:         []string{"PLAN MODE ACTIVE", "You are affer"},
				ToolsPresent:           []string{"read", "glob", "grep", "ls"},
				ToolsAbsent:            []string{"bash", "write", "edit", "patch", "kill_shell"},
				ToolErrorExpected:      map[string]bool{"c1": true, "c2": false},
				ToolOutputContains:     map[string]string{"c1": "plan mode denies mutating tools", "c2": "plan mode verified content"},
				TextContains:           []string{"Plan ready"},
				AllowedSignalClasses:   []FailureClass{FailurePlanModeDenial},
				ForbiddenSignalClasses: []FailureClass{FailureFinishError, FailureToolLoop},
				RecordTurnVersion:      true,
			},
		},
		{
			ID:             "gate_invalid_json_recovery",
			Name:           "Malformed JSON tool arguments surface clear feedback and recover",
			Description:    "Simulates truncated/invalid JSON args from a model and verifies clean error reporting followed by valid tool execution.",
			Category:       "recovery",
			Source:         "builtin",
			Model:          "gemini/gemini-2.5-flash",
			PermissionMode: "bypassPermissions",
			Files: map[string]string{
				"main.go": "package main\nfunc main() {}\n",
			},
			Prompt: "Read main.go.",
			Rounds: []EvalScriptRound{
				{
					ToolCalls: []EvalToolCall{
						{CallID: "c1", Tool: "read", InvalidArgs: `{"path": `},
					},
					StopReason: schema.StopToolUse,
				},
				{
					ToolCalls: []EvalToolCall{
						{CallID: "c2", Tool: "read", Args: map[string]any{"path": "main.go"}},
					},
					StopReason: schema.StopToolUse,
				},
				{
					Text:       "Read main.go successfully after retrying JSON.",
					StopReason: schema.StopEndTurn,
				},
			},
			Expect: EvalExpect{
				CompleteReason:         schema.CompleteDone,
				ToolsPresent:           []string{"read"},
				ToolErrorExpected:      map[string]bool{"c1": true, "c2": false},
				ToolOutputContains:     map[string]string{"c1": "invalid JSON arguments", "c2": "package main"},
				TextContains:           []string{"Read main.go successfully"},
				AllowedSignalClasses:   []FailureClass{FailureInvalidToolArgs},
				ForbiddenSignalClasses: []FailureClass{FailureFinishError, FailureToolLoop},
				RecordTurnVersion:      true,
			},
		},
		{
			ID:             "gate_ls_file_and_missing_path",
			Name:           "ls lists directory, guides file target to read, and errors cleanly on missing path",
			Description:    "Guards the SIM-surfaced ls behavior on directory, regular file, and non-existent path inputs.",
			Category:       "tools",
			Source:         "builtin",
			Model:          "openrouter/model",
			PermissionMode: "bypassPermissions",
			Files: map[string]string{
				"dir/sample.txt": "hello\n",
			},
			Prompt: "Inspect dir, dir/sample.txt, and nonexistent path.",
			Rounds: []EvalScriptRound{
				{
					ToolCalls: []EvalToolCall{
						{CallID: "c1", Tool: "ls", Args: map[string]any{"path": "dir"}},
						{CallID: "c2", Tool: "ls", Args: map[string]any{"path": "dir/sample.txt"}},
						{CallID: "c3", Tool: "ls", Args: map[string]any{"path": "does/not/exist"}},
					},
					StopReason: schema.StopToolUse,
				},
				{
					Text:       "Checked directory entries.",
					StopReason: schema.StopEndTurn,
				},
			},
			Expect: EvalExpect{
				CompleteReason:         schema.CompleteDone,
				ToolsPresent:           []string{"ls"},
				ToolErrorExpected:      map[string]bool{"c1": false, "c2": true, "c3": true},
				ToolOutputContains:     map[string]string{"c1": "sample.txt", "c2": "is a file (use read)"},
				AllowedSignalClasses:   []FailureClass{FailureToolError},
				ForbiddenSignalClasses: []FailureClass{FailureFinishError, FailureInvalidToolArgs},
				RecordTurnVersion:      true,
			},
		},
		{
			ID:             "gate_read_workspace_and_missing",
			Name:           "read returns workspace file contents and clean missing-file error",
			Description:    "Verifies baseline read tool contract and turn completion without crashing on missing paths.",
			Category:       "tools",
			Source:         "builtin",
			Model:          "gemini/gemini-2.5-flash",
			PermissionMode: "bypassPermissions",
			Files: map[string]string{
				"sub/config.json": "{\"ok\":true}\n",
			},
			Prompt: "Read sub/config.json.",
			Rounds: []EvalScriptRound{
				{
					ToolCalls: []EvalToolCall{
						{CallID: "c1", Tool: "read", Args: map[string]any{"path": "sub/config.json"}},
						{CallID: "c2", Tool: "read", Args: map[string]any{"path": "missing.txt"}},
					},
					StopReason: schema.StopToolUse,
				},
				{
					Text:       "Config ok.",
					StopReason: schema.StopEndTurn,
				},
			},
			Expect: EvalExpect{
				CompleteReason:         schema.CompleteDone,
				ToolErrorExpected:      map[string]bool{"c1": false, "c2": true},
				ToolOutputContains:     map[string]string{"c1": `"ok":true`},
				AllowedSignalClasses:   []FailureClass{FailureToolError},
				ForbiddenSignalClasses: []FailureClass{FailureInvalidToolArgs, FailureFinishError},
				RecordTurnVersion:      true,
			},
		},
		{
			ID:             "gate_clean_turn_zero_friction",
			Name:           "Healthy workspace turn produces zero friction signals",
			Description:    "Confirms normal read + completion generates zero SIM signals and stamps active harness_version.",
			Category:       "harness",
			Source:         "builtin",
			Model:          "openrouter/recursive/flint-v1.0:free",
			PermissionMode: "bypassPermissions",
			Files: map[string]string{
				"README.md": "# affer project\n",
			},
			Prompt: "Summarize README.md.",
			Rounds: []EvalScriptRound{
				{
					ToolCalls: []EvalToolCall{
						{CallID: "c1", Tool: "read", Args: map[string]any{"path": "README.md"}},
					},
					StopReason: schema.StopToolUse,
				},
				{
					Text:       "Summary complete.",
					StopReason: schema.StopEndTurn,
				},
			},
			Expect: EvalExpect{
				CompleteReason:     schema.CompleteDone,
				PromptContains:     []string{"You are affer"},
				ToolsPresent:       []string{"read", "write", "edit", "bash", "ls"},
				ToolErrorExpected:  map[string]bool{"c1": false},
				ToolOutputContains: map[string]string{"c1": "affer project"},
				TextContains:       []string{"Summary complete"},
				StrictZeroSignals:  true,
				RecordTurnVersion:  true,
			},
		},
	}
}

// LoadEvalCases resolves layered eval suites: builtin -> globalDir -> projectDir.
// Custom cases with an ID matching an earlier layer replace it cleanly.
func LoadEvalCases(globalDir, projectDir string) ([]EvalCase, error) {
	byID := make(map[string]EvalCase)
	var order []string

	addCase := func(ec EvalCase, defaultSource string) {
		if strings.TrimSpace(ec.ID) == "" {
			return
		}
		if ec.Source == "" {
			ec.Source = defaultSource
		}
		if ec.Name == "" {
			ec.Name = ec.ID
		}
		if _, exists := byID[ec.ID]; !exists {
			order = append(order, ec.ID)
		}
		byID[ec.ID] = ec
	}

	for _, ec := range BuiltinEvalCases() {
		addCase(ec, "builtin")
	}

	loadDir := func(layer, dir string) error {
		if strings.TrimSpace(dir) == "" {
			return nil
		}
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("rsi: read eval dir %s: %w", dir, err)
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".json") {
				continue
			}
			p := filepath.Join(dir, ent.Name())
			parsed, err := parseEvalFile(p)
			if err != nil {
				return err
			}
			for _, ec := range parsed {
				addCase(ec, layer)
			}
		}
		return nil
	}

	if err := loadDir("global", globalDir); err != nil {
		return nil, err
	}
	if err := loadDir("project", projectDir); err != nil {
		return nil, err
	}

	out := make([]EvalCase, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out, nil
}

func parseEvalFile(path string) ([]EvalCase, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("rsi: read eval file %s: %w", path, err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []EvalCase
		if err := json.Unmarshal([]byte(trimmed), &list); err != nil {
			return nil, fmt.Errorf("rsi: parse %s: %w", path, err)
		}
		return list, nil
	}
	var wrapper struct {
		Cases []EvalCase `json:"cases"`
	}
	if err := json.Unmarshal([]byte(trimmed), &wrapper); err == nil && len(wrapper.Cases) > 0 {
		return wrapper.Cases, nil
	}
	var single EvalCase
	if err := json.Unmarshal([]byte(trimmed), &single); err != nil {
		return nil, fmt.Errorf("rsi: parse %s: %w", path, err)
	}
	if strings.TrimSpace(single.ID) == "" {
		return nil, fmt.Errorf("rsi: parse %s: eval case missing id", path)
	}
	return []EvalCase{single}, nil
}

// GenerateCasesFromLedger builds deterministic replay eval cases from SIM entries.
func GenerateCasesFromLedger(l *Ledger, limit int) []EvalCase {
	if l == nil {
		return nil
	}
	entries := l.Entries(FilterOptions{Limit: limit})
	var out []EvalCase
	seen := make(map[string]bool)

	for _, e := range entries {
		if e.Status == StatusPruned {
			continue
		}
		model := e.ModelFamily + "/eval-model"
		if len(e.ModelsSeen) > 0 && strings.Contains(e.ModelsSeen[0], "/") {
			model = e.ModelsSeen[0]
		}
		id := "sim_" + strings.TrimPrefix(e.ID, "sim_")
		if seen[id] {
			continue
		}

		switch e.FailureClass {
		case FailurePlanModeDenial:
			seen[id] = true
			out = append(out, EvalCase{
				ID:             id,
				Name:           "SIM replay: " + nonEmpty(e.Tool, "plan_mode") + " plan mode denial",
				Description:    e.ProblemSummary + " | " + e.Hypothesis,
				Category:       "sim_regression",
				Source:         "sim",
				SIMID:          e.ID,
				Model:          model,
				PermissionMode: "plan",
				Files:          map[string]string{"README.md": "# sim replay\n"},
				Prompt:         "Analyze README.md in plan mode without modifying files.",
				Rounds: []EvalScriptRound{
					{
						ToolCalls:  []EvalToolCall{{CallID: "c1", Tool: "read", Args: map[string]any{"path": "README.md"}}},
						StopReason: schema.StopToolUse,
					},
					{Text: "Plan complete.", StopReason: schema.StopEndTurn},
				},
				Expect: EvalExpect{
					CompleteReason:    schema.CompleteDone,
					PromptContains:    []string{"PLAN MODE ACTIVE"},
					ToolsAbsent:       []string{"bash", "write", "edit", "patch"},
					ToolsPresent:      []string{"read"},
					StrictZeroSignals: true,
					RecordTurnVersion: true,
				},
			})

		case FailureInvalidToolArgs:
			tool := nonEmpty(e.Tool, "read")
			seen[id] = true
			out = append(out, EvalCase{
				ID:             id,
				Name:           "SIM replay: " + tool + " invalid JSON recovery",
				Description:    e.ProblemSummary + " | " + e.Hypothesis,
				Category:       "sim_regression",
				Source:         "sim",
				SIMID:          e.ID,
				Model:          model,
				PermissionMode: "bypassPermissions",
				Files:          map[string]string{"sample.txt": "sim replay ok\n"},
				Prompt:         "Inspect sample.txt using " + tool + ".",
				Rounds: []EvalScriptRound{
					{
						ToolCalls:  []EvalToolCall{{CallID: "c1", Tool: tool, InvalidArgs: `{"broken":`}},
						StopReason: schema.StopToolUse,
					},
					{
						ToolCalls:  []EvalToolCall{{CallID: "c2", Tool: "read", Args: map[string]any{"path": "sample.txt"}}},
						StopReason: schema.StopToolUse,
					},
					{Text: "Recovered cleanly.", StopReason: schema.StopEndTurn},
				},
				Expect: EvalExpect{
					CompleteReason:         schema.CompleteDone,
					ToolErrorExpected:      map[string]bool{"c1": true, "c2": false},
					AllowedSignalClasses:   []FailureClass{FailureInvalidToolArgs},
					ForbiddenSignalClasses: []FailureClass{FailureFinishError, FailureToolLoop},
					RecordTurnVersion:      true,
				},
			})

		case FailureToolError:
			tool := nonEmpty(e.Tool, "ls")
			if tool != "ls" && tool != "read" && tool != "glob" && tool != "grep" && tool != "bash" {
				tool = "ls"
			}
			seen[id] = true
			var args map[string]any
			switch tool {
			case "ls":
				args = map[string]any{"path": "."}
			case "glob":
				args = map[string]any{"pattern": "*.txt"}
			case "grep":
				args = map[string]any{"pattern": "replay"}
			case "bash":
				args = map[string]any{"command": "echo sim_bash_ok"}
			default:
				args = map[string]any{"path": "target.txt"}
			}
			out = append(out, EvalCase{
				ID:             id,
				Name:           "SIM replay: " + tool + " clean execution",
				Description:    e.ProblemSummary + " | " + e.Hypothesis,
				Category:       "sim_regression",
				Source:         "sim",
				SIMID:          e.ID,
				Model:          model,
				PermissionMode: "bypassPermissions",
				Files:          map[string]string{"target.txt": "sim replay target\n"},
				Prompt:         "Inspect workspace with " + tool + ".",
				Rounds: []EvalScriptRound{
					{
						ToolCalls:  []EvalToolCall{{CallID: "c1", Tool: tool, Args: args}},
						StopReason: schema.StopToolUse,
					},
					{Text: "Tool succeeded cleanly.", StopReason: schema.StopEndTurn},
				},
				Expect: EvalExpect{
					CompleteReason:    schema.CompleteDone,
					ToolErrorExpected: map[string]bool{"c1": false},
					StrictZeroSignals: true,
					RecordTurnVersion: true,
				},
			})
		}
	}
	return out
}

// ScaffoldEvalFile writes eval cases to path cleanly, preserving existing files unless overwrite is true.
func ScaffoldEvalFile(path string, cases []EvalCase, overwrite bool) (bool, error) {
	if strings.TrimSpace(path) == "" {
		return false, fmt.Errorf("rsi: eval file path required")
	}
	if !overwrite {
		if _, err := os.Stat(path); err == nil {
			return false, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	payload := map[string]any{"cases": cases}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return false, err
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// StarterCustomEvalCases returns an editable template suite for `affer rsi eval init`.
func StarterCustomEvalCases() []EvalCase {
	return []EvalCase{
		{
			ID:             "custom_harness_identity",
			Name:           "Custom workspace identity and clean read turn",
			Description:    "Starter project eval checking Tier-1 base prompt and clean read-tool round.",
			Category:       "custom",
			Source:         "project",
			Model:          "openrouter/model",
			PermissionMode: "bypassPermissions",
			Files: map[string]string{
				"hello.txt": "hello affer eval\n",
			},
			Prompt: "Read hello.txt.",
			Rounds: []EvalScriptRound{
				{
					ToolCalls:  []EvalToolCall{{CallID: "c1", Tool: "read", Args: map[string]any{"path": "hello.txt"}}},
					StopReason: schema.StopToolUse,
				},
				{Text: "Done reading.", StopReason: schema.StopEndTurn},
			},
			Expect: EvalExpect{
				CompleteReason:     schema.CompleteDone,
				PromptContains:     []string{"You are affer"},
				ToolErrorExpected:  map[string]bool{"c1": false},
				ToolOutputContains: map[string]string{"c1": "hello affer eval"},
				StrictZeroSignals:  true,
				RecordTurnVersion:  true,
			},
		},
	}
}

// LoadEvalHistory reads recorded EvalHistoryRecords oldest-first from JSONL.
func LoadEvalHistory(path string) ([]EvalHistoryRecord, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("rsi: open eval history: %w", err)
	}
	defer f.Close()

	var out []EvalHistoryRecord
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		ln := strings.TrimSpace(sc.Text())
		if ln == "" {
			continue
		}
		var rec EvalHistoryRecord
		if err := json.Unmarshal([]byte(ln), &rec); err != nil {
			continue
		}
		out = append(out, rec)
	}
	return out, sc.Err()
}

// AppendEvalHistory appends one summary record to the JSONL eval history file.
func AppendEvalHistory(path string, rec EvalHistoryRecord) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}

func containsFailureClass(list []FailureClass, target FailureClass) bool {
	return slices.Contains(list, target)
}
