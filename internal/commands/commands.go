// Package commands implements custom slash commands from .md files.
package commands

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Command is a loaded custom command.
type Command struct {
	Name        string `json:"name"`  // e.g. "project:sub:fix"
	Description string `json:"description,omitempty"`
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
			body, desc := splitDescription(string(data))
			out = append(out, Command{Name: name, Description: desc, Body: body, Path: path, Source: source})
			return nil
		})
	}
	scan(userDir, "user", "user")
	scan(projectDir, "project", "project")
	return out
}

// splitDescription pulls an optional leading `---` frontmatter description.
func splitDescription(text string) (body, desc string) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				return strings.Join(lines[i+1:], "\n"), desc
			}
			if strings.HasPrefix(strings.TrimSpace(lines[i]), "description:") {
				desc = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), "description:"))
			}
		}
	}
	return text, desc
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

// Expand substitutes $ARGUMENTS, $NAME, @file (root-bounded) and !`cmd`.
// It uses literal replacement (no regex $& / $1 expansion).
func Expand(cmd Command, opts ExpandOptions) (string, error) {
	body := cmd.Body
	body = strings.ReplaceAll(body, "$ARGUMENTS", opts.Args)
	body = strings.ReplaceAll(body, "$NAME", cmd.Name)
	for _, kv := range strings.Fields(opts.Args) {
		if i := strings.Index(kv, "="); i > 0 {
			key := strings.ToUpper(kv[:i])
			val := kv[i+1:]
			body = strings.ReplaceAll(body, "$"+key, val)
		}
	}
	// @file expansion, bounded by project root
	var lines []string
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "@") && !strings.Contains(trimmed, " ") {
			target := strings.TrimPrefix(trimmed, "@")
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

func within(root, target string) bool {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	tAbs, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootAbs, tAbs)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel))
}

func runShell(command, dir string, timeout time.Duration) string {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := shellExec(ctx, command, dir)
	var out bytes.Buffer
	c.Stdout = &out
	c.Stderr = &out
	if err := c.Run(); err != nil {
		out.WriteString(fmt.Sprintf("\n[command error: %v]", err))
	}
	return out.String()
}
