// Package context builds the AFFER.md memory hierarchy and token budget.
package context

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DefaultContextPaths are checked at the project root.
var DefaultContextPaths = []string{
	"AFFER.md", "CLAUDE.md", "AGENTS.md", ".cursorrules", ".github/copilot-instructions.md",
}

// MemoryFile is one loaded memory document.
type MemoryFile struct {
	Path    string
	Content string
	Source  string // "user" | "parent" | "project" | "additional" | "subtree"
}

// Options configure loading.
type Options struct {
	Root            string
	Home            string // user config dir (e.g. ~/.config/affer)
	AdditionalDirs  []string
	ContextPaths    []string
	MaxImportDepth  int
}

// Load builds the memory hierarchy deduplicated by resolved path.
func Load(opts Options) ([]MemoryFile, error) {
	if opts.MaxImportDepth == 0 {
		opts.MaxImportDepth = 5
	}
	paths := opts.ContextPaths
	if len(paths) == 0 {
		paths = DefaultContextPaths
	}
	seen := map[string]bool{}
	var out []MemoryFile

	add := func(p, source string) {
		resolved, err := filepath.Abs(p)
		if err != nil {
			return
		}
		if seen[resolved] {
			return
		}
		seen[resolved] = true
		content, err := os.ReadFile(resolved)
		if err != nil {
			return
		}
		expanded, _ := ExpandImports(string(content), filepath.Dir(resolved), opts.MaxImportDepth)
		out = append(out, MemoryFile{Path: resolved, Content: expanded, Source: source})
	}

	// 1. user-level
	if opts.Home != "" {
		add(filepath.Join(opts.Home, "AFFER.md"), "user")
	}
	// 2. parents up to .git root
	if opts.Root != "" {
		var parents []string
		dir := filepath.Dir(opts.Root)
		for {
			parents = append(parents, dir)
			if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
				break
			}
			next := filepath.Dir(dir)
			if next == dir {
				break
			}
			dir = next
		}
		// closest-first ordering is more useful; reverse so root-most first
		for i := len(parents) - 1; i >= 0; i-- {
			add(filepath.Join(parents[i], "AFFER.md"), "parent")
			add(filepath.Join(parents[i], "CLAUDE.md"), "parent")
		}
		// 3. project root
		for _, p := range paths {
			add(filepath.Join(opts.Root, p), "project")
		}
	}
	// 4. additional dirs
	for _, d := range opts.AdditionalDirs {
		add(filepath.Join(d, "AFFER.md"), "additional")
	}
	return out, nil
}

// LoadSubtree loads AFFER.md/CLAUDE.md for a touched path's directory chain
// between the project root and the file.
func LoadSubtree(root, touchedPath string) []MemoryFile {
	var out []MemoryFile
	dir := filepath.Dir(touchedPath)
	rootAbs, _ := filepath.Abs(root)
	for {
		dirAbs, _ := filepath.Abs(dir)
		if !strings.HasPrefix(dirAbs, rootAbs) || dirAbs == rootAbs {
			break
		}
		for _, name := range []string{"AFFER.md", "CLAUDE.md"} {
			p := filepath.Join(dir, name)
			if data, err := os.ReadFile(p); err == nil {
				out = append(out, MemoryFile{Path: p, Content: string(data), Source: "subtree"})
			}
		}
		next := filepath.Dir(dir)
		if next == dir {
			break
		}
		dir = next
	}
	// closest to root first
	sort.SliceStable(out, func(i, j int) bool { return len(out[i].Path) < len(out[j].Path) })
	return out
}

// isWithinBoundary guards @import against path escapes.
func isWithinBoundary(baseDir, target string) bool {
	baseAbs, err := filepath.Abs(baseDir)
	if err != nil {
		return false
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel))
}

// ExpandImports expands @path imports recursively (depth-bounded), strictly
// inside the originating memory file's directory.
func ExpandImports(content, baseDir string, maxDepth int) (string, error) {
	if maxDepth <= 0 {
		return content, nil
	}
	var b strings.Builder
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "@") && !strings.Contains(trimmed, " ") {
			target := strings.TrimPrefix(trimmed, "@")
			full := target
			if !filepath.IsAbs(target) {
				full = filepath.Join(baseDir, target)
			}
			if !isWithinBoundary(baseDir, full) {
				b.WriteString("[import refused: " + target + " escapes " + baseDir + "]\n")
				continue
			}
			data, err := os.ReadFile(full)
			if err != nil {
				b.WriteString(line + "\n")
				continue
			}
			nested, _ := ExpandImports(string(data), filepath.Dir(full), maxDepth-1)
			b.WriteString(nested)
			if !strings.HasSuffix(nested, "\n") {
				b.WriteString("\n")
			}
			continue
		}
		b.WriteString(line + "\n")
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

// ComputeContextBudget returns remaining tokens for memory injection.
// Guards contextWindow <= 0.
func ComputeContextBudget(contextWindow int, reservedOutput int) int {
	if contextWindow <= 0 {
		return 0
	}
	budget := contextWindow - reservedOutput
	if budget < 0 {
		return 0
	}
	return budget
}

// Render joins memory files into a system-prompt section, respecting a
// character budget (approx 4 chars/token).
func Render(files []MemoryFile, tokenBudget int) string {
	if len(files) == 0 {
		return ""
	}
	maxChars := tokenBudget * 4
	if maxChars <= 0 {
		maxChars = 8000
	}
	var b strings.Builder
	for _, f := range files {
		section := "<!-- " + f.Source + ": " + f.Path + " -->\n" + f.Content + "\n\n"
		if b.Len()+len(section) > maxChars {
			remaining := maxChars - b.Len()
			if remaining > 200 {
				b.WriteString(section[:remaining] + "\n[... memory truncated at budget ...]\n")
			}
			break
		}
		b.WriteString(section)
	}
	return strings.TrimSpace(b.String())
}
