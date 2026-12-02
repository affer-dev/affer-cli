package tools

import (
	"fmt"
	"strings"
)

func closestContext(text, needle string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	first := ""
	for _, line := range strings.Split(strings.ReplaceAll(needle, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			first = strings.TrimSpace(line)
			break
		}
	}
	if first == "" || len(lines) == 0 {
		return ""
	}
	first = strings.ToLower(prefixRunes(strings.Join(strings.Fields(first), " "), 300))
	words := strings.Fields(first)
	grams := map[string]int{}
	target := []rune(first)
	for i := 1; i < len(target); i++ {
		grams[string(target[i-1:i+1])]++
	}
	best, bestScore := 0, -1
	for i, line := range lines {
		line = strings.ToLower(prefixRunes(strings.Join(strings.Fields(line), " "), 300))
		score := 0
		for _, word := range words {
			if strings.Contains(line, word) {
				score += len(word)
			}
		}
		if strings.TrimSpace(line) == first {
			score += len(first) + 1
		}
		// Bounded character-pair similarity also finds a misspelled identifier
		// when no whole token matches. Avoid quadratic edit-distance work on
		// every source line, especially for generated or minified files.
		runes := []rune(line)
		seen := map[string]int{}
		common := 0
		for j := 1; j < len(runes); j++ {
			gram := string(runes[j-1 : j+1])
			if seen[gram] < grams[gram] {
				common++
				seen[gram]++
			}
		}
		if denom := len(target) + len(runes) - 2; denom > 0 {
			if similarity := 2000 * common / denom; similarity >= 250 {
				score += similarity
			}
		}
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	if bestScore <= 0 {
		return ""
	}
	var out strings.Builder
	fmt.Fprintf(&out, "\nClosest context near line %d (re-read before retrying):\n", best+1)
	for i := max(0, best-1); i < min(len(lines), best+3); i++ {
		fmt.Fprintf(&out, "%6d\t%s\n", i+1, utf8Prefix(lines[i], 300))
	}
	return out.String()
}
