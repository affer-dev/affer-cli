package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// pruned walk: skip these directory names (dotfiles allowed only .github).
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "dist": true, "build": true,
	"vendor": true, "__pycache__": true, ".venv": true, "venv": true, "target": true,
}

func registerGlob(r *Registry) {
	r.add(Def{
		Name:        "glob",
		Description: "Find files by glob pattern (supports **). Pruned walk: skips .git, node_modules, dist, build.",
		Params:      objSchema(map[string]any{"pattern": strP("glob pattern, e.g. src/**/*.go"), "path": strP("base directory (default project root)")}, "pattern"),
	}, func(ctx *Context, args map[string]any) Result {
		pattern := argStr(args, "pattern")
		base := absPath(ctx, argStr(args, "path"))
		if pattern == "" {
			return Result{IsErr: true, Output: "empty pattern"}
		}
		pattern = filepath.ToSlash(pattern)
		var matches []string
		err := pruneWalk(base, func(rel string, d os.DirEntry) error {
			if d.IsDir() {
				return nil
			}
			slashRel := filepath.ToSlash(rel)
			ok, _ := doublestar.Match(pattern, slashRel)
			if ok {
				matches = append(matches, filepath.ToSlash(filepath.Join(base, filepath.FromSlash(slashRel))))
			}
			return nil
		})
		if err != nil && len(matches) == 0 {
			return Result{IsErr: true, Output: err.Error()}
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

// pruneWalk is a directory walker that skips junk dirs and non-.github dotfiles.
func pruneWalk(root string, fn func(p string, d os.DirEntry) error) error {
	var walk func(dir, rel string) error
	walk = func(dir, rel string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil // unreadable dirs are skipped, not fatal
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() {
				if skipDirs[name] || strings.HasPrefix(name, ".") && name != ".github" {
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
		Description: "Regex search in files (or a single file path). Options: include glob, literal, case_insensitive, " +
			"output_mode content|files|count, head_limit. (?i) prefix works.",
		Params: objSchema(map[string]any{
			"pattern":         strP("regex"),
			"path":            strP("file or directory (default project root)"),
			"include":         strP("glob filter for filenames"),
			"literal":         map[string]any{"type": "boolean", "description": "treat pattern as literal text"},
			"case_insensitive": map[string]any{"type": "boolean"},
			"output_mode":     map[string]any{"type": "string", "enum": []any{"content", "files", "count"}},
			"head_limit":      map[string]any{"type": "integer"},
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
		include := argStr(args, "include")
		mode := argStr(args, "output_mode")
		if mode == "" {
			mode = "content"
		}
		headLimit := 200
		if v, ok := argInt(args, "head_limit"); ok && v > 0 {
			headLimit = v
		}

		info, statErr := os.Stat(root)
		if statErr != nil {
			return Result{IsErr: true, Output: statErr.Error()}
		}
		count, files, lines := 0, map[string]bool{}, 0
		var out strings.Builder
		if !info.IsDir() {
			scanFile(root, re, mode, &out, &count, &lines, headLimit, root, files)
		} else {
			_ = pruneWalk(root, func(rel string, d os.DirEntry) error {
				if d.IsDir() || count >= headLimit {
					return nil
				}
				if include != "" && !matchInclude(include, rel) {
					return nil
				}
				p := filepath.Join(root, rel)
				scanFile(p, re, mode, &out, &count, &lines, headLimit, p, files)
				return nil
			})
		}
		switch mode {
		case "files":
			var list []string
			for f := range files {
				list = append(list, f)
			}
			sort.Strings(list)
			return Result{Output: strings.Join(list, "\n")}
		case "count":
			return Result{Output: fmt.Sprintf("%d matches", count)}
		default:
			if lines >= headLimit {
				out.WriteString(fmt.Sprintf("\n[head_limit %d reached]", headLimit))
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

func scanFile(path string, re *regexp.Regexp, mode string, out *strings.Builder, count, lines *int, headLimit int, display string, files map[string]bool) {
	data, err := os.ReadFile(path)
	if err != nil || isBinary(data) {
		return
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	for i, line := range strings.Split(text, "\n") {
		if re.MatchString(line) {
			*count++
			if mode == "files" {
				files[display] = true
				return
			}
			if *lines >= headLimit {
				return
			}
			*lines++
			if mode == "count" {
				continue
			}
			// 400-byte UTF-8-safe line cap
			if len(line) > 400 {
				line = utf8Prefix(line, 400) + "…"
			}
			fmt.Fprintf(out, "%s:%d:%s\n", display, i+1, line)
		}
	}
}

func registerLs(r *Registry) {
	r.add(Def{
		Name:        "ls",
		Description: "Render a directory tree (max depth 8, 1000 entries). ignore: comma-separated name filter.",
		Params:      objSchema(map[string]any{"path": strP("directory"), "ignore": strP("comma-separated names to ignore")}),
	}, func(ctx *Context, args map[string]any) Result {
		root := absPath(ctx, argStr(args, "path"))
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
				if ignore[e.Name()] || skipDirs[e.Name()] || (strings.HasPrefix(e.Name(), ".") && e.Name() != ".github") {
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
