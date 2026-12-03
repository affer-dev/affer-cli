// Package subagents loads and manages .affer/agents/*.md definitions.
package subagents

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// DefaultMaxRounds leaves enough room for substantial research while keeping
// an explicit bound. Named profiles may choose their own positive limit.
const DefaultMaxRounds = 50

// Definition is one agent profile parsed from frontmatter + body.
type Definition struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tools       []string `json:"tools,omitempty"`
	Model       string   `json:"model,omitempty"`
	MaxRounds   int      `json:"maxRounds,omitempty"`
	System      string   `json:"-"`
	Source      string   `json:"source"` // "builtin" | "user" | "project"
	Path        string   `json:"path,omitempty"`
}

// Builtin returns the built-in task agent (nested task calls disallowed).
func Builtin() Definition {
	return Definition{
		Name:        "task",
		Description: "General-purpose subagent for research and multi-step read-only tasks.",
		Tools:       []string{"read", "glob", "grep", "ls", "todo"},
		MaxRounds:   DefaultMaxRounds,
		Source:      "builtin",
	}
}

// parseFrontmatter splits a minimal `key: value` YAML-ish header from the body.
func parseFrontmatter(text string) (map[string]string, string) {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	meta := map[string]string{}
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			l := strings.TrimSpace(lines[i])
			if l == "---" {
				for _, fl := range lines[1:i] {
					fl = strings.TrimSpace(fl)
					if j := strings.Index(fl, ":"); j > 0 {
						meta[strings.TrimSpace(fl[:j])] = strings.TrimSpace(fl[j+1:])
					}
				}
				return meta, strings.Join(lines[i+1:], "\n")
			}
		}
		// Unclosed opening ---: treat entire file as body rather than swallowing it.
		return meta, norm
	}
	return meta, norm
}

// parseList parses `[a, b]` or comma-separated values.
func parseList(v string) []string {
	v = strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(v), "]"), "[")
	var out []string
	for _, part := range strings.Split(v, ",") {
		p := strings.TrimSpace(strings.Trim(part, `"'`))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseFile(path, source string) (*Definition, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	d := parseContent(string(data), source)
	if d.Name == "" {
		d.Name = strings.TrimSuffix(filepath.Base(path), ".md")
	}
	d.Path = path
	return d, nil
}

// parseContent parses frontmatter+body text into a Definition.
func parseContent(text, source string) *Definition {
	meta, body := parseFrontmatter(text)
	name := meta["name"]
	d := &Definition{
		Name:        name,
		Description: meta["description"],
		Tools:       parseList(meta["tools"]),
		Model:       meta["model"],
		System:      strings.TrimSpace(body),
		Source:      source,
		MaxRounds:   DefaultMaxRounds,
	}
	if v, ok := meta["maxRounds"]; ok {
		var n int
		if parsed, err := strconv.Atoi(v); err == nil {
			n = parsed
		}
		if n > 0 {
			d.MaxRounds = n
		}
	}
	return d
}

func validateAgentName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("invalid agent name %q", name)
	}
	if strings.TrimSpace(name) != name || strings.ContainsAny(name, "/\\<>:\"|?*\r\n\x00") || strings.Contains(name, "..") {
		return fmt.Errorf("agent name %q contains invalid characters", name)
	}
	return nil
}

// LoadAll returns builtin + user + project agents (later sources win on name).
func LoadAll(userDir, projectDir string) []Definition {
	all := map[string]Definition{Builtin().Name: Builtin()}
	readDir := func(dir, source string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			if d, err := parseFile(filepath.Join(dir, e.Name()), source); err == nil && validateAgentName(d.Name) == nil {
				all[d.Name] = *d
			}
		}
	}
	readDir(userDir, "user")
	readDir(projectDir, "project")
	names := make([]string, 0, len(all))
	for n := range all {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]Definition, 0, len(names))
	for _, n := range names {
		out = append(out, all[n])
	}
	return out
}

// Get returns one agent by name.
func Get(userDir, projectDir, name string) (*Definition, bool) {
	for _, d := range LoadAll(userDir, projectDir) {
		if d.Name == name {
			return &d, true
		}
	}
	return nil, false
}

// Save writes a definition with name validation.
func Save(dir string, d Definition) error {
	if err := validateAgentName(d.Name); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	cleanOneLine := func(s string) string {
		return strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(s))
	}
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", d.Name)
	if d.Description != "" {
		fmt.Fprintf(&b, "description: %s\n", cleanOneLine(d.Description))
	}
	if len(d.Tools) > 0 {
		var cleanTools []string
		for _, t := range d.Tools {
			if ct := cleanOneLine(t); ct != "" {
				cleanTools = append(cleanTools, ct)
			}
		}
		if len(cleanTools) > 0 {
			fmt.Fprintf(&b, "tools: [%s]\n", strings.Join(cleanTools, ", "))
		}
	}
	if d.Model != "" {
		fmt.Fprintf(&b, "model: %s\n", cleanOneLine(d.Model))
	}
	if d.MaxRounds > 0 {
		fmt.Fprintf(&b, "maxRounds: %d\n", d.MaxRounds)
	}
	b.WriteString("---\n")
	b.WriteString(d.System)
	path := filepath.Join(dir, d.Name+".md")
	tmpFile, err := os.CreateTemp(dir, "."+d.Name+"-*.tmp")
	if err != nil {
		return err
	}
	tmp := tmpFile.Name()
	defer os.Remove(tmp)
	if _, err := tmpFile.WriteString(b.String()); err != nil {
		tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Delete removes an agent definition file (builtin cannot be deleted).
func Delete(dir, name string) error {
	if err := validateAgentName(name); err != nil {
		return err
	}
	return os.Remove(filepath.Join(dir, name+".md"))
}
