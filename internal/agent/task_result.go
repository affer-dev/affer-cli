package agent

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/tools"
)

// CollectTaskResult consumes a helper's event stream without retaining its
// transcript. Only the last round's text is returned, together with an honest
// completion status. Partial findings remain available when a helper stops early.
func CollectTaskResult(events <-chan schema.AgentEvent) (string, error) {
	var current strings.Builder
	var last string
	var completion *schema.AgentEvent
	truncated := false
	roundText := func() string {
		text, _ := extractThinking(current.String())
		// A truncated stream may end inside a thinking tag. Do not return
		// that unfinished scratch block as a helper's final answer.
		fences := fenceIntervals(text)
		for _, name := range thinkTagNames {
			tag := "<" + name + ">"
			for from := 0; from < len(text); {
				i := strings.Index(text[from:], tag)
				if i < 0 {
					break
				}
				i += from
				if !inAny(fences, i) {
					text = text[:i]
					break
				}
				from = i + len(tag)
			}
		}
		if truncated {
			text += "\n[helper final answer truncated; request narrower findings]"
		}
		return text
	}
	for ev := range events {
		switch ev.Type {
		case "text_delta":
			if remaining := tools.MaxOutputBytes - 128 - current.Len(); remaining > 0 && !truncated {
				text := ev.Text
				if len(text) > remaining {
					n := remaining
					for n > 0 && !utf8.RuneStart(text[n]) {
						n--
					}
					text = text[:n]
					truncated = true
				}
				current.WriteString(text)
			} else if ev.Text != "" {
				truncated = true
			}
		case "round_end":
			last = roundText()
			current.Reset()
			truncated = false
		case "complete":
			copy := ev
			completion = &copy
		}
	}
	if current.Len() > 0 {
		last = roundText()
	}
	if completion == nil {
		return last, fmt.Errorf("helper stream ended without a completion status; findings may be incomplete")
	}
	if completion.Reason != schema.CompleteDone {
		return last, fmt.Errorf("helper stopped (%s): %s; findings may be incomplete", completion.Reason, completion.Message)
	}
	if strings.TrimSpace(last) == "" {
		return "", fmt.Errorf("helper completed without a final summary")
	}
	return last, nil
}
