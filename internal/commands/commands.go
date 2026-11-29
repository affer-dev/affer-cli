// Package commands implements custom slash commands from .md files.
package commands

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Command is a loaded custom command.
type Command struct {
	Name        string `json:"name"`  // e.g. "project:sub:fix"
	Description string `json:"description,omitempty"`
	ArgHint     string `json:"argumentHint,omitempty"`
	Agent       string `json:"agent,omitempty"`
	Model       string `json:"model,omitempty"`
	Subagent    bool   `json:"subagent,omitempty"`
	Body        string `json:"body"`
	Path        string `json:"path,omitempty"`
	Source      string `json:"source"` // "user" | "project"
}

// Load reads *.md recursively from user and project command dirs.
func Load(userDir, projectDir string) []Command {
	var out []Command
	scan := func(root, prefix, source string) {
		if root == "" {
			return
		}
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return nil
			}
			rel = strings.TrimSuffix(rel, ".md")
			parts := strings.Split(filepath.ToSlash(rel), "/")
			name := prefix + ":" + strings.Join(parts, ":")
			data, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			body, meta := parseFrontmatter(string(data))
			out = append(out, Command{
				Name:        name,
				Description: meta["description"],
				ArgHint:     firstNonEmpty(meta["argument-hint"], meta["arguments"]),
				Agent:       meta["agent"],
				Model:       meta["model"],
				Subagent:    strings.EqualFold(meta["subagent"], "true") || strings.EqualFold(meta["subtask"], "true"),
				Body:        body,
				Path:        path,
				Source:      source,
			})
			return nil
		})
	}
	scan(userDir, "user", "user")
	scan(projectDir, "project", "project")
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// parseFrontmatter pulls an optional leading `---` YAML-style frontmatter map
// and preserves backwards-compatible description extraction.
func parseFrontmatter(text string) (body string, meta map[string]string) {
	meta = map[string]string{}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			trimmed := strings.TrimSpace(lines[i])
			if trimmed == "---" {
				for _, fl := range lines[1:i] {
					fl = strings.TrimSpace(fl)
					if idx := strings.Index(fl, ":"); idx > 0 {
						k := strings.ToLower(strings.TrimSpace(fl[:idx]))
						v := strings.Trim(strings.TrimSpace(fl[idx+1:]), `"'`)
						meta[k] = v
					}
				}
				return strings.Join(lines[i+1:], "\n"), meta
			}
		}
	}
	return text, meta
}

// Find looks up a command by name (case-insensitive).
func Find(cmds []Command, name string) (Command, bool) {
	for _, c := range cmds {
		if strings.EqualFold(c.Name, name) {
			return c, true
		}
	}
	return Command{}, false
}

// ExpandOptions configure expansion.
type ExpandOptions struct {
	ProjectRoot string
	Args        string
	// ConfirmShell gates !`cmd` execution; nil = refuse.
	ConfirmShell func(cmd string) bool
	ShellTimeout time.Duration
}

// SplitArgs tokenizes command arguments respecting single/double quotes and
// backslash escapes without altering literal characters inside tokens.
func SplitArgs(raw string) []string {
	var args []string
	var cur strings.Builder
	inToken := false
	var quote byte
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if quote != 0 {
			if ch == '\\' && quote == '"' && i+1 < len(raw) {
				i++
				cur.WriteByte(raw[i])
				continue
			}
			if ch == quote {
				quote = 0
				continue
			}
			cur.WriteByte(ch)
			continue
		}
		switch ch {
		case ' ', '\t', '\r', '\n':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		case '"', '\'':
			inToken = true
			quote = ch
		case '\\':
			inToken = true
			if i+1 < len(raw) {
				i++
				cur.WriteByte(raw[i])
			}
		default:
			inToken = true
			cur.WriteByte(ch)
		}
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

func isIdentStart(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '_' || (b >= '1' && b <= '9')
}

func isIdentChar(b byte) bool {
	return isIdentStart(b) || b == '0'
}

func parsePositiveInt(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
		if n > 1024 {
			return 0, false
		}
	}
	if n <= 0 {
		return 0, false
	}
	return n, true
}

func findMaxPositional(body string) int {
	maxN := 0
	for i := 0; i < len(body); i++ {
		if body[i] != '$' || i+1 >= len(body) || !isIdentStart(body[i+1]) {
			continue
		}
		j := i + 2
		for j < len(body) && isIdentChar(body[j]) {
			j++
		}
		if n, ok := parsePositiveInt(body[i+1 : j]); ok && n > maxN {
			maxN = n
		}
		i = j - 1
	}
	return maxN
}

// Expand substitutes $ARGUMENTS, $1..$N, $NAME, KEY=VAL placeholders with strict
// identifier boundaries, @file (root-bounded), and !`cmd` in a single variable pass
// so inserted values never undergo recursive or regex expansion.
func Expand(cmd Command, opts ExpandOptions) (string, error) {
	tokens := SplitArgs(opts.Args)
	kvMap := map[string]string{}
	for _, kv := range tokens {
		if idx := strings.Index(kv, "="); idx > 0 {
			kvMap[strings.ToUpper(kv[:idx])] = kv[idx+1:]
		}
	}
	maxPos := findMaxPositional(cmd.Body)

	var out strings.Builder
	usedArgs := false
	rawBody := cmd.Body
	for i := 0; i < len(rawBody); {
		if rawBody[i] == '$' && i+1 < len(rawBody) && isIdentStart(rawBody[i+1]) {
			j := i + 2
			for j < len(rawBody) && isIdentChar(rawBody[j]) {
				j++
			}
			ident := rawBody[i+1 : j]
			switch {
			case ident == "ARGUMENTS":
				out.WriteString(opts.Args)
				usedArgs = true
				i = j
				continue
			case ident == "NAME":
				out.WriteString(cmd.Name)
				i = j
				continue
			default:
				if pos, ok := parsePositiveInt(ident); ok {
					usedArgs = true
					idx := pos - 1
					if idx < len(tokens) {
						if pos == maxPos {
							out.WriteString(strings.Join(tokens[idx:], " "))
						} else {
							out.WriteString(tokens[idx])
						}
					}
					i = j
					continue
				}
				if val, ok := kvMap[ident]; ok {
					out.WriteString(val)
					usedArgs = true
					i = j
					continue
				}
			}
		}
		out.WriteByte(rawBody[i])
		i++
	}

	body := out.String()
	if !usedArgs && strings.TrimSpace(opts.Args) != "" {
		trimmed := strings.TrimSpace(body)
		if trimmed == "" {
			body = strings.TrimSpace(opts.Args)
		} else {
			body = trimmed + "\n\n" + strings.TrimSpace(opts.Args)
		}
	}
	// @file expansion, bounded by project root
	var lines []string
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "@") && !strings.Contains(trimmed, " ") {
			target := strings.TrimPrefix(trimmed, "@")
			if runtime.GOOS == "windows" && strings.HasPrefix(target, "/") {
				lines = append(lines, "[file import refused: outside project root]")
				continue
			}
			full := target
			if !filepath.IsAbs(target) {
				full = filepath.Join(opts.ProjectRoot, target)
			}
			if !within(opts.ProjectRoot, full) {
				lines = append(lines, "[file import refused: outside project root]")
				continue
			}
			data, err := os.ReadFile(full)
			if err != nil {
				lines = append(lines, line)
				continue
			}
			lines = append(lines, string(data))
			continue
		}
		// !`cmd` shell expansion
		if idx := strings.Index(trimmed, "!`"); idx >= 0 && strings.HasSuffix(trimmed, "`") {
			shellCmd := trimmed[idx+2 : len(trimmed)-1]
			if opts.ConfirmShell == nil || !opts.ConfirmShell(shellCmd) {
				lines = append(lines, "[shell expansion declined: "+shellCmd+"]")
				continue
			}
			out := runShell(shellCmd, opts.ProjectRoot, opts.ShellTimeout)
			lines = append(lines, line[:idx]+out)
			continue
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), nil
}

func resolveExistingSymlinks(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	cur := abs
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{real}, tail...)
			return filepath.Join(parts...)
		}
	}
}

func within(root, target string) bool {
	if root == "" {
		return false
	}
	if runtime.GOOS == "windows" && strings.HasPrefix(target, "/") {
		return false
	}
	rootAbs := resolveExistingSymlinks(root)
	tAbs := resolveExistingSymlinks(target)
	rel, err := filepath.Rel(rootAbs, tAbs)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

type syncOut struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncOut) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func runShell(command, dir string, timeout time.Duration) string {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := shellExec(ctx, command, dir)
	var out syncOut
	c.Stdout = &out
	c.Stderr = &out
	if err := c.Run(); err != nil {
		_, _ = out.Write([]byte(fmt.Sprintf("\n[command error: %v]", err)))
	}
	out.mu.Lock()
	defer out.mu.Unlock()
	return strings.TrimRight(out.b.String(), "\r\n")
}
