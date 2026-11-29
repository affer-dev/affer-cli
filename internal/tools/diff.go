package tools

import (
	"fmt"
	"strings"
)

// UnifiedDiff renders an LCS-based unified diff with 3 context lines.
func UnifiedDiff(oldS, newS, path string) string {
	return unifiedDiff(oldS, newS, path)
}

// unifiedDiff renders an LCS-based unified diff with 3 context lines.
func unifiedDiff(oldS, newS, path string) string {
	o := splitKeepEnds(oldS)
	n := splitKeepEnds(newS)

	type op struct {
		kind byte // ' ', '-', '+'
		line string
		on   int // 1-based line number in the source file for '-'/'
	}
	ol, nl := 1, 1
	var script []op
	i, j := 0, 0
	lcs := lcsTable(o, n)
	k := 0
	for k < len(lcs) || i < len(o) || j < len(n) {
		switch {
		case k < len(lcs) && i < len(o) && o[i] == lcs[k] && j < len(n) && n[j] == lcs[k]:
			script = append(script, op{kind: ' ', line: o[i]})
			i++
			j++
			k++
			ol++
			nl++
		case i < len(o) && (k >= len(lcs) || o[i] != lcs[k]):
			script = append(script, op{kind: '-', line: o[i]})
			i++
			ol++
		default:
			script = append(script, op{kind: '+', line: n[j]})
			j++
			nl++
		}
	}

	const ctxN = 3
	// find change indices
	var changes []int
	for idx, s := range script {
		if s.kind != ' ' {
			changes = append(changes, idx)
		}
	}
	if len(changes) == 0 {
		return "(no changes)"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", path, path)

	// group changes into hunks separated by >2*ctxN context lines
	hunkStart := max(0, changes[0]-ctxN)
	hunkEnd := min(len(script), changes[0]+ctxN+1)
	type hunk struct{ start, end int }
	var hunks []hunk
	for _, c := range changes[1:] {
		if c > hunkEnd+ctxN {
			hunks = append(hunks, hunk{hunkStart, hunkEnd})
			hunkStart = max(0, c-ctxN)
		}
		hunkEnd = min(len(script), c+ctxN+1)
	}
	hunks = append(hunks, hunk{hunkStart, hunkEnd})

	for _, h := range hunks {
		oStart, nStart := 0, 0
		for x := 0; x < h.start; x++ {
			if script[x].kind != '+' {
				oStart++
			}
			if script[x].kind != '-' {
				nStart++
			}
		}
		oCount, nCount := 0, 0
		for x := h.start; x < h.end; x++ {
			if script[x].kind != '+' {
				oCount++
			}
			if script[x].kind != '-' {
				nCount++
			}
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oStart+1, oCount, nStart+1, nCount)
		for x := h.start; x < h.end; x++ {
			emitLine(&b, script[x].kind, script[x].line)
		}
	}
	return b.String()
}

func emitLine(b *strings.Builder, kind byte, line string) {
	fmt.Fprintf(b, "%c%s\n", kind, line)
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func splitKeepEnds(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func lcsTable(a, b []string) []string {
	na, nb := len(a), len(b)
	if na*nb > 4_000_000 {
		return nil
	}
	dp := make([][]int, na+1)
	for i := range dp {
		dp[i] = make([]int, nb+1)
	}
	for i := na - 1; i >= 0; i-- {
		for j := nb - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var out []string
	i, j := 0, 0
	for i < na && j < nb {
		switch {
		case a[i] == b[j]:
			out = append(out, a[i])
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			i++
		default:
			j++
		}
	}
	return out
}
