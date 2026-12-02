package tools

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/affer-dev/affer/internal/paths"
)

// ReplaySafeBytes is the largest tool result that reaches the model intact.
// Provider adapters cut every replayed tool result to ai.replayCapChars
// (12,000 bytes) by dropping its middle, so this must stay <= that cap.
// Larger results are saved under Context.OutputDir and replaced by an
// excerpt that names the saved file.
const ReplaySafeBytes = 11_500

const (
	spillMaxFiles   = 200
	spillMaxAge     = 7 * 24 * time.Hour
	spillPruneEvery = time.Minute
	spillRegistered = 1000
)

var spillState struct {
	sync.Mutex
	files     map[string]bool
	order     []string
	lastPrune time.Time
}

// DefaultOutputDir is where oversized tool results are saved by default.
func DefaultOutputDir() string { return filepath.Join(paths.DataDir(), "tool-output") }

// IsToolOutputFile reports whether path is a full-output file saved by this
// process for an oversized tool result. The permission engine lets read-only
// tools open these files without a workspace prompt.
func IsToolOutputFile(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	key := paths.CanonicalPath(path)
	spillState.Lock()
	defer spillState.Unlock()
	return spillState.files[key]
}

func registerSpill(path string) {
	key := paths.CanonicalPath(path)
	spillState.Lock()
	defer spillState.Unlock()
	if spillState.files == nil {
		spillState.files = map[string]bool{}
	}
	if spillState.files[key] {
		return
	}
	spillState.files[key] = true
	spillState.order = append(spillState.order, key)
	for len(spillState.order) > spillRegistered {
		delete(spillState.files, spillState.order[0])
		spillState.order = spillState.order[1:]
	}
}

var spillNameRe = regexp.MustCompile(`[^a-z0-9_]+`)

// saveFullOutput writes content to OutputDir and returns the file path.
func (c *Context) saveFullOutput(tool, content string) (string, error) {
	if c == nil || c.OutputDir == "" {
		return "", fmt.Errorf("no tool-output directory is configured")
	}
	if err := os.MkdirAll(c.OutputDir, 0o700); err != nil {
		return "", err
	}
	name := spillNameRe.ReplaceAllString(strings.ToLower(tool), "_")
	if name == "" || len(name) > 40 {
		name = "tool"
	}
	sum := sha256.Sum256([]byte(content))
	path := filepath.Join(c.OutputDir, fmt.Sprintf("%s-%s-%x.txt", name, time.Now().Format("20060102-150405"), sum[:6]))
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", err
	}
	registerSpill(path)
	pruneToolOutput(c.OutputDir, path, false)
	return path, nil
}

// pruneToolOutput drops saved outputs older than spillMaxAge and keeps at most
// spillMaxFiles. Failures are ignored: pruning is housekeeping.
func pruneToolOutput(dir, keep string, force bool) {
	spillState.Lock()
	if !force && time.Since(spillState.lastPrune) < spillPruneEvery {
		spillState.Unlock()
		return
	}
	spillState.lastPrune = time.Now()
	spillState.Unlock()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type saved struct {
		path string
		mod  time.Time
	}
	var files []saved
	cutoff := time.Now().Add(-spillMaxAge)
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if p == keep {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(p)
			continue
		}
		files = append(files, saved{p, info.ModTime()})
	}
	if extra := len(files) - (spillMaxFiles - 1); extra > 0 {
		sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
		for _, f := range files[:extra] {
			_ = os.Remove(f.path)
		}
	}
}

// spillText prepares saved output for the read tool: control characters that
// read refuses become U+FFFD, and lines longer than read's per-line cap are
// wrapped so every byte stays reachable with offset/limit.
func spillText(s string) (string, bool) {
	var b strings.Builder
	b.Grow(len(s) + len(s)/maxLineChars + 16)
	wrapped := false
	lineLen := 0
	for _, r := range s {
		if r == '\n' {
			b.WriteByte('\n')
			lineLen = 0
			continue
		}
		if unicode.IsControl(r) && r != '\r' && r != '\t' && r != '\f' && r != 0x1b {
			r = utf8.RuneError
		}
		size := utf8.RuneLen(r)
		if lineLen+size > maxLineChars {
			b.WriteByte('\n')
			lineLen = 0
			wrapped = true
		}
		b.WriteRune(r)
		lineLen += size
	}
	return b.String(), wrapped
}

// lineOf returns the 1-based line number of byte offset p in s.
func lineOf(s string, p int) int { return strings.Count(s[:p], "\n") + 1 }

// cutHead returns a prefix of s of at most n bytes, ending after a newline
// when one falls in the last half of the budget.
func cutHead(s string, n int) string {
	head := utf8Prefix(s, n)
	if len(head) == len(s) {
		return head
	}
	if i := strings.LastIndexByte(head, '\n'); i >= 0 && i+1 >= len(head)/2 {
		return head[:i+1]
	}
	return head
}

// cutTail returns a suffix of s of at most n bytes, starting after a newline
// when one falls in the first half of the budget.
func cutTail(s string, n int) string {
	tail := utf8Suffix(s, n)
	if len(tail) == len(s) {
		return tail
	}
	if i := strings.IndexByte(tail, '\n'); i >= 0 && i < len(tail)/2 {
		return tail[i+1:]
	}
	return tail
}

// excerpt keeps the head and tail of full within limit bytes, together with
// a marker naming the omitted lines. headShare is the head's part of the
// budget; 1 keeps only the head.
func excerpt(full string, limit int, headShare float64, marker func(first, last, bytes int) string) string {
	if len(full) <= limit {
		return full
	}
	lines := strings.Count(full, "\n") + 1
	// The marker's numbers are not known before cutting; reserve room for
	// the widest ones plus slack for format differences.
	budget := limit - len(marker(lines, lines, len(full))) - 32
	if budget <= 0 {
		return utf8Prefix(marker(1, lines, len(full)), limit)
	}
	head := cutHead(full, int(float64(budget)*headShare))
	tail := ""
	if headShare < 1 {
		tail = cutTail(full[len(head):], budget-len(head))
	}
	for {
		end := len(full) - len(tail)
		if end <= len(head) {
			return full
		}
		out := head + marker(lineOf(full, len(head)), lineOf(full, end-1), end-len(head)) + tail
		if len(out) <= limit || tail == "" {
			return utf8Prefix(out, limit)
		}
		tail = utf8Suffix(tail, len(tail)-(len(out)-limit))
	}
}

// replaySafe returns output unchanged when it fits in ReplaySafeBytes.
// Otherwise it saves the full text and returns a head+tail excerpt naming
// the saved file and the omitted line range.
func (c *Context) replaySafe(tool, output string) string {
	return c.replaySafeWithSuffix(tool, output, "")
}

// replaySafeWithSuffix is replaySafe for output whose suffix, such as an exit
// status line, must stay visible after the excerpt.
func (c *Context) replaySafeWithSuffix(tool, body, suffix string) string {
	if len(body)+len(suffix) <= ReplaySafeBytes {
		return body + suffix
	}
	full, wrapped := spillText(body + suffix)
	shownBody, _ := spillText(body) // a prefix of full: line numbers agree
	path, err := c.saveFullOutput(tool, full)
	total := strings.Count(full, "\n") + 1
	return excerpt(shownBody, ReplaySafeBytes-len(suffix), 0.6, func(first, last, bytes int) string {
		return omittedNote(first, last, bytes, total, len(full), path, wrapped, err)
	}) + suffix
}

func omittedNote(first, last, bytes, totalLines, totalBytes int, path string, wrapped bool, saveErr error) string {
	span := fmt.Sprintf("lines %d-%d (%d bytes)", first, last, bytes)
	if first == last {
		span = fmt.Sprintf("part of line %d (%d bytes)", first, bytes)
	}
	if saveErr != nil {
		return fmt.Sprintf("\n[... %s omitted. The full output (%d lines, %d bytes) could not be saved (%v); narrow the command or request to see the rest ...]\n",
			span, totalLines, totalBytes, saveErr)
	}
	wrap := ""
	if wrapped {
		wrap = " Lines longer than 2000 bytes were wrapped in that file."
	}
	return fmt.Sprintf("\n[... %s omitted. Full output (%d lines, %d bytes) saved to %s; view the omitted part with read offset=%d limit=%d.%s ...]\n",
		span, totalLines, totalBytes, path, first, min(2000, last-first+1), wrap)
}
