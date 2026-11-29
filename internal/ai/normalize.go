package ai

import (
	"github.com/affer-dev/affer/internal/schema"
	"github.com/google/uuid"
)

// normalizeMessages inserts synthetic isError tool_result parts so that every
// assistant tool_call part has a matching tool_result in the immediately
// following user message. It never mutates the input slice.
func normalizeMessages(msgs []schema.Message) []schema.Message {
	out := make([]schema.Message, 0, len(msgs))
	for i := 0; i < len(msgs); i++ {
		m := msgs[i]
		m.Parts = append([]schema.Part(nil), m.Parts...)
		out = append(out, m)

		if m.Role != schema.RoleAssistant {
			continue
		}
		var calls []string
		for _, p := range m.Parts {
			if p.Type == schema.PartToolCall && p.CallID != "" {
				calls = append(calls, p.CallID)
			}
		}
		if len(calls) == 0 {
			continue
		}

		// Inspect the immediately following user message, if any.
		if i+1 < len(msgs) && msgs[i+1].Role == schema.RoleUser {
			next := msgs[i+1]
			next.Parts = append([]schema.Part(nil), next.Parts...)
			hasNext := make(map[string]bool)
			for _, p := range next.Parts {
				if p.Type == schema.PartToolResult && p.CallID != "" {
					hasNext[p.CallID] = true
				}
			}
			var prepend []schema.Part
			for _, callID := range calls {
				if !hasNext[callID] {
					prepend = append(prepend, syntheticToolResult(m, callID))
					hasNext[callID] = true
				}
			}
			if len(prepend) > 0 {
				next.Parts = append(prepend, next.Parts...)
			}
			out = append(out, next)
			i++ // consumed msgs[i+1]
			continue
		}

		// Otherwise synthesize an immediate user message with the missing results.
		syn := schema.Message{
			ID:          uuid.NewString(),
			SessionID:   m.SessionID,
			Role:        schema.RoleUser,
			TimeCreated: m.TimeCreated + 1,
		}
		for _, callID := range calls {
			syn.Parts = append(syn.Parts, syntheticToolResult(m, callID))
		}
		out = append(out, syn)
	}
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
