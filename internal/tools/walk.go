package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// Pruned walks skip generated/dependency directories, while keeping dotfiles.
var skipDirs = map[string]bool{
	".git": true, "node_modules": true,
	"__pycache__": true, ".venv": true, "venv": true,
}

func registerGlob(r *Registry) {
	r.add(Def{
		Name: "glob",
		Description: "Find files by an absolute or project-relative glob such as src/**/*.go. Supports ** across directories. " +
			"Uses Git's ignore rules when available and always skips common generated/dependency directories. " +
			"Returns at most 100 sorted paths with the full match count when truncated; narrow pattern or path to see more.",
		Params: objSchema(map[string]any{"pattern": strP("relative or absolute glob, e.g. src/**/*.go"), "path": strP("base directory (default project root)"),
			"include_ignored": map[string]any{"type": "boolean", "description": "include Git-ignored and dependency folders; .git remains excluded"}}, "pattern"),
	}, func(ctx *Context, args map[string]any) Result {
		pattern := argStr(args, "pattern")
		base := absPath(ctx, argStr(args, "path"))
		if pattern == "" {
			return Result{IsErr: true, Output: "empty pattern"}
		}
		pattern = filepath.ToSlash(pattern)
		if absoluteBase, relative := SplitAbsoluteGlob(pattern); absoluteBase != "" {
			base, pattern = absoluteBase, relative
		}
		if err := ctx.CheckWorkspace(base); err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		if _, err := doublestar.Match(pattern, ""); err != nil {
			return Result{IsErr: true, Output: "invalid glob pattern: " + err.Error()}
		}
		var matches []string
		err := pruneWalk(base, func(rel string, d os.DirEntry) error {
			if d.IsDir() {
				return nil
			}
			if ctx.CheckWorkspace(filepath.Join(base, rel)) != nil {
				return nil
			}
			if ctx.CanReadPath != nil && !ctx.CanReadPath(filepath.Join(base, rel)) {
				return nil
			}
			slashRel := filepath.ToSlash(rel)
			ok, _ := doublestar.Match(pattern, slashRel)
			if ok {
				matches = append(matches, filepath.ToSlash(filepath.Join(base, filepath.FromSlash(slashRel))))
			}
			return nil
		}, argBool(args, "include_ignored"))
		if err != nil {
			return Result{IsErr: true, Output: strings.Join(matches, "\n") + "\nSearch incomplete: " + err.Error()}
		}
		sort.Strings(matches)
		note := ""
		if len(matches) > 100 {
			note = fmt.Sprintf("\n[showing first 100 of %d matches]", len(matches))
			matches = matches[:100]
		}
		return Result{Output: strings.Join(matches, "\n") + note}
	})
}

// SplitAbsoluteGlob extracts the search root from an absolute pattern. The
// permission engine uses the same resolver as glob to check its actual root.
func SplitAbsoluteGlob(pattern string) (base, relative string) {
	pattern = filepath.ToSlash(pattern)
	if runtime.GOOS == "windows" {
		pattern = filepath.ToSlash(normalizeMSYSDrive(pattern))
	}
	if !filepath.IsAbs(filepath.FromSlash(pattern)) {
		return "", pattern
	}
	cut := strings.IndexAny(pattern, "*?[{")
	if cut < 0 {
		cut = len(pattern)
	}
	if separator := strings.LastIndex(pattern[:cut], "/"); separator >= 0 {
		return filepath.Clean(filepath.FromSlash(pattern[:separator+1])), pattern[separator+1:]
	}
	return "", pattern
}

// pruneWalk keeps dotfiles and applies Git ignores when available; its fallback
// skips common generated/dependency directories.
func pruneWalk(root string, fn func(p string, d os.DirEntry) error, includeIgnored ...bool) error {
	all := len(includeIgnored) > 0 && includeIgnored[0]
	if !all {
		if handled, err := gitFileWalk(root, fn); handled {
			return err
		}
	}
	var walk func(dir, rel string) error
	walk = func(dir, rel string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() {
				if name == ".git" || !all && skipDirs[name] {
					continue
				}
				childRel := name
				if rel != "" {
					childRel = rel + "/" + name
				}
				if err := walk(filepath.Join(dir, name), childRel); err != nil {
					return err
				}
			}
			childRel := name
			if rel != "" {
				childRel = rel + "/" + name
			}
			if err := fn(childRel, e); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(root, "")
}

func registerGrep(r *Registry) {
	r.add(Def{
		Name: "grep",
		Description: "Search a file or directory with a Go/RE2 regular expression (no lookarounds or backreferences). Use literal=true for exact text. " +
			"include is a filename/path glob; case_insensitive=true or (?i) enables case folding. " +
			"output_mode=content returns path:line:text; files returns matching paths; count counts matching lines in all files. " +
			"head_limit (default 200) limits displayed content lines or paths, never the count. " +
			"Truncation reports shown and total counts. Uses Git ignore rules when available, skips common dependency " +
			"directories and binary files. Narrow path or include before searching an entire project.",
		Params: objSchema(map[string]any{
			"pattern":          strP("regex"),
			"path":             strP("file or directory (default project root)"),
			"include":          strP("glob filter for filenames"),
			"literal":          map[string]any{"type": "boolean", "description": "treat pattern as literal text"},
			"case_insensitive": map[string]any{"type": "boolean"},
			"output_mode":      map[string]any{"type": "string", "enum": []any{"content", "files", "count"}},
			"head_limit":       map[string]any{"type": "integer"},
			"context":          map[string]any{"type": "integer", "description": "surrounding context lines, 0..50, like grep -C"},
			"before_context":   map[string]any{"type": "integer", "description": "preceding context lines, 0..50, like grep -B"},
			"after_context":    map[string]any{"type": "integer", "description": "following context lines, 0..50, like grep -A"},
			"include_ignored":  map[string]any{"type": "boolean", "description": "include ignored and dependency folders; .git remains excluded"},
		}, "pattern"),
	}, func(ctx *Context, args map[string]any) Result {
		pattern := argStr(args, "pattern")
		if pattern == "" {
			return Result{IsErr: true, Output: "empty pattern"}
		}
		caseIns := argBool(args, "case_insensitive")
		if strings.HasPrefix(pattern, "(?i)") {
			caseIns = true
			pattern = strings.TrimPrefix(pattern, "(?i)")
		}
		if argBool(args, "literal") {
			pattern = regexp.QuoteMeta(pattern)
		}
		if caseIns {
			pattern = "(?i)" + pattern
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return Result{IsErr: true, Output: "bad regex: " + err.Error()}
		}
		root := absPath(ctx, argStr(args, "path"))
		if err := ctx.CheckWorkspace(root); err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		include := argStr(args, "include")
		mode := argStr(args, "output_mode")
		if mode == "" {
			mode = "content"
		}
		headLimit := 200
		if v, ok := argInt(args, "head_limit"); ok && v > 0 {
			headLimit = v
		}
		before, after := 0, 0
		if v, ok := argInt(args, "context", "C"); ok {
			before, after = min(50, max(0, v)), min(50, max(0, v))
		}
		if v, ok := argInt(args, "before_context", "before", "B"); ok {
			before = min(50, max(0, v))
		}
		if v, ok := argInt(args, "after_context", "after", "A"); ok {
			after = min(50, max(0, v))
		}

		info, statErr := os.Stat(root)
		if statErr != nil {
			return Result{IsErr: true, Output: statErr.Error()}
		}
		count, files, lines := 0, map[string]bool{}, 0
		displayFull := false
		var out strings.Builder
		if !info.IsDir() {
			if err := ctx.CheckWorkspace(root); err != nil {
				return Result{IsErr: true, Output: err.Error()}
			}
			if ctx.CanReadPath != nil && !ctx.CanReadPath(root) {
				return Result{IsErr: true, Output: "read access denied: " + root}
			}
			if err := scanFile(root, re, mode, &out, &count, &lines, headLimit, root, files, &displayFull, before, after); err != nil {
				return Result{IsErr: true, Output: "Search incomplete: " + err.Error()}
			}
		} else {
			walkErr := pruneWalk(root, func(rel string, d os.DirEntry) error {
				if d.IsDir() {
					return nil
				}
				if include != "" && !matchInclude(include, rel) {
					return nil
				}
				p := filepath.Join(root, rel)
				if ctx.CheckWorkspace(p) != nil {
					return nil
				}
				if ctx.CanReadPath != nil && !ctx.CanReadPath(p) {
					return nil
				}
				return scanFile(p, re, mode, &out, &count, &lines, headLimit, p, files, &displayFull, before, after)
			}, argBool(args, "include_ignored"))
			if walkErr != nil {
				return Result{IsErr: true, Output: out.String() + "\nSearch incomplete: " + walkErr.Error()}
			}
		}
		switch mode {
		case "files":
			var list []string
			for f := range files {
				list = append(list, f)
			}
			sort.Strings(list)
			total := len(list)
			shown := 0
			for _, path := range list {
				if shown >= headLimit || out.Len()+len(path)+1 > maxReadBytes {
					break
				}
				out.WriteString(path + "\n")
				shown++
			}
			if shown < total {
				fmt.Fprintf(&out, "[showing first %d of %d matching files; narrow path/include or increase head_limit]\n", shown, total)
			}
			return Result{Output: strings.TrimSuffix(out.String(), "\n")}
		case "count":
			return Result{Output: fmt.Sprintf("%d matches", count)}
		default:
			if count > lines {
				fmt.Fprintf(&out, "[showing first %d of %d matching lines; narrow path/include or increase head_limit]\n", lines, count)
			}
			return Result{Output: out.String()}
		}
	})
}

func matchInclude(include, rel string) bool {
	inc := filepath.ToSlash(include)
	slashRel := filepath.ToSlash(rel)
	if strings.Contains(inc, "/") {
		ok, _ := doublestar.Match(inc, slashRel)
		return ok
	}
	ok, _ := doublestar.Match(inc, filepath.Base(slashRel))
	return ok
}

func scanFile(path string, re *regexp.Regexp, mode string, out *strings.Builder, count, lines *int, headLimit int, display string, files map[string]bool, displayFull *bool, contextLines ...int) error {
	data, err := readFileBounded(path, maxToolFileBytes)
	if err != nil {
		return err
	}
	decoded, _, err := decodeFileText(data, "auto")
	if err != nil {
		return nil // binary/unsupported text is deliberately excluded
	}
	text := strings.ReplaceAll(decoded, "\r\n", "\n")
	sourceLines := strings.Split(text, "\n")
	if sourceLines[len(sourceLines)-1] == "" {
		sourceLines = sourceLines[:len(sourceLines)-1]
	}
	before, after := 0, 0
	if len(contextLines) == 2 {
		before, after = contextLines[0], contextLines[1]
	}
	lastPrinted := -1
	for i, line := range sourceLines {
		if re.MatchString(line) {
			*count++
			if mode == "files" {
				files[display] = true
				return nil
			}
			if *displayFull || *lines >= headLimit && i > lastPrinted {
				continue
			}
			if mode == "count" {
				continue
			}
			for j := max(lastPrinted+1, i-before); j <= min(len(sourceLines)-1, i+after); j++ {
				match := re.MatchString(sourceLines[j])
				if match && *lines >= headLimit {
					break
				}
				value := sourceLines[j]
				if len(value) > 400 {
					value = utf8Prefix(value, 400) + "…"
				}
				delimiter := ":"
				if !match {
					delimiter = "-"
				}
				rendered := fmt.Sprintf("%s%s%d%s%s\n", display, delimiter, j+1, delimiter, value)
				if out.Len()+len(rendered) > maxReadBytes {
					*displayFull = true
					break
				}
				out.WriteString(rendered)
				lastPrinted = j
				if match {
					*lines++
				}
			}
		}
	}
	return nil
}

func registerLs(r *Registry) {
	r.add(Def{
		Name:        "ls",
		Description: "Render a directory tree (max depth 8, 1000 entries). ignore: comma-separated name filter.",
		Params:      objSchema(map[string]any{"path": strP("directory"), "ignore": strP("comma-separated names to ignore")}),
	}, func(ctx *Context, args map[string]any) Result {
		root := absPath(ctx, argStr(args, "path"))
		if err := ctx.CheckWorkspace(root); err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		info, statErr := os.Stat(root)
		if statErr != nil {
			return Result{IsErr: true, Output: statErr.Error()}
		}
		if !info.IsDir() {
			return Result{IsErr: true, Output: root + " is a file (use read)"}
		}
		ignore := map[string]bool{}
		for _, n := range strings.Split(argStr(args, "ignore"), ",") {
			if n = strings.TrimSpace(n); n != "" {
				ignore[n] = true
			}
		}
		var b strings.Builder
		entries := 0
		var walk func(dir, prefix string, depth int)
		walk = func(dir, prefix string, depth int) {
			if depth > 8 || entries >= 1000 {
				return
			}
			list, err := os.ReadDir(dir)
			if err != nil {
				return
			}
			visible := make([]os.DirEntry, 0, len(list))
			for _, e := range list {
				if ctx.CheckWorkspace(filepath.Join(dir, e.Name())) != nil {
					continue
				}
				if ctx.CanReadPath != nil && !ctx.CanReadPath(filepath.Join(dir, e.Name())) {
					continue
				}
				if ignore[e.Name()] || skipDirs[e.Name()] {
					continue
				}
				visible = append(visible, e)
			}
			sort.Slice(visible, func(i, j int) bool {
				if visible[i].IsDir() != visible[j].IsDir() {
					return visible[i].IsDir()
				}
				return visible[i].Name() < visible[j].Name()
			})
			for i, e := range visible {
				if entries >= 1000 {
					b.WriteString(prefix + "... [1000-entry cap]\n")
					return
				}
				entries++
				connector, last := "├── ", i == len(visible)-1
				if last {
					connector = "└── "
				}
				b.WriteString(prefix + connector + e.Name() + dirSuffix(e) + "\n")
				if e.IsDir() {
					child := prefix + "│   "
					if last {
						child = prefix + "    "
					}
					walk(filepath.Join(dir, e.Name()), child, depth+1)
				}
			}
		}
		walk(root, "", 1)
		if b.Len() == 0 {
			return Result{Output: "(empty)"}
		}
		return Result{Output: b.String()}
	})
}

func dirSuffix(e os.DirEntry) string {
	if e.IsDir() {
		return "/"
	}
	return ""
}
