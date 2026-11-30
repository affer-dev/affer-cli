package tools

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxReadBytes = 250 * 1024
	maxLineChars = 2000
	diffCtxLines = 80 // capped unified diff preview lines
)

// lastReadMtimes guards edit against stale reads (path → mtime ns, per Context).
// It's stored on the Context instance so one session sees its own reads.
func (c *Context) noteRead(path string, mtime int64) {
	if c == nil {
		return
	}
	key := filepath.Clean(path)
	c.mtimesMu.Lock()
	defer c.mtimesMu.Unlock()
	if c.mtimes == nil {
		c.mtimes = map[string]int64{}
	}
	c.mtimes[key] = mtime
}

func (c *Context) lastReadMtime(path string) (int64, bool) {
	if c == nil {
		return 0, false
	}
	key := filepath.Clean(path)
	c.mtimesMu.Lock()
	defer c.mtimesMu.Unlock()
	if c.mtimes == nil {
		return 0, false
	}
	v, ok := c.mtimes[key]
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
		if kind := imageKind(data); kind != "" {
			return Result{IsErr: true, Output: fmt.Sprintf("%s appears to be a binary %s image (%d bytes); refusing to render as text", p, kind, len(data))}
		}
		if !utf8.Valid(data) || isBinary(data) {
			return Result{IsErr: true, Output: fmt.Sprintf("%s appears to be binary (%d bytes); refusing to render", p, len(data))}
		}
		if len(data) > maxReadBytes {
			n := maxReadBytes
			for n > 0 && !utf8.RuneStart(data[n]) {
				n--
			}
			data = data[:n]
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
				line = utf8Prefix(line, maxLineChars) + "…[line truncated]"
			}
			fmt.Fprintf(&b, "%6d\t%s\n", i+1, line)
		}
		ctx.noteRead(p, info.ModTime().UnixNano())
		return Result{Output: b.String()}
	})
}

func imageKind(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "PNG"
	case bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}):
		return "JPEG"
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return "GIF"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "WebP"
	default:
		return ""
	}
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

func prefixRunes(s string, count int) string {
	if count <= 0 || s == "" {
		return ""
	}
	n := 0
	for i := range s {
		if n == count {
			return s[:i]
		}
		n++
	}
	return s
}

func similarFiles(p string) string {
	dir := filepath.Dir(p)
	base := filepath.Base(p)
	prefix := prefixRunes(base, 3)
	if prefix == "" {
		return ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if strings.Contains(strings.ToLower(n), strings.ToLower(prefix)) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "\nDid you mean: " + strings.Join(names, ", ") + "?"
}

// staleReadError returns a non-empty error when an existing file has not
// been read in this session or changed since the last read.
func staleReadError(c *Context, path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	seen, ok := c.lastReadMtime(path)
	if !ok {
		return "file has not been read in this session; read it before editing"
	}
	if info.ModTime().UnixNano() != seen {
		return "stale read: file changed on disk since last read; read it again before editing"
	}
	return ""
}

func registerWrite(r *Registry) {
	r.add(Def{
		Name:        "write",
		Description: "Create or overwrite a file (mkdir -p, mode 0644). Refuses identical content. Existing files must have been read first.",
		Params: objSchema(map[string]any{
			"path":    strP("File path"),
			"content": strP("Full file content"),
		}, "path", "content"),
	}, func(ctx *Context, args map[string]any) Result {
		p := absPath(ctx, argStr(args, "path"))
		content := argStr(args, "content")
		if old, err := os.ReadFile(p); err == nil {
			if string(old) == content {
				return Result{IsErr: true, Output: "refusing to write: content identical to disk"}
			}
			if msg := staleReadError(ctx, p); msg != "" {
				return Result{IsErr: true, Output: msg}
			}
		}
		ctx.snapshotBefore(p)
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
			ctx.OnFileWrite(ctx.SessionID, p)
		}
		return Result{Output: fmt.Sprintf("wrote %d bytes to %s", len(content), p)}
	})
}

// detectCRLF reports whether the file content uses CRLF endings.
func detectCRLF(content string) bool {
	return strings.Contains(content, "\r\n")
}

// normalizeCRLF converts LF line endings in s to CRLF.
func normalizeCRLF(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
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

		// Stale-read guard: existing files must have been read/written this session
		// with an mtime matching what we last observed.
		if disk != nil {
			if msg := staleReadError(ctx, p); msg != "" {
				return Result{IsErr: true, Output: msg}
			}
		}

		var updated string
		if oldText == "" {
			if disk != nil {
				return Result{IsErr: true, Output: "refusing to overwrite existing file with empty oldText"}
			}
			updated = newText
		} else {
			// Match tolerating LF-vs-CRLF and convert replacement per edit.
			needle := oldText
			repl := newText
			if detectCRLF(orig) {
				if !detectCRLF(needle) {
					needle = normalizeCRLF(oldText)
				}
				if !detectCRLF(repl) {
					repl = normalizeCRLF(newText)
				}
			}
			count := strings.Count(orig, needle)
			if count == 0 {
				return Result{IsErr: true, Output: "oldText not found in " + p}
			}
			if count > 1 && !replaceAll {
				return Result{IsErr: true, Output: fmt.Sprintf("oldText matches %d times; pass replaceAll to replace every occurrence", count)}
			}
			if replaceAll {
				updated = strings.ReplaceAll(orig, needle, repl)
			} else {
				updated = strings.Replace(orig, needle, repl, 1)
			}
		}

		ctx.snapshotBefore(p)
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
			ctx.OnFileWrite(ctx.SessionID, p)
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
