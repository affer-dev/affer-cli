// Package subagents loads and manages .affer/agents/*.md definitions.
package subagents

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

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

// Builtin returns the built-in task agent.
func Builtin() Definition {
	return Definition{
		Name:        "task",
		Description: "General-purpose subagent for research and multi-step read-only tasks.",
		Tools:       []string{"read", "glob", "grep", "ls", "todo", "task", "bash_output"},
		MaxRounds:   10,
		Source:      "builtin",
	}
}

// parseFrontmatter splits a minimal `key: value` YAML-ish header from the body.
func parseFrontmatter(text string) (map[string]string, string) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	meta := map[string]string{}
	i := 0
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		i = 1
		for ; i < len(lines); i++ {
			l := strings.TrimSpace(lines[i])
			if l == "---" {
				i++
				break
			}
			if j := strings.Index(l, ":"); j > 0 {
				meta[strings.TrimSpace(l[:j])] = strings.TrimSpace(l[j+1:])
			}
		}
	}
	return meta, strings.Join(lines[i:], "\n")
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
	}
	if v, ok := meta["maxRounds"]; ok {
		var n int
		fmt.Sscanf(v, "%d", &n)
		if n > 0 {
			d.MaxRounds = n
		}
	}
	return d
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
			if d, err := parseFile(filepath.Join(dir, e.Name()), source); err == nil && d.Name != "" {
				if strings.ContainsAny(d.Name, `/\`) || strings.Contains(d.Name, "..") {
					continue // invalid names never load
				}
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
	if d.Name == "" {
		return fmt.Errorf("agent name is required")
	}
	if strings.ContainsAny(d.Name, `/\`) || strings.Contains(d.Name, "..") {
		return fmt.Errorf("agent name %q must not contain /, \\ or ..", d.Name)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", d.Name)
	if d.Description != "" {
		fmt.Fprintf(&b, "description: %s\n", d.Description)
	}
	if len(d.Tools) > 0 {
		fmt.Fprintf(&b, "tools: [%s]\n", strings.Join(d.Tools, ", "))
	}
	if d.Model != "" {
		fmt.Fprintf(&b, "model: %s\n", d.Model)
	}
	if d.MaxRounds > 0 {
		fmt.Fprintf(&b, "maxRounds: %d\n", d.MaxRounds)
	}
	b.WriteString("---\n")
	b.WriteString(d.System)
	path := filepath.Join(dir, d.Name+".md")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Delete removes an agent definition file (builtin cannot be deleted).
func Delete(dir, name string) error {
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return fmt.Errorf("invalid agent name %q", name)
	}
	return os.Remove(filepath.Join(dir, name+".md"))
}
