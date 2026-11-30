package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PatchOp is one operation parsed from a Begin Patch block.
type PatchOp struct {
	Kind    string // update | add | delete | move
	Path    string
	MoveTo  string
	Chunks  []PatchChunk
	Content string // for add
}

// PatchChunk is a hunk of - / + lines with optional context.
type PatchChunk struct {
	Old string
	New string
}

// ParsePatchText parses the `*** Begin Patch` ... `*** End Patch` format.
func ParsePatchText(text string) ([]PatchOp, error) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var ops []PatchOp
	in := false
	var cur *PatchOp
	var oldLines, newLines []string
	var trailingBlanks int
	var hasDiff bool
	flushBlanks := func() {
		for trailingBlanks > 0 {
			oldLines = append(oldLines, "")
			newLines = append(newLines, "")
			trailingBlanks--
		}
	}
	flushChunk := func() {
		trailingBlanks = 0
		if cur != nil && hasDiff && (len(oldLines) > 0 || len(newLines) > 0) {
			cur.Chunks = append(cur.Chunks, PatchChunk{
				Old: strings.Join(oldLines, "\n"),
				New: strings.Join(newLines, "\n"),
			})
		}
		oldLines, newLines = nil, nil
		hasDiff = false
	}
	for _, ln := range lines {
		switch {
		case strings.TrimSpace(ln) == "*** Begin Patch":
			in = true
		case strings.TrimSpace(ln) == "*** End Patch":
			flushChunk()
			return ops, nil
		case !in:
			continue
		case strings.HasPrefix(ln, "*** Update File: "):
			flushChunk()
			ops = append(ops, PatchOp{Kind: "update", Path: strings.TrimSpace(strings.TrimPrefix(ln, "*** Update File: "))})
			cur = &ops[len(ops)-1]
		case strings.HasPrefix(ln, "*** Add File: "):
			flushChunk()
			ops = append(ops, PatchOp{Kind: "add", Path: strings.TrimSpace(strings.TrimPrefix(ln, "*** Add File: "))})
			cur = &ops[len(ops)-1]
		case strings.HasPrefix(ln, "*** Delete File: "):
			flushChunk()
			ops = append(ops, PatchOp{Kind: "delete", Path: strings.TrimSpace(strings.TrimPrefix(ln, "*** Delete File: "))})
			cur = &ops[len(ops)-1]
		case strings.HasPrefix(ln, "*** Move to: "):
			if cur == nil {
				return nil, fmt.Errorf("Move to without a preceding file header")
			}
			cur.MoveTo = strings.TrimSpace(strings.TrimPrefix(ln, "*** Move to: "))
		case strings.HasPrefix(ln, "@@"):
			flushChunk() // optional hunk headers are tolerated, content continues
		case strings.HasPrefix(ln, "-"):
			flushBlanks()
			hasDiff = true
			oldLines = append(oldLines, strings.TrimPrefix(ln, "-"))
		case strings.HasPrefix(ln, "+"):
			flushBlanks()
			hasDiff = true
			newLines = append(newLines, strings.TrimPrefix(ln, "+"))
		case ln == "" && (cur == nil || (len(oldLines) == 0 && len(newLines) == 0)):
			continue
		case ln == "":
			// Defer unprefixed blank lines so separator/trailing blanks are dropped cleanly.
			trailingBlanks++
		default:
			// context line
			flushBlanks()
			oldLines = append(oldLines, strings.TrimPrefix(ln, " "))
			newLines = append(newLines, strings.TrimPrefix(ln, " "))
		}
	}
	if !in {
		return nil, fmt.Errorf("missing *** Begin Patch header")
	}
	flushChunk()
	if len(ops) == 0 {
		return nil, fmt.Errorf("no file operations found in patch")
	}
	return ops, nil
}

// PatchPaths lists every path a patch touches (incl. MoveTo destinations).
func PatchPaths(ops []PatchOp) []string {
	var out []string
	for _, op := range ops {
		out = append(out, op.Path)
		if op.MoveTo != "" {
			out = append(out, op.MoveTo)
		}
	}
	return out
}

// ApplyPatch validates ALL operations in memory first (all-or-nothing),
// preserves CRLF endings, and applies to disk. Snapshot callbacks fire per file.
func ApplyPatch(ctx *Context, patchText string) (string, error) {
	ops, err := ParsePatchText(patchText)
	if err != nil {
		return "", err
	}
	if ctx.OnFileTouch != nil {
		for _, p := range PatchPaths(ops) {
			ctx.OnFileTouch(absPath(ctx, p))
		}
	}

	// Phase 1: read originals + compute new states entirely in memory.
	type pending struct {
		path    string
		content string
		write   bool
		delete  bool
		moveSrc string
	}
	var plan []pending
	origs := map[string]string{} // path → original content (CRLF preserved)

	for _, op := range ops {
		abs := absPath(ctx, op.Path)
		switch op.Kind {
		case "add":
			if _, err := os.Stat(abs); err == nil {
				return "", fmt.Errorf("Add File: %s already exists", op.Path)
			}
			content := op.Content
			if content == "" && len(op.Chunks) > 0 {
				var parts []string
				for _, ch := range op.Chunks {
					parts = append(parts, ch.New)
				}
				content = strings.Join(parts, "\n")
			}
			plan = append(plan, pending{path: abs, content: content, write: true})
		case "delete":
			data, err := os.ReadFile(abs)
			if err != nil {
				return "", fmt.Errorf("Delete File: %s: %w", op.Path, err)
			}
			origs[abs] = string(data)
			plan = append(plan, pending{path: abs, delete: true})
		case "move":
			data, err := os.ReadFile(abs)
			if err != nil {
				return "", fmt.Errorf("Move: %s: %w", op.Path, err)
			}
			origs[abs] = string(data)
			dst := absPath(ctx, op.MoveTo)
			if _, err := os.Stat(dst); err == nil {
				return "", fmt.Errorf("Move to destination %s already exists", op.MoveTo)
			}
			plan = append(plan, pending{path: dst, content: string(data), write: true, moveSrc: abs})
		case "update":
			data, err := os.ReadFile(abs)
			if err != nil {
				return "", fmt.Errorf("Update File: %s: %w", op.Path, err)
			}
			orig := string(data)
			origs[abs] = orig
			// `*** Move to:` may follow an Update header
			var moveSrc string
			if op.MoveTo != "" {
				dst := absPath(ctx, op.MoveTo)
				if _, err := os.Stat(dst); err == nil {
					return "", fmt.Errorf("Move to destination %s already exists", op.MoveTo)
				}
				moveSrc = abs
			}
			updated := orig
			origCRLF := detectCRLF(orig)
			for _, ch := range op.Chunks {
				oldNeedle := ch.Old
				repl := ch.New
				if origCRLF {
					if !detectCRLF(oldNeedle) {
						oldNeedle = normalizeCRLF(oldNeedle)
					}
					if !detectCRLF(repl) {
						repl = normalizeCRLF(repl)
					}
				}
				start, end, count := findPatchMatch(updated, oldNeedle)
				if count == 0 {
					// Fuzz levels 1..2: trailing whitespace, then leading+trailing whitespace per line.
					start, end, count = findFuzzedPatchMatch(updated, ch.Old)
					if count == 0 {
						return "", fmt.Errorf("patch context not found in %s", op.Path)
					}
				}
				if count > 1 {
					return "", fmt.Errorf("patch context matches %d times in %s (ambiguous)", count, op.Path)
				}
				updated = updated[:start] + repl + updated[end:]
			}
			if moveSrc != "" {
				plan = append(plan, pending{path: absPath(ctx, op.MoveTo), content: updated, write: true, moveSrc: abs})
			} else {
				plan = append(plan, pending{path: abs, content: updated, write: true})
			}
		}
	}

	// Phase 2: commit (write destinations before deleting move sources).
	var summary strings.Builder
	for _, p := range plan {
		if p.delete {
			ctx.snapshotBefore(p.path)
			if err := os.Remove(p.path); err != nil {
				return "", err
			}
			summary.WriteString("deleted " + p.path + "\n")
			continue
		}
		if p.write {
			ctx.snapshotBefore(p.path)
			if p.moveSrc != "" {
				ctx.snapshotBefore(p.moveSrc)
			}
			if err := os.MkdirAll(filepath.Dir(p.path), 0o755); err != nil {
				return "", err
			}
			if err := os.WriteFile(p.path, []byte(p.content), 0o644); err != nil {
				return "", err
			}
			if info, err := os.Stat(p.path); err == nil {
				ctx.noteRead(p.path, info.ModTime().UnixNano())
			}
			if p.moveSrc != "" {
				if err := os.Remove(p.moveSrc); err != nil {
					return "", fmt.Errorf("move source remove %s: %w", p.moveSrc, err)
				}
				summary.WriteString("moved " + p.moveSrc + " → " + p.path + "\n")
			} else {
				summary.WriteString("updated " + p.path + "\n")
			}
			if ctx.OnFileWrite != nil {
				ctx.OnFileWrite(ctx.SessionID, p.path)
			}
		}
	}
	return summary.String(), nil
}

func findPatchMatch(doc, needle string) (int, int, int) {
	if needle == "" {
		return 0, 0, strings.Count(doc, needle)
	}
	first := strings.Index(doc, needle)
	if first < 0 {
		return 0, 0, 0
	}
	count := strings.Count(doc, needle)
	return first, first + len(needle), count
}

// findFuzzedPatchMatch performs line-level whitespace fuzzing (levels 1 and 2)
// and returns exact byte offsets in doc so indentation/endings outside the span stay intact.
func findFuzzedPatchMatch(doc, rawOld string) (int, int, int) {
	oldNorm := strings.ReplaceAll(rawOld, "\r\n", "\n")
	oldLines := strings.Split(oldNorm, "\n")
	if len(oldLines) == 0 {
		return 0, 0, 0
	}
	type lineSpan struct {
		start int
		end   int // excludes \r and \n
		raw   string
	}
	var docLines []lineSpan
	pos := 0
	for pos <= len(doc) {
		idx := strings.IndexByte(doc[pos:], '\n')
		var rawEnd, nextPos int
		if idx < 0 {
			rawEnd = len(doc)
			nextPos = len(doc) + 1
		} else {
			rawEnd = pos + idx
			nextPos = rawEnd + 1
		}
		contentEnd := rawEnd
		if contentEnd > pos && doc[contentEnd-1] == '\r' {
			contentEnd--
		}
		docLines = append(docLines, lineSpan{start: pos, end: contentEnd, raw: doc[pos:contentEnd]})
		pos = nextPos
	}
	if len(oldLines) > len(docLines) {
		return 0, 0, 0
	}
	matchWith := func(norm func(string) string) (int, int, int) {
		firstStart, firstEnd, count := 0, 0, 0
		for i := 0; i <= len(docLines)-len(oldLines); i++ {
			ok := true
			for k := 0; k < len(oldLines); k++ {
				if norm(docLines[i+k].raw) != norm(oldLines[k]) {
					ok = false
					break
				}
			}
			if ok {
				if count == 0 {
					firstStart = docLines[i].start
					firstEnd = docLines[i+len(oldLines)-1].end
				}
				count++
			}
		}
		return firstStart, firstEnd, count
	}
	// Fuzz level 1: trailing whitespace.
	if s, e, c := matchWith(func(l string) string { return strings.TrimRight(l, " \t") }); c > 0 {
		return s, e, c
	}
	// Fuzz level 2: leading and trailing whitespace.
	return matchWith(strings.TrimSpace)
}

func registerPatch(r *Registry) {
	r.add(Def{
		Name: "patch",
		Description: "Apply a multi-file `*** Begin Patch` block (Update/Add/Delete/Move to). " +
			"All-or-nothing: every operation is validated before any file is touched.",
		Params: objSchema(map[string]any{
			"patch_text": strP("the patch (alias: patch)"),
		}, "patch_text"),
	}, func(ctx *Context, args map[string]any) Result {
		text := argStr(args, "patch_text", "patch")
		if strings.TrimSpace(text) == "" {
			return Result{IsErr: true, Output: "empty patch"}
		}
		out, err := ApplyPatch(ctx, text)
		if err != nil {
			return Result{IsErr: true, Output: err.Error()}
		}
		return Result{Output: out}
	})
}
