package tools

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	bashDefaultTimeout = 120 * time.Second
	bashMaxTimeout     = 600 * time.Second
	bashTruncLimit     = 30_000
	shellRingMax       = 256 * 1024
	shellRetention     = 5 * time.Minute
)

// ShellEntry tracks one background shell.
type ShellEntry struct {
	ID        string
	cmd       *exec.Cmd
	buf       *ringBuf
	running   bool
	Exited    bool
	ExitCode  int
	StartedAt time.Time
	ExitedAt  time.Time
	readMark  int // byte offset of last bash_output read
}

type ringBuf struct {
	data []byte
	lock sync.Mutex
}

func (r *ringBuf) Write(p []byte) (int, error) {
	r.lock.Lock()
	defer r.lock.Unlock()
	r.data = append(r.data, p...)
	if len(r.data) > shellRingMax {
		r.data = r.data[len(r.data)-shellRingMax:]
	}
	return len(p), nil
}

func (r *ringBuf) readFrom(off int) string {
	r.lock.Lock()
	defer r.lock.Unlock()
	if off < 0 || off > len(r.data) {
		off = len(r.data)
	}
	return string(r.data[off:])
}

func (r *ringBuf) size() int {
	r.lock.Lock()
	defer r.lock.Unlock()
	return len(r.data)
}

// ShellTable holds background shells for one Context.
type ShellTable struct {
	mu     sync.Mutex
	shells map[string]*ShellEntry
	seq    int
}

func newShellTable() *ShellTable { return &ShellTable{shells: map[string]*ShellEntry{}} }

func (t *ShellTable) get(id string) (*ShellEntry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.shells[id]
	return s, ok
}

func registerBash(r *Registry) {
	r.add(Def{
		Name: "bash",
		Description: "Run a shell command (default timeout 120s, max 600s). Supports run_in_background. " +
			"Banned network commands are refused; timeouts kill the whole process group.",
		Params: objSchema(map[string]any{
			"command":          strP("The shell command"),
			"timeout":          map[string]any{"type": "integer", "description": "timeout ms (alias timeout_ms)"},
			"run_in_background": map[string]any{"type": "boolean", "description": "run detached, return shell_id"},
			"description":      strP("Short description"),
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
		timeout := bashDefaultTimeout
		if v, ok := argInt(args, "timeout", "timeout_ms"); ok && v > 0 {
			timeout = time.Duration(v) * time.Millisecond
		}
		if timeout > bashMaxTimeout {
			timeout = bashMaxTimeout
		}

		if argBool(args, "run_in_background") {
			return runBackground(ctx, command)
		}
		return runForeground(ctx, command, timeout)
	})
}

func shellFor(ctx *Context) string {
	if ctx.ShellPath != "" {
		return ctx.ShellPath
	}
	return "bash"
}

func runForeground(ctx *Context, command string, timeout time.Duration) Result {
	cctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, shellFor(ctx), "-c", command)
	cmd.Dir = ctx.currentDir()
	cmd.SysProcAttr = procAttrGroup()
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		return Result{IsErr: true, Output: err.Error()}
	}
	go func() { done <- cmd.Wait() }()

	var status string
	select {
	case err := <-done:
		if err != nil {
			status = fmt.Sprintf("[exit: %v]", err)
		}
	case <-cctx.Done():
		killProcessGroup(cmd)
		<-done
		status = fmt.Sprintf("[timed out after %s; process group killed]", timeout)
	}
	output := truncatedOutput(out.String(), bashTruncLimit)
	if status != "" {
		output += "\n" + status
	}
	return Result{IsErr: strings.Contains(status, "exit status") || strings.Contains(status, "timed out"), Output: output}
}

func runBackground(ctx *Context, command string) Result {
	ctx.Shells.mu.Lock()
	ctx.Shells.seq++
	id := fmt.Sprintf("shell_%d", ctx.Shells.seq)
	cmd := exec.Command(shellFor(ctx), "-c", command)
	cmd.Dir = ctx.currentDir()
	cmd.SysProcAttr = procAttrGroup()
	entry := &ShellEntry{ID: id, cmd: cmd, buf: &ringBuf{}, running: true, StartedAt: time.Now()}
	cmd.Stdout = entry.buf
	cmd.Stderr = entry.buf
	if err := cmd.Start(); err != nil {
		ctx.Shells.mu.Unlock()
		return Result{IsErr: true, Output: err.Error()}
	}
	ctx.Shells.shells[id] = entry
	ctx.Shells.mu.Unlock()
	go func() {
		err := cmd.Wait()
		ctx.Shells.mu.Lock()
		entry.running = false
		entry.Exited = true
		entry.ExitedAt = time.Now()
		if err != nil {
			entry.ExitCode = 1
			entry.buf.Write([]byte("\n[exit: " + err.Error() + "]"))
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
		e, ok := ctx.Shells.shells[id]
		if !ok {
			return Result{IsErr: true, Output: "unknown shell " + id}
		}
		// Retention: drop exited entries older than 5m.
		if e.Exited && time.Since(e.ExitedAt) > shellRetention {
			delete(ctx.Shells.shells, id)
			return Result{IsErr: true, Output: id + " expired (exited >5m ago)"}
		}
		newOut := e.buf.readFrom(e.readMark)
		e.readMark = e.buf.size()
		status := "running"
		if e.Exited {
			status = fmt.Sprintf("exited (%d)", e.ExitCode)
		}
		return Result{Output: fmt.Sprintf("%s: %s\n%s", id, status, newOut)}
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
		e, ok := ctx.Shells.shells[id]
		if !ok {
			return Result{IsErr: true, Output: "unknown shell " + id}
		}
		killProcessGroup(e.cmd)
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

// CheckBannedCommand scans a command (including wrappers, subshells and
// Windows .exe paths) for banned binaries. Returns the offending binary or "".
func CheckBannedCommand(command string, banned []string) string {
	if len(banned) == 0 {
		banned = bannedDefault
	}
	scan := stripFDRedup(command)
	// unwrap common wrappers so `sudo -u root curl`, `timeout 5 curl` are caught
	for _, w := range []string{"sudo", "env", "xargs", "timeout", "nice", "nohup", "bash", "sh", "zsh"} {
		for {
			re := regexp.MustCompile(`(?:^|[\s;&(])` + regexp.QuoteMeta(w) + `(\s+(-\S+\s+)*)`)
			m := re.FindStringIndex(scan)
			if m == nil {
				break
			}
			scan = scan[:m[0]] + " " + scan[m[1]:]
		}
	}
	scan = strings.ToLower(scan)
	// normalize windows paths: C:\Windows\System32\curl.exe → curl
	scan = strings.ReplaceAll(scan, "\\", "/")
	for _, b := range banned {
		for _, variant := range []string{b, b + ".exe", "/usr/bin/" + b, "/bin/" + b, "/usr/local/bin/" + b, "/windows/system32/" + b + ".exe"} {
			if wordBoundaryContains(scan, variant) {
				return variant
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
		case c == '<' && !inS && i+1 < len(s) && s[i+1] == '(':
			return true
		case c == '>' && !inS && i+1 < len(s) && s[i+1] == '(':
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
