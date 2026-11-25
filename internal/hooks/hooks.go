// Package hooks dispatches affer's 8 shell hook events.
package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"time"
)

// Event is one of the 8 hook events.
type Event string

const (
	PreToolUse       Event = "PreToolUse"
	PostToolUse      Event = "PostToolUse"
	UserPromptSubmit Event = "UserPromptSubmit"
	Stop             Event = "Stop"
	SubagentStop     Event = "SubagentStop"
	PreCompact       Event = "PreCompact"
	SessionStart     Event = "SessionStart"
	SessionEnd       Event = "SessionEnd"
)

// Hook is one configured hook.
type Hook struct {
	Event    Event  `json:"event"`
	ToolName string `json:"toolName,omitempty"` // regex matched against tool_name (or event)
	Command  string `json:"command"`
	Timeout  int    `json:"timeout,omitempty"` // ms, default 60000
}

// Payload is the JSON piped to the hook's stdin.
type Payload struct {
	Event    string         `json:"event"`
	ToolName string         `json:"toolName,omitempty"`
	SessionID string        `json:"sessionID,omitempty"`
	Args     map[string]any `json:"args,omitempty"`
	Prompt   string         `json:"prompt,omitempty"`
}

// Decision is a hook's verdict parsed from stdout.
type Decision struct {
	Blocked            bool   `json:"-"`
	Reason             string `json:"reason,omitempty"`
	ExitCode           int    `json:"-"`
	Stdout             string `json:"-"`
}

type hookDecisionJSON struct {
	Decision           string `json:"decision"`
	PermissionDecision string `json:"permissionDecision"`
	Reason             string `json:"reason"`
}

// Dispatch runs all matching hooks for the event in order.
// A hook blocks when: exit code 2, or stdout JSON {"decision":"block"}
// / {"permissionDecision":"deny"}. First block wins.
func Dispatch(ctx context.Context, hooks []Hook, ev Event, payload Payload, projectDir string) *Decision {
	for _, h := range hooks {
		if h.Event != ev {
			continue
		}
		target := payload.ToolName
		if target == "" {
			target = string(ev)
		}
		if h.ToolName != "" {
			re, err := regexp.Compile(h.ToolName)
			if err != nil || !re.MatchString(target) {
				continue
			}
		}
		timeout := 60 * time.Second
		if h.Timeout > 0 {
			timeout = time.Duration(h.Timeout) * time.Millisecond
		}
		hctx, cancel := context.WithTimeout(ctx, timeout)
		payloadJSON, _ := json.Marshal(payload)
		cmd := exec.CommandContext(hctx, shellPath(), "-c", h.Command)
		cmd.Dir = projectDir
		cmd.Env = append(os.Environ(), "AFFER_PROJECT_DIR="+projectDir)
		cmd.Stdin = bytes.NewReader(payloadJSON)
		var out bytes.Buffer
		cmd.Stdout = &out
		var errOut bytes.Buffer
		cmd.Stderr = &errOut
		err := cmd.Run()
		cancel()
		dec := &Decision{Stdout: out.String()}
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				dec.ExitCode = exitErr.ExitCode()
			} else {
				dec.ExitCode = 1
				dec.Reason = fmt.Sprintf("hook error: %v: %s", err, errOut.String())
				return dec // infrastructure failure blocks conservatively
			}
		}
		if dec.ExitCode == 2 {
			dec.Blocked = true
			dec.Reason = strings0(out.String(), "blocked by hook "+h.Command)
			return dec
		}
		var hd hookDecisionJSON
		if json.Unmarshal(bytes.TrimSpace(out.Bytes()), &hd) == nil {
			if hd.Decision == "block" || hd.PermissionDecision == "deny" {
				dec.Blocked = true
				dec.Reason = hd.Reason
				return dec
			}
		}
	}
	return nil // no block
}

func strings0(s, fallback string) string {
	s = trimSpace(s)
	if s == "" {
		return fallback
	}
	return s
}

func trimSpace(s string) string {
	return regexp.MustCompile(`^\s+|\s+$`).ReplaceAllString(s, "")
}

func shellPath() string {
	if v := os.Getenv("SHELL"); v != "" {
		return v
	}
	return "bash"
}
