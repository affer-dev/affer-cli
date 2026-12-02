package agent

import (
	"strings"

	"github.com/affer-dev/affer/internal/schema"
)

// coalesceStreamParts joins unsigned deltas while preserving phase boundaries
// and every signed/opaque part, including metadata without text. Anthropic
// signature deltas finish the preceding thinking block rather than opening a
// separate block; other providers' metadata remains on its original part.
func coalesceStreamParts(chunks []schema.Part) []schema.Part {
	var out []schema.Part
	var buf strings.Builder
	var kind schema.PartType
	var extra any
	flush := func() {
		if buf.Len() > 0 || extra != nil {
			out = append(out, schema.Part{ID: newID("part"), Type: kind, Text: buf.String(), ExtraContent: extra})
		}
		buf.Reset()
		extra = nil
	}
	for _, part := range chunks {
		if signature := thinkingSignature(part.ExtraContent); part.Type == schema.PartReasoning && part.Text == "" && signature != "" {
			if kind != schema.PartReasoning || (extra != nil && thinkingSignature(extra) == "") {
				flush()
			}
			kind = schema.PartReasoning
			extra = map[string]any{"anthropic": map[string]any{"signature": thinkingSignature(extra) + signature}}
			continue
		}
		if part.ExtraContent != nil {
			flush()
			part.ID = newID("part")
			out = append(out, part)
			kind = ""
			continue
		}
		if kind != part.Type || extra != nil {
			flush()
			kind = part.Type
		}
		buf.WriteString(part.Text)
	}
	flush()
	// Legacy inline thinking tags are still removed from persisted visible
	// text. Metadata stays on its original text part even if extraction makes
	// that part empty.
	var cleaned []schema.Part
	for _, part := range out {
		if part.Type != schema.PartText {
			cleaned = append(cleaned, part)
			continue
		}
		text, thoughts := extractThinking(part.Text)
		part.Text = text
		if text != "" || part.ExtraContent != nil {
			cleaned = append(cleaned, part)
		}
		for _, thought := range thoughts {
			if thought != "" {
				cleaned = append(cleaned, schema.Part{ID: newID("part"), Type: schema.PartReasoning, Text: thought})
			}
		}
	}
	return cleaned
}

func thinkingSignature(extra any) string {
	m, _ := extra.(map[string]any)
	a, _ := m["anthropic"].(map[string]any)
	s, _ := a["signature"].(string)
	return s
}
