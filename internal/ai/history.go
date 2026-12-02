package ai

import (
	"fmt"
	"strings"

	"github.com/affer-dev/affer/internal/schema"
)

const (
	// pruneKeepRecent is the minimum number of newest tool results that are
	// always replayed in full.
	pruneKeepRecent = 8
	// pruneStep makes the shortened/intact boundary move in batches, so the
	// cached request prefix is invalidated once per batch rather than on
	// every new tool result.
	pruneStep = 8
	// pruneMinBudget and pruneMaxBudget bound the replayed tool-output
	// budget. The ceiling keeps per-round cost bounded on very large
	// context windows, where replaying everything stays expensive even
	// when cached.
	pruneMinBudget = 64 * 1024
	pruneMaxBudget = 256 * 1024
	// pruneKeepBytes is the size below which a result is never shortened.
	pruneKeepBytes = 1000
)

// PruneToolHistory limits stale tool payloads without deleting tool calls,
// breaking call/result pairs, or altering the stored transcript.
//
// Pruning starts only when the replayed tool output exceeds a budget scaled
// to the model's context window (a quarter of it, at ~4 chars per token,
// clamped to 64-256 KiB). Once active, every result older than a boundary
// is shortened to a head/tail excerpt. The boundary advances in steps of
// pruneStep results, keeping between pruneKeepRecent and
// pruneKeepRecent+pruneStep-1 recent results intact, so the provider's
// prompt cache stays valid between steps.
func PruneToolHistory(messages []schema.Message, contextWindow int) []schema.Message {
	budget := min(max(contextWindow, pruneMinBudget), pruneMaxBudget) // tokens*4 chars/4

	total, count := 0, 0
	for _, message := range messages {
		for _, part := range message.Parts {
			if part.Type == schema.PartToolResult {
				// Count what is actually replayed: capReplay bounds each result.
				total += min(len(part.Output), replayCapChars)
				count++
			}
		}
	}
	if total <= budget || count <= pruneKeepRecent {
		return messages
	}
	boundary := (count - pruneKeepRecent) / pruneStep * pruneStep
	if boundary <= 0 {
		return messages
	}
	out := append([]schema.Message(nil), messages...)
	index := 0
	for i, message := range messages {
		copied := false
		for j, part := range message.Parts {
			if part.Type != schema.PartToolResult {
				continue
			}
			index++
			if index > boundary || len(part.Output) <= pruneKeepBytes {
				continue
			}
			if !copied {
				out[i].Parts = append([]schema.Part(nil), message.Parts...)
				copied = true
			}
			recovery := recoveryNote(part.Output)
			part.Output = validUTF8Prefix(part.Output, 650) +
				fmt.Sprintf("\n[older %s output shortened from %d bytes; re-run a scoped read/search if needed]\n", part.Tool, len(part.Output)) +
				recovery +
				validUTF8Suffix(part.Output, 250)
			out[i].Parts[j] = part
		}
	}
	return out
}

// recoveryNote retains the registry's original saved-file path, omitted line
// range and read offset even when that marker sits in the discarded middle.
func recoveryNote(output string) string {
	var notes []string
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "[... ") && strings.Contains(line, "omitted.") &&
			(strings.Contains(line, " saved to ") || strings.Contains(line, "could not be saved")) {
			notes = append(notes, line)
		}
	}
	if len(notes) == 0 {
		return ""
	}
	return strings.Join(notes, "\n") + "\n"
}
