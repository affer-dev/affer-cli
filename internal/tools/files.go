package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxReadBytes  = 250 * 1024
	maxLineChars  = 2000
	diffCtxLines  = 80 // capped unified diff preview lines
)

// lastReadMtimes guards edit against stale reads (path → mtime ns, per Context).
// It's stored on the Context instance so one session sees its own reads.
func (c *Context) noteRead(path string, mtime int64) {
	if c.mtimes == nil {
		c.mtimes = map[string]int64{}
	}
	c.mtimes[path] = mtime
}

func (c *Context) lastReadMtime(path string) (int64, bool) {
	if c.mtimes == nil {
		return 0, false
	}
	v, ok := c.mtimes[path]
	return v, ok
}

func registerRead(r *Registry) {
	r.add(Def{
		Name: "read",
		Description: "Read a text file with 1-based offset and limit (max 2000 lines). " +
			"Handles a 250KB cap, long-line cap, and binary detection; suggests similar files on miss.",
		Params: objSchema(map[string]any{
			"path":   strP("File path (absolute or project-relative)"),
			"offset": map[string]any{"type": "integer", "description": "1-based start line"},
			"limit":  map[string]any{"type": "integer", "description": "number of lines (1..2000)"},
		}, "path"),
	}, func(ctx *Context, args map[string]any) Result {
		p := absPath(ctx, argStr(args, "path"))
		if ctx.OnFileTouch != nil {
			ctx.OnFileTouch(p)
		}
		info, err := os.Stat(p)
		if err != nil {
			return Result{IsErr: true, Output: err.Error() + similarFiles(p)}
		}
		if info.IsDir() {
			return Result{IsErr: true, Output: p + " is a directory (use ls)"}
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		if !utf8.Valid(data) || isBinary(data) {
			return Result{IsErr: true, Output: fmt.Sprintf("%s appears to be binary (%d bytes); refusing to render", p, len(data))}
		}
		if len(data) > maxReadBytes {
			data = data[:maxReadBytes]
		}
		text := strings.ReplaceAll(string(data), "\r\n", "\n")
		lines := strings.Split(text, "\n")
		offset := 1
		if v, ok := argInt(args, "offset"); ok && v > 0 {
			offset = v
		}
		limit := 2000
		if v, ok := argInt(args, "limit"); ok && v >= 1 && v <= 2000 {
			limit = v
		}
		if offset > len(lines) {
			return Result{Output: fmt.Sprintf("[offset %d beyond end of file (%d lines)]", offset, len(lines))}
		}
		end := offset - 1 + limit
		if end > len(lines) {
			end = len(lines)
		}
		var b strings.Builder
		for i := offset - 1; i < end; i++ {
			line := lines[i]
			if len(line) > maxLineChars {
				line = line[:maxLineChars] + "…[line truncated]"
			}
			fmt.Fprintf(&b, "%6d\t%s\n", i+1, line)
		}
		ctx.noteRead(p, info.ModTime().UnixNano())
		return Result{Output: b.String()}
	})
}

func isBinary(data []byte) bool {
	probe := data
	if len(probe) > 8000 {
		probe = probe[:8000]
	}
	for _, b := range probe {
		if b == 0 {
			return true
		}
	}
	return false
}

func similarFiles(p string) string {
	dir := filepath.Dir(p)
	base := filepath.Base(p)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if strings.Contains(strings.ToLower(n), strings.ToLower(base[:min(len(base), 3)])) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "\nDid you mean: " + strings.Join(names, ", ") + "?"
}

func registerWrite(r *Registry) {
	r.add(Def{
		Name:        "write",
		Description: "Create or overwrite a file (mkdir -p, mode 0644). Refuses identical content.",
		Params: objSchema(map[string]any{
			"path":    strP("File path"),
			"content": strP("Full file content"),
		}, "path", "content"),
	}, func(ctx *Context, args map[string]any) Result {
		p := absPath(ctx, argStr(args, "path"))
		content := argStr(args, "content")
		if old, err := os.ReadFile(p); err == nil && string(old) == content {
			return Result{IsErr: true, Output: "refusing to write: content identical to disk"}
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		if info, err := os.Stat(p); err == nil {
			ctx.noteRead(p, info.ModTime().UnixNano())
		}
		if ctx.OnFileWrite != nil {
			ctx.OnFileWrite(p)
		}
		return Result{Output: fmt.Sprintf("wrote %d bytes to %s", len(content), p)}
	})
}

// detectCRLF reports whether the file content uses CRLF endings.
func detectCRLF(content string) bool {
	return strings.Contains(content, "\r\n")
}

// preserveCRLF converts LF edits back to CRLF when the original was CRLF.
func preserveCRLF(original, edited string) string {
	if detectCRLF(original) && !detectCRLF(edited) {
		return strings.ReplaceAll(edited, "\n", "\r\n")
	}
	return edited
}

func registerEdit(r *Registry) {
	r.add(Def{
		Name: "edit",
		Description: "Replace text in a file. Empty oldText creates a new file. " +
			"Requires the file to have been read first (stale-read guard) and a unique match unless replaceAll.",
		Params: objSchema(map[string]any{
			"path":       strP("File path"),
			"oldText":    strP("Text to replace (aliases: old_string). Empty creates a new file."),
			"newText":    strP("Replacement text (aliases: new_string)"),
			"replaceAll": map[string]any{"type": "boolean", "description": "replace every occurrence (alias: replace_all)"},
		}, "path"),
	}, func(ctx *Context, args map[string]any) Result {
		p := absPath(ctx, argStr(args, "path"))
		oldText := argStr(args, "oldText", "old_string")
		newText := argStr(args, "newText", "new_string")
		replaceAll := argBool(args, "replaceAll", "replace_all")

		disk, statErr := os.ReadFile(p)
		if statErr != nil {
			if oldText != "" {
				return Result{IsErr: true, Output: statErr.Error() + " (empty oldText creates a file)"}
			}
			disk = nil
		}
		orig := string(disk)

		// Stale-read guard: file must have been read/written this session with
		// an mtime not newer than what we saw.
		if disk != nil {
			if info, err := os.Stat(p); err == nil {
				if seen, ok := ctx.lastReadMtime(p); ok {
					if info.ModTime().UnixNano() != seen {
						return Result{IsErr: true, Output: "stale read: file changed on disk since last read; read it again before editing"}
					}
				}
			}
		}

		var updated string
		if oldText == "" {
			if disk != nil {
				return Result{IsErr: true, Output: "refusing to overwrite existing file with empty oldText"}
			}
			updated = newText
		} else {
			// match tolerating LF-vs-CRLF: normalize the needle to the file's endings
			needle := oldText
			if detectCRLF(orig) && !detectCRLF(needle) {
				needle = strings.ReplaceAll(oldText, "\n", "\r\n")
			}
			count := strings.Count(orig, needle)
			if count == 0 {
				return Result{IsErr: true, Output: "oldText not found in " + p}
			}
			if count > 1 && !replaceAll {
				return Result{IsErr: true, Output: fmt.Sprintf("oldText matches %d times; pass replaceAll to replace every occurrence", count)}
			}
			if replaceAll {
				updated = strings.ReplaceAll(orig, needle, newText)
			} else {
				updated = strings.Replace(orig, needle, newText, 1)
			}
			updated = preserveCRLF(orig, updated)
		}

		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		if err := os.WriteFile(p, []byte(updated), 0o644); err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		if info, err := os.Stat(p); err == nil {
			ctx.noteRead(p, info.ModTime().UnixNano())
		}
		if ctx.OnFileWrite != nil {
			ctx.OnFileWrite(p)
		}
		diff := unifiedDiff(orig, updated, p)
		if len(strings.Split(diff, "\n")) > diffCtxLines {
			diff = truncDiff(diff)
		}
		return Result{Output: "edited " + p + "\n" + diff}
	})
}

func truncDiff(d string) string {
	lines := strings.Split(d, "\n")
	return strings.Join(lines[:diffCtxLines], "\n") + fmt.Sprintf("\n[... diff truncated, %d more lines]", len(lines)-diffCtxLines)
}

// touchedClock is a monotonic helper for tests.
var touchedClock = time.Now
