package tools

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	bashDefaultTimeout = 120 * time.Second
	bashMaxTimeout     = 600 * time.Second
	shellRingMax       = 256 * 1024
	shellRetention     = 5 * time.Minute
	// A foreground command keeps its first bashCaptureHead bytes and its
	// last bashCaptureTail bytes, so a runaway command cannot exhaust memory.
	bashCaptureHead = 4 << 20
	bashCaptureTail = 1 << 20
)

// ShellEntry tracks one background shell.
type ShellEntry struct {
	ID        string
	cmd       *exec.Cmd
	pg        *procGroup
	buf       *ringBuf
	running   bool
	Exited    bool
	ExitCode  int
	StartedAt time.Time
	ExitedAt  time.Time
	readMark  int // cumulative byte offset of last bash_output read
}

type ringBuf struct {
	data    []byte
	baseOff int
	max     int // retained bytes; 0 means shellRingMax
	lock    sync.Mutex
}

func (r *ringBuf) Write(p []byte) (int, error) {
	r.lock.Lock()
	defer r.lock.Unlock()
	limit := r.max
	if limit <= 0 {
		limit = shellRingMax
	}
	r.data = append(r.data, p...)
	// Compact only after doubling, so chatty output costs amortized O(1)
	// per byte instead of a full-buffer copy on every write.
	if len(r.data) > 2*limit {
		drop := len(r.data) - limit
		copy(r.data, r.data[drop:])
		r.data = r.data[:limit]
		r.baseOff += drop
	}
	return len(p), nil
}

func (r *ringBuf) readFrom(off int) (string, int) {
	r.lock.Lock()
	defer r.lock.Unlock()
	end := r.baseOff + len(r.data)
	if off < 0 {
		off = 0
	}
	if off >= end {
		return "", end
	}
	if off < r.baseOff {
		skipped := r.baseOff - off
		return fmt.Sprintf("[... %d earlier bytes were dropped from the background output buffer ...]\n%s", skipped, string(r.data)), end
	}
	return string(r.data[off-r.baseOff:]), end
}

func (r *ringBuf) size() int {
	r.lock.Lock()
	defer r.lock.Unlock()
	return r.baseOff + len(r.data)
}

// captureBuffer collects a foreground command's combined output, keeping the
// first bashCaptureHead bytes and the last bashCaptureTail bytes.
type captureBuffer struct {
	mu   sync.Mutex
	head []byte
	tail ringBuf
}

func (c *captureBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(p)
	if room := bashCaptureHead - len(c.head); room > 0 {
		k := min(room, len(p))
		c.head = append(c.head, p[:k]...)
		p = p[k:]
	}
	if len(p) > 0 {
		c.tail.max = bashCaptureTail
		_, _ = c.tail.Write(p)
	}
	return n, nil
}

func (c *captureBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tail.lock.Lock()
	defer c.tail.lock.Unlock()
	if c.tail.baseOff == 0 {
		return string(c.head) + string(c.tail.data)
	}
	return string(c.head) + fmt.Sprintf("\n[... %d bytes of output were not kept (capture limit %d MiB) ...]\n", c.tail.baseOff, (bashCaptureHead+bashCaptureTail)>>20) + string(c.tail.data)
}

// ShellTable holds background shells for one Context.
type ShellTable struct {
	mu     sync.Mutex
	shells map[string]*ShellEntry
	seq    int
}

func newShellTable() *ShellTable { return &ShellTable{shells: map[string]*ShellEntry{}} }

// NewShellTable returns an initialized ShellTable for callers sharing shells across calls.
func NewShellTable() *ShellTable { return newShellTable() }

func (t *ShellTable) get(id string) (*ShellEntry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.shells[id]
	return s, ok
}

func (t *ShellTable) pruneExpiredLocked(excludeID string) {
	now := time.Now()
	for id, e := range t.shells {
		if id == excludeID {
			continue
		}
		if e.Exited && now.Sub(e.ExitedAt) > shellRetention {
			delete(t.shells, id)
		}
	}
}

func registerBash(r *Registry) {
	r.add(Def{
		Name: "bash",
		Description: "Execute a Bash command, using Git Bash on Windows (not PowerShell or cmd.exe). " +
			"Quote paths containing spaces; on Windows use forward-slash paths such as C:/project or /c/project. " +
			"The working directory persists after a successful cd. Default timeout is 120s; maximum is 600s. " +
			"Results above 11,500 bytes are shortened with a saved-output path and read offsets; capture keeps at most 6 MiB, so redirect larger output to a file. " +
			"For long commands use run_in_background, then poll bash_output using the returned shell_id. " +
			"Prefer glob/grep/ls/read for file discovery and reading, and edit/patch for changes. " +
			"Banned network commands are refused; timeouts kill the process group. Check exit status before claiming success.",
		Params: objSchema(map[string]any{
			"command":           strP("The shell command"),
			"timeout":           map[string]any{"type": "integer", "description": "timeout ms (alias timeout_ms)"},
			"run_in_background": map[string]any{"type": "boolean", "description": "run detached, return shell_id"},
			"description":       strP("Short description"),
		}, "command"),
	}, func(ctx *Context, args map[string]any) Result {
		if ctx.Shells == nil {
			ctx.Shells = newShellTable()
		}
		command := argStr(args, "command")
		if command == "" {
			return Result{IsErr: true, Output: "empty command"}
		}
		if reason := CheckBannedCommand(command, ctx.Banned); reason != "" {
			return Result{IsErr: true, Output: "banned command: " + reason}
		}
		defaultTimeout, maxTimeout := shellTimeouts(ctx)
		timeout := defaultTimeout
		if v, ok := argInt(args, "timeout", "timeout_ms"); ok && v > 0 {
			timeout = time.Duration(v) * time.Millisecond
		}
		if timeout > maxTimeout {
			timeout = maxTimeout
		}

		if argBool(args, "run_in_background") {
			return runBackground(ctx, command)
		}
		return runForeground(ctx, command, timeout)
	})
}

func shellFor(ctx *Context) string {
	if ctx != nil && ctx.ShellPath != "" {
		return ctx.ShellPath
	}
	return findBash()
}

func shellCommand(ctx *Context, command string) *exec.Cmd {
	args := []string{"-c", command}
	if ctx != nil && len(ctx.ShellArgs) > 0 {
		args = append(append([]string(nil), ctx.ShellArgs...), args...)
	}
	return exec.Command(shellFor(ctx), args...)
}

func shellTimeouts(ctx *Context) (time.Duration, time.Duration) {
	def, maxOut := bashDefaultTimeout, bashMaxTimeout
	if ctx != nil {
		if ctx.BashDefaultTimeoutMs > 0 {
			def = time.Duration(ctx.BashDefaultTimeoutMs) * time.Millisecond
		}
		if ctx.BashMaxTimeoutMs > 0 {
			maxOut = time.Duration(ctx.BashMaxTimeoutMs) * time.Millisecond
		}
	}
	if maxOut < def {
		maxOut = def
	}
	return def, maxOut
}

func wrapCommandWithCwd(command, cwdFile string) string {
	esc := strings.ReplaceAll(filepath.ToSlash(cwdFile), "'", `'\''`)
	return fmt.Sprintf("__affer_cwd_file='%s'\ntrap '__affer_rc=$?; pwd -W 2>/dev/null >\"$__affer_cwd_file\" || pwd -P >\"$__affer_cwd_file\"; exit \"$__affer_rc\"' EXIT\n%s", esc, command)
}

func runForeground(ctx *Context, command string, timeout time.Duration) Result {
	var cwdFile string
	execCmd := command
	if ctx != nil && ctx.Cwd != nil {
		if tmp, err := os.CreateTemp("", "affer-cwd-*"); err == nil {
			cwdFile = tmp.Name()
			_ = tmp.Close()
			defer os.Remove(cwdFile)
			execCmd = wrapCommandWithCwd(command, cwdFile)
		}
	}

	cmd := shellCommand(ctx, execCmd)
	cmd.Dir = ctx.currentDir()
	cmd.SysProcAttr = procAttrGroup()
	var out captureBuffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		return Result{IsErr: true, Output: err.Error()}
	}
	pg := assignProcessGroup(cmd)
	defer pg.release()

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var status string
	var timedOut bool
	var canceled bool
	var runErr error
	select {
	case runErr = <-done:
		if runErr != nil {
			status = fmt.Sprintf("[exit: %v]", runErr)
		}
		if cwdFile != "" {
			if raw, err := os.ReadFile(cwdFile); err == nil {
				nextDir := strings.TrimSpace(strings.TrimRight(string(raw), "\r\n"))
				if nextDir != "" {
					nextDir = filepath.Clean(filepath.FromSlash(nextDir))
					if info, err := os.Stat(nextDir); err == nil && info.IsDir() {
						*ctx.Cwd = nextDir
					}
				}
			}
		}
	case <-timer.C:
		timedOut = true
		pg.kill(cmd)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		status = fmt.Sprintf("[timed out after %s; process group killed]", timeout)
	case <-ctx.GoContext().Done():
		canceled = true
		pg.kill(cmd)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		status = "[canceled; process group killed]"
	}
	if status != "" {
		status = "\n" + status
	}
	output := ctx.replaySafeWithSuffix("bash", decodeConsoleOutput(out.String()), status)
	return Result{IsErr: timedOut || canceled || runErr != nil, Output: output}
}

func runBackground(ctx *Context, command string) Result {
	ctx.Shells.mu.Lock()
	ctx.Shells.pruneExpiredLocked("")
	ctx.Shells.seq++
	id := fmt.Sprintf("shell_%d", ctx.Shells.seq)
	cmd := shellCommand(ctx, command)
	cmd.Dir = ctx.currentDir()
	cmd.SysProcAttr = procAttrGroup()
	entry := &ShellEntry{ID: id, cmd: cmd, buf: &ringBuf{}, running: true, StartedAt: time.Now()}
	cmd.Stdout = entry.buf
	cmd.Stderr = entry.buf
	if err := cmd.Start(); err != nil {
		ctx.Shells.mu.Unlock()
		return Result{IsErr: true, Output: err.Error()}
	}
	entry.pg = assignProcessGroup(cmd)
	ctx.Shells.shells[id] = entry
	ctx.Shells.mu.Unlock()
	go func() {
		err := cmd.Wait()
		entry.pg.release()
		ctx.Shells.mu.Lock()
		entry.running = false
		entry.Exited = true
		entry.ExitedAt = time.Now()
		if err != nil {
			entry.ExitCode = 1
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) && exitErr.ExitCode() > 0 {
				entry.ExitCode = exitErr.ExitCode()
			}
			_, _ = entry.buf.Write([]byte("\n[exit: " + err.Error() + "]"))
		}
		ctx.Shells.mu.Unlock()
	}()
	return Result{Output: fmt.Sprintf("started in background as %s (use bash_output to poll)", id)}
}

func registerBashOutput(r *Registry) {
	r.add(Def{
		Name:        "bash_output",
		Description: "Read incremental stdout/stderr of a background shell and its running/exited status.",
		Params:      objSchema(map[string]any{"shell_id": strP("shell id from bash")}, "shell_id"),
	}, func(ctx *Context, args map[string]any) Result {
		id := argStr(args, "shell_id")
		if ctx.Shells == nil {
			return Result{IsErr: true, Output: "no background shells"}
		}
		ctx.Shells.mu.Lock()
		defer ctx.Shells.mu.Unlock()
		ctx.Shells.pruneExpiredLocked(id)
		e, ok := ctx.Shells.shells[id]
		if !ok {
			return Result{IsErr: true, Output: "unknown shell " + id}
		}
		// Retention: drop exited entries older than 5m.
		if e.Exited && time.Since(e.ExitedAt) > shellRetention {
			delete(ctx.Shells.shells, id)
			return Result{IsErr: true, Output: id + " expired (exited >5m ago)"}
		}
		var newOut string
		newOut, e.readMark = e.buf.readFrom(e.readMark)
		status := "running"
		if e.Exited {
			status = fmt.Sprintf("exited (%d)", e.ExitCode)
		}
		return Result{Output: fmt.Sprintf("%s: %s\n%s", id, status, decodeConsoleOutput(newOut))}
	})
}

func registerKillShell(r *Registry) {
	r.add(Def{
		Name:        "kill_shell",
		Description: "Terminate a background shell's process group and remove it.",
		Params:      objSchema(map[string]any{"shell_id": strP("shell id")}, "shell_id"),
	}, func(ctx *Context, args map[string]any) Result {
		id := argStr(args, "shell_id")
		if ctx.Shells == nil {
			return Result{IsErr: true, Output: "no background shells"}
		}
		ctx.Shells.mu.Lock()
		defer ctx.Shells.mu.Unlock()
		ctx.Shells.pruneExpiredLocked(id)
		e, ok := ctx.Shells.shells[id]
		if !ok {
			return Result{IsErr: true, Output: "unknown shell " + id}
		}
		e.pg.kill(e.cmd)
		delete(ctx.Shells.shells, id)
		return Result{Output: "killed " + id}
	})
}

func (ctx *Context) currentDir() string {
	if ctx.Cwd != nil && *ctx.Cwd != "" {
		return *ctx.Cwd
	}
	return ctx.Root
}

var bannedDefault = []string{"curl", "wget", "nc", "ncat", "netcat", "telnet", "ssh", "scp", "ftp", "sftp"}

// checkBannedRe strips FD duplications like 2>&1 — but never >&file.
var fdDupRe = regexp.MustCompile(`\d*>\s*&\s*\d+|\d*<\s*&\s*\d+`)

// stripFDRedup removes only true FD duplications (2>&1, 1>&2) so plain
// redirections stay visible to banned/injection scanners.
func stripFDRedup(s string) string {
	return fdDupRe.ReplaceAllString(s, " ")
}

var wrapperUnwrapRe = regexp.MustCompile(`(?:^|[\s;&|("'` + "`" + `])(?:/[\w./-]+/)?(?:sudo|env|xargs|timeout|nice|nohup|command|exec|eval|bash|sh|zsh|cmd|powershell|pwsh)(?:["'` + "`" + `])?(\s+(?:-\S+|\d+[smhd]?|\w+=\S*)\s*)*`)

// CheckBannedCommand scans a command (including wrappers, subshells and
// Windows .exe paths) for banned binaries. Returns the offending binary or "".
// This is a guardrail against accidental use of network/OS tools, not a
// security boundary: it matches a denylist, so the permission engine remains
// the real gate. bypassPermissions skips prompts, not this check.
func CheckBannedCommand(command string, banned []string) string {
	if len(banned) == 0 {
		banned = bannedDefault
	}
	for _, argv := range ShellInvocations(command) {
		for _, name := range banned {
			if len(argv) > 0 && commandBase(argv[0]) == commandBase(name) {
				return name
			}
		}
	}
	return ""
}

func wordBoundaryContains(s, word string) bool {
	start := 0
	for {
		idx := strings.Index(s[start:], word)
		if idx < 0 {
			return false
		}
		idx += start
		// require the match to be a full token
		okBefore := idx == 0 || isBoundary(rune(s[idx-1]))
		after := idx + len(word)
		okAfter := after >= len(s) || isBoundary(rune(s[after]))
		if okBefore && okAfter {
			return true
		}
		start = idx + 1
	}
}

func isBoundary(r rune) bool {
	switch r {
	case ' ', '	', '\n', '\r', '&', ';', '|', '(', ')', '<', '>', '`', '$', '"', '\'', '=', ',', '/', '\\':
		return true
	}
	return false
}

// HasBashInjection reports shell metacharacter injection risk: command
// substitution, process substitution, redirections, or backgrounding.
// True FD duplications (2>&1) are NOT injection; >& file IS.
func HasBashInjection(command string) bool {
	s := stripFDRedup(command)
	s = regexp.MustCompile(`(?:^|[ \t])[012]?>[ \t]*/dev/null(?:[ \t]|$)`).ReplaceAllString(s, " ")
	var inS, inD bool
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\'' && !inD:
			inS = !inS
		case c == '"' && !inS:
			inD = !inD
		case c == '`' && !inS:
			return true // backtick substitution
		case c == '\\' && !inS:
			i++
		case c == '$' && !inS && i+1 < len(s) && s[i+1] == '(':
			return true // $(...)
		case c == '<' && !inS && !inD && i+1 < len(s) && s[i+1] == '(':
			return true
		case c == '>' && !inS && !inD && i+1 < len(s) && s[i+1] == '(':
			return true
		case (c == '>' || c == '<') && !inS && !inD:
			// redirection >, >>, <, <<
			return true
		case c == '&' && !inS && !inD:
			if i+1 >= len(s) || s[i+1] != '&' {
				return true // single & backgrounding
			}
			i++
		}
	}
	return false
}
