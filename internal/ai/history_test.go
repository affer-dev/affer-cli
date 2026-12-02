package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/affer-dev/affer/internal/schema"
)

func toolHistory(n, size int) []schema.Message {
	var messages []schema.Message
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("call-%d", i)
		messages = append(messages,
			schema.Message{Role: schema.RoleAssistant, Parts: []schema.Part{{Type: schema.PartReasoning, ExtraContent: map[string]any{"openai_responses": map[string]any{"id": id, "encrypted_content": "opaque"}}}, {Type: schema.PartToolCall, CallID: id, Tool: "read"}}},
			schema.Message{Role: schema.RoleUser, Parts: []schema.Part{{Type: schema.PartToolResult, CallID: id, Tool: "read", Output: strings.Repeat("界", size/3)}}},
		)
	}
	return messages
}

func TestPruneToolHistoryBatchesAndPreservesReplayMetadata(t *testing.T) {
	before := toolHistory(16, 12000)
	pruned := PruneToolHistory(before, 64000)
	for i := 0; i < 16; i++ {
		result := pruned[i*2+1].Parts[0]
		if (i < 8) != strings.Contains(result.Output, "older read output shortened") {
			t.Fatalf("wrong batch boundary at %d", i)
		}
		if !utf8.ValidString(result.Output) {
			t.Fatalf("split Unicode at %d", i)
		}
		if len(before[i*2+1].Parts[0].Output) != 12000 {
			t.Fatal("stored history mutated")
		}
		if !reflect.DeepEqual(pruned[i*2].Parts, before[i*2].Parts) {
			t.Fatal("reasoning/tool metadata changed")
		}
	}
	between := PruneToolHistory(toolHistory(23, 12000), 64000)
	for i := 0; i < len(pruned); i++ {
		if !reflect.DeepEqual(pruned[i].Parts, between[i].Parts) {
			t.Fatalf("cached prefix changed before next batch at %d", i)
		}
	}
	normalized := normalizeMessages(pruned)
	if !reflect.DeepEqual(normalized, pruned) {
		t.Fatal("normalization lost metadata or changed complete call/result pairs")
	}
	large := PruneToolHistory(before, 1000000)
	if !reflect.DeepEqual(large, before) {
		t.Fatal("context-scaled budget ignored")
	}
}

func TestPruningPreservesSavedOutputRecoveryMarkerInMiddle(t *testing.T) {
	messages := toolHistory(16, 11400)
	marker := "[... lines 137-940 (28000 bytes) omitted. Full output (1070 lines, 39000 bytes) saved to C:\\Users\\example\\tool-output\\bash-20261201-result.txt; view the omitted part with read offset=137 limit=804. Lines longer than 2000 bytes were wrapped in that file. ...]"
	output := strings.Repeat("head line\n", 600) + marker + "\n" + strings.Repeat("tail line\n", 400)
	messages[1].Parts[0].Output = output
	pruned := PruneToolHistory(messages, 64000)
	if !strings.Contains(pruned[1].Parts[0].Output, marker) {
		t.Fatalf("saved output is no longer recoverable: %s", pruned[1].Parts[0].Output)
	}
	if messages[1].Parts[0].Output != output {
		t.Fatal("stored recovery output mutated")
	}
	if !strings.Contains(pruned[1].Parts[0].Output, "shortened") {
		t.Fatal("fixture did not exercise pruning")
	}
}

func TestEstimateInputTokensUsesReplaySize(t *testing.T) {
	req := ChatRequest{Messages: []schema.Message{{Role: schema.RoleUser, Parts: []schema.Part{{Type: schema.PartToolResult, Output: strings.Repeat("x", 1000000)}}}}}
	if estimate := estimateInputTokens(req); estimate > 4000 {
		t.Fatalf("estimated unreplayed output: %d tokens", estimate)
	}
}

func TestAnthropicOrdersToolResultsBeforeEveryOtherUserBlock(t *testing.T) {
	p := newAnthropicProvider(ProviderConfig{})
	req := ChatRequest{Model: "test", Messages: []schema.Message{{Role: schema.RoleUser, Parts: []schema.Part{
		{Type: schema.PartContext, Text: "host context"},
		{Type: schema.PartToolResult, CallID: "first", Output: "first result"},
		{Type: schema.PartAttachment, Path: "notes.txt", Mime: "text/plain", Text: "attachment"},
		{Type: schema.PartToolResult, CallID: "second", Output: "second result"},
	}}}}
	raw, err := p.buildBody(req, req.Messages, 4096, false)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Messages []struct {
			Content []struct {
				Type   string `json:"type"`
				ToolID string `json:"tool_use_id"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	blocks := body.Messages[0].Content
	if len(blocks) != 4 || blocks[0].Type != "tool_result" || blocks[0].ToolID != "first" || blocks[1].Type != "tool_result" || blocks[1].ToolID != "second" || blocks[2].Type != "text" || blocks[3].Type != "text" {
		t.Fatalf("tool results were interleaved: %+v", blocks)
	}
}

func TestProviderInstancesShareHTTPTransport(t *testing.T) {
	first, second := newHTTPClient(), newHTTPClient()
	if first.Transport == nil || first.Transport != second.Transport {
		t.Fatal("provider instances do not share a connection pool")
	}
	provider := newAnthropicProvider(ProviderConfig{})
	if err := provider.Close(); err != nil {
		t.Fatal(err)
	}
	if third := newHTTPClient(); third.Transport != first.Transport {
		t.Fatal("provider Close replaced the shared transport")
	}
}

func TestAnthropicUsagePropagatesUnknownPricing(t *testing.T) {
	ch := make(chan schema.AiEvent, 1)
	st := anthropicStream{ctx: context.Background(), ch: ch, price: schema.ModelPrice{PricingUnknown: true}, usage: schema.Usage{Input: 10, Output: 5}}
	st.emitUsage()
	event := <-ch
	if event.Usage == nil || !event.Usage.PricingUnknown || event.Usage.Cost != 0 {
		t.Fatalf("unknown pricing lost: %+v", event.Usage)
	}
}
