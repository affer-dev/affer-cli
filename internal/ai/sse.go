package ai

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
)

// sseMaxEvent is the maximum size of a single SSE event payload.
const sseMaxEvent = 4 << 20 // 4MB

// sseReader scans an SSE stream and yields each event's data payload.
// It is CRLF tolerant, ignores colon comment lines and joins multiple
// data: lines of one event with "\n".
type sseReader struct {
	br *bufio.Reader
}

func newSSEReader(r io.Reader) *sseReader {
	return &sseReader{br: bufio.NewReaderSize(r, 64<<10)}
}

// Next returns the next data payload, or io.EOF at clean stream end.
func (r *sseReader) Next() (string, error) {
	var buf bytes.Buffer
	for {
		line, err := r.br.ReadString('\n')
		trimmed := trimCRLF(line)
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		atEOF := errors.Is(err, io.EOF)
		if atEOF && trimmed == "" && buf.Len() == 0 {
			return "", io.EOF
		}
		switch {
		case trimmed == "":
			// Blank line dispatches the current event.
			if buf.Len() > 0 {
				return buf.String(), nil
			}
		case strings_startComment(trimmed):
			// comment line, ignore
		case hasField(trimmed, "data"):
			payload := fieldPayload(trimmed, "data")
			if buf.Len()+len(payload) > sseMaxEvent {
				return "", fmt.Errorf("ai: sse event exceeds %d bytes", sseMaxEvent)
			}
			if buf.Len() > 0 {
				buf.WriteByte('\n')
			}
			buf.WriteString(payload)
		default:
			// event:, id:, retry: or unknown fields are ignored
		}
		if atEOF {
			if buf.Len() > 0 {
				return buf.String(), nil
			}
			return "", io.EOF
		}
	}
}

func trimCRLF(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}

// strings_startComment reports whether a line is an SSE comment (":...").
func strings_startComment(line string) bool {
	return len(line) > 0 && line[0] == ':'
}

// hasField reports whether the line starts with "name:".
func hasField(line, name string) bool {
	if len(line) < len(name)+1 {
		return false
	}
	if line[:len(name)] != name {
		return false
	}
	rest := line[len(name):]
	return rest[0] == ':' || rest[0] == ' '
}

// fieldPayload extracts the value after "name:" with one optional space.
func fieldPayload(line, name string) string {
	rest := line[len(name):]
	if len(rest) > 0 && rest[0] == ':' {
		rest = rest[1:]
	}
	if len(rest) > 0 && rest[0] == ' ' {
		rest = rest[1:]
	}
	return rest
}
