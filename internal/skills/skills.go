// Package skills loads and manages SKILL.md definitions from user and project
// skill directories.
package skills

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const maxScanDepth = 6

// Skill is one discovered SKILL.md instruction module.
type Skill struct {
	ID                     string `json:"id"`
	Name                   string `json:"name"`
	Description            string `json:"description,omitempty"`
	Body                   string `json:"-"`
	Path                   string `json:"path,omitempty"`
	Source                 string `json:"source"` // "user" | "project"
	DisableModelInvocation bool   `json:"disableModelInvocation,omitempty"`
}

// Load discovers skills from userDir (e.g. ~/.config/affer/skills) and
// projectDir (e.g. <root>/.affer/skills), returning deterministic sorted entries.
func Load(userDir, projectDir string) []Skill {
	var out []Skill
	scan := func(root, source string) {
		if strings.TrimSpace(root) == "" {
			return
		}
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			return
		}
		var files []string
		rootClean := filepath.Clean(root)
		_ = filepath.WalkDir(rootClean, func(path string, d os.DirEntry, werr error) error {
			if werr != nil {
				return nil
			}
			rel, rerr := filepath.Rel(rootClean, path)
			if rerr != nil {
				return nil
			}
			if rel != "." && strings.HasPrefix(d.Name(), ".") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			depth := 0
			if rel != "." {
				depth = strings.Count(filepath.ToSlash(rel), "/") + 1
			}
			if d.IsDir() {
				if depth > maxScanDepth {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Name() == "SKILL.md" || (depth == 1 && strings.HasSuffix(d.Name(), ".md")) {
				files = append(files, path)
			}
			return nil
		})
		sort.Strings(files)
		for _, path := range files {
			if sk, ok := parseSkillFile(rootClean, path, source); ok {
				out = append(out, sk)
			}
		}
	}
	scan(userDir, "user")
	scan(projectDir, "project")
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		}
		return out[i].Source < out[j].Source
	})
	return out
}

// Find locates a loaded skill by name or ID (case-insensitive). Project skills
// override user skills when both share the same name.
func Find(list []Skill, name string) (Skill, bool) {
	q := strings.TrimSpace(strings.ToLower(name))
	if q == "" {
		return Skill{}, false
	}
	var match *Skill
	for i := range list {
		sk := &list[i]
		if strings.ToLower(sk.Name) == q || strings.ToLower(sk.ID) == q {
			if sk.Source == "project" || match == nil {
				match = sk
			}
		}
	}
	if match == nil {
		return Skill{}, false
	}
	return *match, true
}

func parseSkillFile(root, path, source string) (Skill, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Skill{}, false
	}
	meta, body := splitFrontmatter(string(data))
	dir := filepath.Dir(path)
	id := filepath.Base(dir)
	if dir == root && filepath.Base(path) != "SKILL.md" {
		id = strings.TrimSuffix(filepath.Base(path), ".md")
	} else if dir == root {
		id = filepath.Base(root)
	}
	name := strings.TrimSpace(meta["name"])
	if name == "" {
		name = id
	}
	desc := strings.TrimSpace(meta["description"])
	disableModel := strings.EqualFold(strings.TrimSpace(meta["disable-model-invocation"]), "true")
	return Skill{
		ID:                     id,
		Name:                   name,
		Description:            desc,
		Body:                   strings.TrimSpace(body),
		Path:                   path,
		Source:                 source,
		DisableModelInvocation: disableModel,
	}, true
}

func splitFrontmatter(raw string) (map[string]string, string) {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	meta := map[string]string{}
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			t := strings.TrimSpace(lines[i])
			if t == "---" {
				for _, fl := range lines[1:i] {
					fl = strings.TrimSpace(fl)
					if j := strings.Index(fl, ":"); j > 0 {
						k := strings.ToLower(strings.TrimSpace(fl[:j]))
						v := strings.Trim(strings.TrimSpace(fl[j+1:]), `"'`)
						meta[k] = v
					}
				}
				return meta, strings.Join(lines[i+1:], "\n")
			}
		}
	}
	return meta, norm
}
