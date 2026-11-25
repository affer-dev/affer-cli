package ai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/affer-dev/affer/internal/schema"
)

const (
	anthropicVersionHeader = "2023-06-01"
	anthropicBetaCaching   = "prompt-caching-2024-07-31"
)

type anthropicProvider struct {
	baseProvider
}

func newAnthropicProvider(cfg ProviderConfig) *anthropicProvider {
	return &anthropicProvider{baseProvider{cfg: cfg}}
}

// Chat streams one anthropic /v1/messages completion.
func (p *anthropicProvider) Chat(ctx context.Context, req ChatRequest) (chan schema.AiEvent, error) {
	p.model = req.Model
	p.price = p.cfg.Models[req.Model]

	maxTok, errEv := p.precheck(req)
	ch := make(chan schema.AiEvent, maxStreamEventSize)
	if errEv != nil {
		ch <- *errEv
		close(ch)
		return ch, nil
	}

	msgs := normalizeMessages(req.Messages)

	go func() {
		defer close(ch)
		max := maxTok
		for adapt := 0; adapt <= maxOverflowAdapt; adapt++ {
			body, err := p.buildBody(req, msgs, max, req.ThinkingBudget > 0)
			if err != nil {
				emitError(ctx, ch, http.StatusInternalServerError, "ai: anthropic: build request: "+err.Error())
				return
			}
			endpoint := strings.TrimSuffix(p.cfg.BaseURL, "/") + "/v1/messages"
			resp, err := p.doWithRetry(ctx, newHTTPClient(), endpoint, p.headers(), body)
			if err != nil {
				emitError(ctx, ch, 0, "ai: anthropic: "+err.Error())
				return
			}
			if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity {
				text := readJSONBody(resp.Body)
				resp.Body.Close()
				if adapt < maxOverflowAdapt && isOverflowBody(text) {
					reported, _ := parseOverflowTokens(text)
					max = p.adaptMaxTokens(max, reported)
					continue
				}
				emitError(ctx, ch, resp.StatusCode, "ai: anthropic: "+resp.Status+": "+strings.TrimSpace(text))
				return
			}
			if resp.StatusCode != http.StatusOK {
				text := readJSONBody(resp.Body)
				resp.Body.Close()
				emitError(ctx, ch, resp.StatusCode, "ai: anthropic: "+resp.Status+": "+strings.TrimSpace(text))
				return
			}
			p.stream(ctx, resp.Body, ch)
			return
		}
	}()
	return ch, nil
}

func (p *anthropicProvider) headers() map[string]string {
	h := map[string]string{
		"anthropic-version": anthropicVersionHeader,
		"anthropic-beta":    anthropicBetaCaching,
		"accept":            "text/event-stream",
	}
	if p.cfg.APIKey != "" {
		h["x-api-key"] = p.cfg.APIKey
	}
	for k, v := range p.cfg.Headers {
		h[k] = v
	}
	return h
}

type anthropicToolAcc struct {
	id   string
	name string
	json string
}

type anthropicStream struct {
	p       *anthropicProvider
	ctx     context.Context
	ch      chan schema.AiEvent
	cur     *anthropicToolAcc
	usage   schema.Usage
	stop    schema.StopReason
	stopSet bool
}

func (p *anthropicProvider) stream(ctx context.Context, body io.Reader, ch chan schema.AiEvent) {
	st := &anthropicStream{p: p, ctx: ctx, ch: ch}
	sr := newSSEReader(body)
	for {
		payload, err := sr.Next()
		if err != nil {
			if err != io.EOF {
				emitError(ctx, ch, 0, "ai: anthropic: stream read: "+err.Error())
				return
			}
			break
		}
		if payload == "" {
			continue
		}
		if !st.handle(payload) {
			return
		}
	}
	// Finalize any unterminated tool block.
	if st.cur != nil {
		st.finishTool()
	}
	if !st.stopSet {
		emitEnd(ctx, ch, schema.StopTruncated)
		return
	}
	emitEnd(ctx, ch, st.stop)
}

func (st *anthropicStream) handle(payload string) bool {
	var ev map[string]any
	if err := json.Unmarshal([]byte(payload), &ev); err != nil {
		return true // ignore non-JSON payloads
	}
	switch ev["type"] {
	case "error":
		msg := fmt.Sprint(ev["message"])
		if m, ok := ev["error"].(map[string]any); ok {
			msg = fmt.Sprint(m["message"])
		}
		emitError(st.ctx, st.ch, http.StatusInternalServerError, "ai: anthropic: "+msg)
		return false
	case "message_start":
		if m, ok := ev["message"].(map[string]any); ok {
			if u, ok := m["usage"].(map[string]any); ok {
				st.usage.Input = intFromAny(u["input_tokens"])
				st.usage.CacheCreation = intFromAny(u["cache_creation_input_tokens"])
				st.usage.CacheRead = intFromAny(u["cache_read_input_tokens"])
				st.emitUsage()
			}
		}
	case "content_block_start":
		if cb, ok := ev["content_block"].(map[string]any); ok && cb["type"] == "tool_use" {
			st.cur = &anthropicToolAcc{
				id:   fmt.Sprint(cb["id"]),
				name: fmt.Sprint(cb["name"]),
			}
		}
	case "content_block_delta":
		d, _ := ev["delta"].(map[string]any)
		if d == nil {
			return true
		}
		switch d["type"] {
		case "text_delta":
			sendEvent(st.ctx, st.ch, schema.AiEvent{Type: "text_delta", Text: fmt.Sprint(d["text"])})
		case "thinking_delta":
			sendEvent(st.ctx, st.ch, schema.AiEvent{Type: "reasoning_delta", Text: fmt.Sprint(d["thinking"])})
		case "input_json_delta":
			if st.cur != nil {
				st.cur.json += fmt.Sprint(d["partial_json"])
			}
		}
	case "content_block_stop":
		if st.cur != nil {
			st.finishTool()
		}
	case "message_delta":
		if d, ok := ev["delta"].(map[string]any); ok {
			switch fmt.Sprint(d["stop_reason"]) {
			case "end_turn":
				st.stop, st.stopSet = schema.StopEndTurn, true
			case "tool_use":
				st.stop, st.stopSet = schema.StopToolUse, true
			case "max_tokens":
				st.stop, st.stopSet = schema.StopMaxTokens, true
			case "":
			default:
				st.stop, st.stopSet = schema.StopOther, true
			}
		}
		if u, ok := ev["usage"].(map[string]any); ok {
			if out := intFromAny(u["output_tokens"]); out > 0 {
				st.usage.Output = out
				st.emitUsage()
			}
		}
	}
	return true
}

func (st *anthropicStream) emitUsage() {
	u := st.usage
	u.Cost = u.ComputeCost(st.p.price)
	sendEvent(st.ctx, st.ch, schema.AiEvent{Type: "usage", Usage: &u})
}

func (st *anthropicStream) finishTool() {
	acc := st.cur
	st.cur = nil
	ev := schema.AiEvent{Type: "tool_call", CallID: acc.id, Tool: acc.name}
	raw := strings.TrimSpace(acc.json)
	var args any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		ev.InvalidArgs = acc.json
	} else if raw == "" {
		ev.Args = map[string]any{}
	} else {
		ev.Args = args
	}
	sendEvent(st.ctx, st.ch, ev)
}

func intFromAny(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}

// buildBody converts the request into the anthropic wire JSON.
func (p *anthropicProvider) buildBody(req ChatRequest, msgs []schema.Message, maxTokens int, thinking bool) ([]byte, error) {
	body := map[string]any{
		"model":      req.Model,
		"max_tokens": maxTokens,
		"stream":     true,
	}

	// System prompt with ephemeral cache_control.
	if req.System != "" {
		body["system"] = []map[string]any{{
			"type":          "text",
			"text":          req.System,
			"cache_control": map[string]string{"type": "ephemeral"},
		}}
	}

	// Tools; the last tool definition carries cache_control.
	var tools []map[string]any
	for _, t := range req.Tools {
		params := t.Parameters
		if params == nil {
			params = map[string]any{"type": "object"}
		}
		tools = append(tools, map[string]any{
			"name":         t.Name,
			"description":  t.Description,
			"input_schema": params,
		})
	}
	if len(tools) > 0 {
		tools[len(tools)-1]["cache_control"] = map[string]string{"type": "ephemeral"}
		body["tools"] = tools
	}

	if thinking && req.ThinkingBudget > 0 {
		budget := req.ThinkingBudget
		if budget >= maxTokens {
			budget = maxTokens - 1024
			if budget < 1024 {
				budget = 1024
			}
		}
		body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
	}

	// Messages.
	var wireMsgs []map[string]any
	for _, m := range msgs {
		role := "user"
		if m.Role == schema.RoleAssistant {
			role = "assistant"
		}
		var blocks []map[string]any
		for _, part := range m.Parts {
			switch part.Type {
			case schema.PartText:
				if part.Text == "" {
					continue
				}
				blocks = append(blocks, map[string]any{"type": "text", "text": part.Text})
			case schema.PartToolCall:
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    part.CallID,
					"name":  part.Tool,
					"input": jsonArgs(part.Args, part.InvalidArgs),
				})
			case schema.PartToolResult:
				blocks = append(blocks, map[string]any{
					"type":        "tool_result",
					"tool_use_id": part.CallID,
					"content":     capReplay(part.Output),
					"is_error":    part.IsError,
				})
			case schema.PartAttachment:
				data, err := os.ReadFile(part.Path)
				if err != nil {
					return nil, fmt.Errorf("read attachment %q: %w", part.Path, err)
				}
				mime := part.Mime
				if mime == "" {
					mime = "image/png"
				}
				blocks = append(blocks, map[string]any{
					"type": "image",
					"source": map[string]any{
						"type":       "base64",
						"media_type": mime,
						"data":       base64.StdEncoding.EncodeToString(data),
					},
				})
			default:
				// reasoning/finish parts are never replayed
			}
		}
		if len(blocks) == 0 {
			continue
		}
		wireMsgs = append(wireMsgs, map[string]any{"role": role, "content": blocks})
	}

	// Ephemeral cache_control on the last block of the last two messages.
	for i := len(wireMsgs) - 1; i >= 0 && i >= len(wireMsgs)-2; i-- {
		blocks, _ := wireMsgs[i]["content"].([]map[string]any)
		if len(blocks) > 0 {
			blocks[len(blocks)-1]["cache_control"] = map[string]string{"type": "ephemeral"}
		}
	}
	body["messages"] = wireMsgs

	return json.Marshal(body)
}
