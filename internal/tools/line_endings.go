package tools

import (
	"sort"
	"strings"
)

type textMatch struct{ start, end int }

// textMatches compares normalized newlines but returns offsets into the
// original text. Mixed LF/CRLF files need no whole-file normalization.
func textMatches(text, needle string) []textMatch {
	needle = strings.ReplaceAll(needle, "\r\n", "\n")
	if needle == "" {
		return nil
	}
	var removed []int
	for from := 0; from < len(text); {
		i := strings.Index(text[from:], "\r\n")
		if i < 0 {
			break
		}
		i += from
		removed = append(removed, i-len(removed))
		from = i + 2
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	rawOffset := func(n int) int { return n + sort.SearchInts(removed, n) }
	var matches []textMatch
	for from := 0; from <= len(normalized)-len(needle); {
		i := strings.Index(normalized[from:], needle)
		if i < 0 {
			break
		}
		i += from
		end := i + len(needle)
		matches = append(matches, textMatch{rawOffset(i), rawOffset(end)})
		from = end
	}
	return matches
}

// replacementEndings reuses the replaced span's newline sequence and uses
// the nearest line ending for additional lines. Bytes outside the span stay intact.
func replacementEndings(text string, start, end int, replacement string) string {
	replacement = strings.ReplaceAll(replacement, "\r\n", "\n")
	eol := "\n"
	if i := strings.IndexByte(text[start:], '\n'); i >= 0 {
		if pos := start + i; pos > 0 && text[pos-1] == '\r' {
			eol = "\r\n"
		}
	} else if i := strings.LastIndexByte(text[:start], '\n'); i > 0 && text[i-1] == '\r' {
		eol = "\r\n"
	}
	span := text[start:end]
	var out strings.Builder
	for {
		i := strings.IndexByte(replacement, '\n')
		if i < 0 {
			out.WriteString(replacement)
			break
		}
		out.WriteString(replacement[:i])
		if j := strings.IndexByte(span, '\n'); j >= 0 {
			if j > 0 && span[j-1] == '\r' {
				out.WriteString("\r\n")
			} else {
				out.WriteByte('\n')
			}
			span = span[j+1:]
		} else {
			out.WriteString(eol)
		}
		replacement = replacement[i+1:]
	}
	return out.String()
}
