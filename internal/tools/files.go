package tools

import (
	"bytes"
	"fmt"
	"github.com/affer-dev/affer/internal/schema"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/affer-dev/affer/internal/paths"
)

const (
	maxReadBytes = MaxOutputBytes - 512 // reserve space for pagination metadata
	// Keep a complete read page below the providers' 12,000-character replay
	// cap, so its next offset cannot skip content removed by wire truncation.
	maxReadPageBytes = 10 * 1024
	maxLineChars     = 2000
	diffCtxLines     = 80 // capped unified diff preview lines
)

// lastReadMtimes guards edit against stale reads (path → mtime ns, per Context).
// It's stored on the Context instance so one session sees its own reads.
func (c *Context) noteRead(path string, mtime int64) {
	if c == nil {
		return
	}
	key := paths.CanonicalPath(path)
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
	key := paths.CanonicalPath(path)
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
		Description: "Read a text file before editing it. Paths are absolute or project-relative. " +
			"offset is a 1-based line number; limit defaults to 2000 lines. Pages hold up to 10 KiB plus metadata. " +
			"When more lines remain, the result reports the next offset; call read again with that offset. " +
			"Lines longer than 2000 bytes are explicitly marked as truncated. Binary files are refused.",
		Params: objSchema(map[string]any{
			"encoding": strP("auto (default), utf-8, utf-16le, utf-16be, windows-1252, or gbk"),
			"path":     strP("File path (absolute or project-relative)"),
			"offset":   map[string]any{"type": "integer", "description": "1-based start line"},
			"limit":    map[string]any{"type": "integer", "description": "number of lines (1..2000)"},
		}, "path"),
	}, func(ctx *Context, args map[string]any) Result {
		p := absPath(ctx, argStr(args, "path"))
		if err := ctx.CheckWorkspace(p); err != nil && !IsToolOutputFile(p) {
			return Result{IsErr: true, Output: err.Error()}
		}
		if ctx.CanReadPath != nil && !ctx.CanReadPath(p) {
			return Result{IsErr: true, Output: "read access denied: " + p}
		}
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
		data, err := readFileBounded(p, maxToolFileBytes)
		if err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		if kind := imageKind(data); kind != "" {
			if ctx.SupportsImages && len(data) <= 10*1024*1024 {
				mime := "image/" + strings.ToLower(kind)
				if kind == "JPEG" {
					mime = "image/jpeg"
				}
				return Result{Output: fmt.Sprintf("Image %s (%s, %d bytes) attached for visual inspection.", p, kind, len(data)),
					Attachments: []schema.AttachmentData{{Path: p, Mime: mime}}}
			}
			return Result{IsErr: true, Output: fmt.Sprintf("%s appears to be a binary %s image (%d bytes); refusing to render as text", p, kind, len(data))}
		}
		decoded, format, err := decodeFileText(data, argStr(args, "encoding"))
		if err != nil {
			return Result{IsErr: true, Output: p + ": " + err.Error()}
		}
		ctx.noteEncoding(p, format.name)
		text := strings.ReplaceAll(decoded, "\r\n", "\n")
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
		next := offset - 1
		for i := offset - 1; i < end; i++ {
			line := lines[i]
			if len(line) > maxLineChars {
				line = utf8Prefix(line, maxLineChars) + "…[line truncated]"
			}
			rendered := fmt.Sprintf("%6d\t%s\n", i+1, line)
			if b.Len()+len(rendered) > maxReadPageBytes {
				break
			}
			b.WriteString(rendered)
			next = i + 1
		}
		if next < len(lines) {
			fmt.Fprintf(&b, "[Showing lines %d-%d of %d; more content remains. Continue with read offset=%d.]\n",
				offset, next, len(lines), next+1)
		}
		if format.name != "utf-8" && format.name != "utf8" {
			fmt.Fprintf(&b, "[Decoded as %s; edits preserve this encoding.]\n", format.name)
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

const maxToolFileBytes = 64 * 1024 * 1024

func readFileBounded(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("file is %d bytes, exceeding the %d-byte safety limit; use shell commands to inspect a bounded portion", info.Size(), maxBytes)
	}
	return os.ReadFile(path)
}

// writeFileAtomic replaces regular files through a same-directory temporary
// file so interruption cannot leave a truncated destination. Symlinks are
// still written directly because replacing the link itself would change the
// user's intended target semantics.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return os.WriteFile(path, data, mode)
		}
		if info.Mode().Perm() != 0 {
			mode = info.Mode().Perm()
		}
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".affer-write-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func registerWrite(r *Registry) {
	r.add(Def{
		Name: "write",
		Description: "Create a new file with its complete content, creating parent directories as needed. " +
			"For a small change to an existing file, prefer edit or patch. Overwriting an existing file requires a prior read " +
			"in this session and fails if it changed on disk; re-read before retrying a stale-read error.",
		Params: objSchema(map[string]any{
			"path":    strP("File path"),
			"content": strP("Full file content"),
		}, "path", "content"),
	}, func(ctx *Context, args map[string]any) Result {
		p := absPath(ctx, argStr(args, "path"))
		if err := ctx.CheckWorkspace(p); err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		content := argStr(args, "content")
		encoded := []byte(content)
		if old, err := os.ReadFile(p); err == nil {
			_, format, err := decodeFileText(old, ctx.fileEncoding(p))
			if err != nil {
				return Result{IsErr: true, Output: err.Error()}
			}
			encoded, err = format.encode(content)
			if err != nil {
				return Result{IsErr: true, Output: err.Error()}
			}
			if bytes.Equal(old, encoded) {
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
		if err := writeFileAtomic(p, encoded, 0o644); err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		if info, err := os.Stat(p); err == nil {
			ctx.noteRead(p, info.ModTime().UnixNano())
		}
		if ctx.OnFileWrite != nil {
			ctx.OnFileWrite(ctx.SessionID, p)
		}
		return Result{Output: fmt.Sprintf("wrote %d bytes to %s", len(encoded), p)}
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
		Description: "Replace an exact text span in a file that was read in this session. " +
			"Copy oldText without read's line-number prefixes; include enough context for one unique match. " +
			"LF and CRLF match equivalently while surrounding line endings are preserved. " +
			"replaceAll intentionally replaces every occurrence. If matching fails or the file changed, re-read and correct oldText. " +
			"Empty oldText creates a new file and never overwrites an existing file.",
		Params: objSchema(map[string]any{
			"path":       strP("File path"),
			"oldText":    strP("Text to replace (aliases: old_string). Empty creates a new file."),
			"newText":    strP("Replacement text (aliases: new_string)"),
			"replaceAll": map[string]any{"type": "boolean", "description": "replace every occurrence (alias: replace_all)"},
		}, "path"),
	}, func(ctx *Context, args map[string]any) Result {
		p := absPath(ctx, argStr(args, "path"))
		if err := ctx.CheckWorkspace(p); err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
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
		orig, format, decodeErr := decodeFileText(disk, ctx.fileEncoding(p))
		if decodeErr != nil && disk != nil {
			return Result{IsErr: true, Output: decodeErr.Error()}
		}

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
			matches := textMatches(orig, oldText)
			count := len(matches)
			if count == 0 {
				return Result{IsErr: true, Output: "oldText not found in " + p +
					"; re-read the target lines and copy the exact text without line-number prefixes (LF/CRLF differences are already tolerated)" + closestContext(orig, oldText)}
			}
			if count > 1 && !replaceAll {
				return Result{IsErr: true, Output: fmt.Sprintf("oldText matches %d times; pass replaceAll to replace every occurrence", count)}
			}
			if !replaceAll {
				matches = matches[:1]
			}
			var b strings.Builder
			cursor := 0
			for _, m := range matches {
				b.WriteString(orig[cursor:m.start])
				b.WriteString(replacementEndings(orig, m.start, m.end, newText))
				cursor = m.end
			}
			b.WriteString(orig[cursor:])
			updated = b.String()
		}

		encoded, encodeErr := format.encode(updated)
		if encodeErr != nil {
			return Result{IsErr: true, Output: encodeErr.Error()}
		}
		ctx.snapshotBefore(p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		if err := writeFileAtomic(p, encoded, 0o644); err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		if info, err := os.Stat(p); err == nil {
			ctx.noteRead(p, info.ModTime().UnixNano())
		}
		if ctx.OnFileWrite != nil {
			ctx.OnFileWrite(ctx.SessionID, p)
		}
		diff := unifiedDiff(orig, updated, p)
		return Result{Output: "edited " + p + "\n" + diff}
	})
}

func truncDiff(d string) string {
	lines := strings.Split(d, "\n")
	return strings.Join(lines[:diffCtxLines], "\n") + fmt.Sprintf("\n[... diff truncated, %d more lines]", len(lines)-diffCtxLines)
}

// touchedClock is a monotonic helper for tests.
var touchedClock = time.Now
