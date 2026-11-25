package ai

import (
	"github.com/affer-dev/affer/internal/schema"
	"github.com/google/uuid"
)

// normalizeMessages inserts synthetic isError tool_result parts so that every
// assistant tool_call part has a matching tool_result in a following user
// message. It never mutates the input slice.
func normalizeMessages(msgs []schema.Message) []schema.Message {
	// Collect tool_result CallIDs per message index.
	hasResult := make(map[string]bool)
	for _, m := range msgs {
		for _, p := range m.Parts {
			if p.Type == schema.PartToolResult && p.CallID != "" {
				hasResult[p.CallID] = true
			}
		}
	}

	out := make([]schema.Message, len(msgs))
	copy(out, msgs)
	changed := false
	for i := range out {
		if out[i].Role != schema.RoleAssistant {
			continue
		}
		var missing []string
		for _, p := range out[i].Parts {
			if p.Type == schema.PartToolCall && p.CallID != "" && !hasResult[p.CallID] {
				missing = append(missing, p.CallID)
			}
		}
		if len(missing) == 0 {
			continue
		}
		// Find the following message; it must be a user message to host the
		// synthetic results, otherwise create one.
		if i+1 < len(out) && out[i+1].Role == schema.RoleUser {
			prepend := make([]schema.Part, 0, len(missing)+len(out[i+1].Parts))
			for _, callID := range missing {
				prepend = append(prepend, syntheticToolResult(out[i], callID))
				hasResult[callID] = true
			}
			out[i+1].Parts = append(prepend, out[i+1].Parts...)
		} else {
			insert := make([]schema.Message, 0, len(out)+1)
			insert = append(insert, out[:i+1]...)
			m := schema.Message{
				ID:          uuid.NewString(),
				SessionID:   out[i].SessionID,
				Role:        schema.RoleUser,
				TimeCreated: out[i].TimeCreated + 1,
			}
			for _, callID := range missing {
				m.Parts = append(m.Parts, syntheticToolResult(out[i], callID))
				hasResult[callID] = true
			}
			insert = append(insert, m)
			insert = append(insert, out[i+1:]...)
			out = insert
		}
		changed = true
	}
	_ = changed
	return out
}

func syntheticToolResult(assistant schema.Message, callID string) schema.Part {
	var tool string
	for _, p := range assistant.Parts {
		if p.Type == schema.PartToolCall && p.CallID == callID {
			tool = p.Tool
			break
		}
	}
	return schema.Part{
		ID:      uuid.NewString(),
		Type:    schema.PartToolResult,
		CallID:  callID,
		Tool:    tool,
		Output:  "(tool result missing: call was interrupted)",
		IsError: true,
	}
}
