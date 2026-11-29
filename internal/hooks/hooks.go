// Package hooks dispatches affer's 8 shell hook events.
package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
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
		command := h.Command
		if runtime.GOOS == "windows" {
			if _, statErr := os.Stat(command); statErr == nil {
				command = filepath.ToSlash(command)
			}
		}
		cmd := exec.Command(shellPath(), "-c", command)
		cmd.Dir = projectDir
		cmd.Env = withEnvVar(os.Environ(), "AFFER_PROJECT_DIR", projectDir)
		cmd.SysProcAttr = procAttrGroup()
		cmd.Stdin = bytes.NewReader(payloadJSON)
		var out bytes.Buffer
		cmd.Stdout = &out
		var errOut bytes.Buffer
		cmd.Stderr = &errOut

		var err error
		timedOut := false
		if startErr := cmd.Start(); startErr != nil {
			err = startErr
		} else {
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err = <-done:
			case <-hctx.Done():
				timedOut = true
				killProcessGroup(cmd)
				<-done
				err = hctx.Err()
			}
		}
		cancel()
		dec := &Decision{Stdout: out.String()}
		if err != nil {
			if timedOut {
				dec.Blocked = true
				dec.ExitCode = 1
				dec.Reason = fmt.Sprintf("hook error: %v: %s", err, strings.TrimSpace(errOut.String()))
				return dec
			}
			if exitErr, ok := err.(*exec.ExitError); ok {
				dec.ExitCode = exitErr.ExitCode()
			} else {
				dec.Blocked = true
				dec.ExitCode = 1
				dec.Reason = fmt.Sprintf("hook error: %v: %s", err, strings.TrimSpace(errOut.String()))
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
	s = strings.TrimSpace(s)
	if s == "" {
		return fallback
	}
	return s
}

func withEnvVar(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if runtime.GOOS == "windows" {
			if len(e) >= len(prefix) && strings.EqualFold(e[:len(prefix)], prefix) {
				continue
			}
		} else if strings.HasPrefix(e, prefix) {
			continue
		}
		out = append(out, e)
	}
	return append(out, prefix+val)
}

func shellPath() string {
	if v := os.Getenv("SHELL"); v != "" {
		if runtime.GOOS != "windows" || !isWindowsAppsStub(v) {
			return v
		}
	}
	if runtime.GOOS == "windows" {
		if p := findGitBash(); p != "" {
			return p
		}
	}
	return "bash"
}

func isWindowsAppsStub(p string) bool {
	sl := strings.ToLower(filepath.ToSlash(p))
	return strings.Contains(sl, "/windowsapps/bash.exe") || strings.HasSuffix(sl, "/system32/bash.exe")
}

func findGitBash() string {
	candidates := []string{
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\Program Files\Git\usr\bin\bash.exe`,
		`C:\Program Files (x86)\Git\bin\bash.exe`,
	}
	if gitPath, err := exec.LookPath("git"); err == nil {
		gitRoot := filepath.Dir(filepath.Dir(gitPath))
		candidates = append([]string{
			filepath.Join(gitRoot, "bin", "bash.exe"),
			filepath.Join(gitRoot, "usr", "bin", "bash.exe"),
		}, candidates...)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	if p, err := exec.LookPath("bash"); err == nil && !isWindowsAppsStub(p) {
		return p
	}
	return ""
}
