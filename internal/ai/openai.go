package ai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/affer-dev/affer/internal/schema"
)

type openaiProvider struct {
	baseProvider
}

func newOpenAIProvider(cfg ProviderConfig) *openaiProvider {
	return &openaiProvider{baseProvider{cfg: cfg}}
}

// Chat streams one openai-compatible /chat/completions completion.
func (p *openaiProvider) Chat(ctx context.Context, req ChatRequest) (chan schema.AiEvent, error) {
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
			body, err := p.buildBody(req, msgs, max)
			if err != nil {
				emitError(ctx, ch, http.StatusInternalServerError, "ai: openai: build request: "+err.Error())
				return
			}
			endpoint := strings.TrimSuffix(p.cfg.BaseURL, "/") + "/chat/completions"
			resp, err := p.doWithRetry(ctx, newHTTPClient(), endpoint, p.headers(), body)
			if err != nil {
				emitError(ctx, ch, 0, "ai: openai: "+err.Error())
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
				emitError(ctx, ch, resp.StatusCode, "ai: openai: "+resp.Status+": "+strings.TrimSpace(text))
				return
			}
			if resp.StatusCode != http.StatusOK {
				text := readJSONBody(resp.Body)
				resp.Body.Close()
				emitError(ctx, ch, resp.StatusCode, "ai: openai: "+resp.Status+": "+strings.TrimSpace(text))
				return
			}
			p.stream(ctx, resp.Body, ch)
			return
		}
	}()
	return ch, nil
}

func (p *openaiProvider) headers() map[string]string {
	h := map[string]string{"accept": "text/event-stream"}
	if p.cfg.APIKey != "" {
		h["Authorization"] = "Bearer " + p.cfg.APIKey
	}
	for k, v := range p.cfg.Headers {
		h[k] = v
	}
	return h
}

// openaiToolAcc accumulates one streamed tool_call. Chunks are stitched
// keyed by id AND index because gateways reuse index 0 for parallel calls.
type openaiToolAcc struct {
	id   string
	name string
	args string
}

type openaiStream struct {
	p       *openaiProvider
	ctx     context.Context
	ch      chan schema.AiEvent
	byID    map[string]*openaiToolAcc
	byIndex map[int]*openaiToolAcc
	order   []*openaiToolAcc
	usage   schema.Usage
	stop    schema.StopReason
	stopSet bool
}

func (p *openaiProvider) stream(ctx context.Context, body io.Reader, ch chan schema.AiEvent) {
	st := &openaiStream{
		p: p, ctx: ctx, ch: ch,
		byID:    map[string]*openaiToolAcc{},
		byIndex: map[int]*openaiToolAcc{},
	}
	sr := newSSEReader(body)
	for {
		payload, err := sr.Next()
		if err != nil {
			break // EOF or read error: finalize with what we have
		}
		payload = strings.TrimSpace(payload)
		if payload == "" {
			continue
		}
		if payload == "[DONE]" {
			break
		}
		st.handle(payload)
	}
	st.finish()
}

func (st *openaiStream) finish() {
	for _, acc := range st.order {
		ev := schema.AiEvent{Type: "tool_call", CallID: acc.id, Tool: acc.name}
		raw := strings.TrimSpace(acc.args)
		var args any
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			ev.InvalidArgs = acc.args
		} else if raw == "" {
			ev.Args = map[string]any{}
		} else {
			ev.Args = args
		}
		sendEvent(st.ctx, st.ch, ev)
	}
	if !st.stopSet {
		emitEnd(st.ctx, st.ch, schema.StopTruncated)
		return
	}
	emitEnd(st.ctx, st.ch, st.stop)
}

func (st *openaiStream) handle(payload string) {
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content    string          `json:"content"`
				Reasoning  json.RawMessage `json:"reasoning_content"`
				Reasoning2 json.RawMessage `json:"reasoning"`
				ToolCalls  []struct {
					Index    int    `json:"index"`
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
			FinishReason *string `json:"finish_reason"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens        int `json:"prompt_tokens"`
			CompletionTokens    int `json:"completion_tokens"`
			PromptTokensDetails *struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
		return
	}

	if chunk.Usage != nil {
		in := chunk.Usage.PromptTokens
		if chunk.Usage.PromptTokensDetails != nil {
			in -= chunk.Usage.PromptTokensDetails.CachedTokens
		}
		if in < 0 {
			in = 0
		}
		st.usage.Input = in
		st.usage.Output = chunk.Usage.CompletionTokens
		u := st.usage
		u.Cost = u.ComputeCost(st.p.price)
		sendEvent(st.ctx, st.ch, schema.AiEvent{Type: "usage", Usage: &u})
	}

	for _, c := range chunk.Choices {
		d := c.Delta
		if len(d.Content) > 0 {
			// NEVER surface reasoning text here: only delta.content flows to
			// text_delta; reasoning fields are handled separately below.
			sendEvent(st.ctx, st.ch, schema.AiEvent{Type: "text_delta", Text: d.Content})
		}
		if t := reasoningText(d.Reasoning); t != "" {
			sendEvent(st.ctx, st.ch, schema.AiEvent{Type: "reasoning_delta", Text: t})
		} else if t := reasoningText(d.Reasoning2); t != "" {
			sendEvent(st.ctx, st.ch, schema.AiEvent{Type: "reasoning_delta", Text: t})
		}
		for _, tc := range d.ToolCalls {
			var acc *openaiToolAcc
			if tc.ID != "" {
				if a, ok := st.byID[tc.ID]; ok {
					acc = a
				} else {
					acc = &openaiToolAcc{id: tc.ID}
					st.byID[tc.ID] = acc
					st.order = append(st.order, acc)
					if _, occupied := st.byIndex[tc.Index]; !occupied {
						st.byIndex[tc.Index] = acc
					}
				}
			} else {
				if a, ok := st.byIndex[tc.Index]; ok {
					acc = a
				} else {
					acc = &openaiToolAcc{}
					st.byIndex[tc.Index] = acc
					st.order = append(st.order, acc)
				}
			}
			if tc.Function.Name != "" {
				acc.name = mergeToolName(acc.name, tc.Function.Name)
			}
			acc.args += tc.Function.Arguments
		}
		if c.FinishReason != nil && *c.FinishReason != "" {
			st.stop = mapOpenAIFinish(*c.FinishReason)
			st.stopSet = true
		}
	}
}

// mergeToolName takes the longer string when one is a prefix of the other,
// otherwise concatenates.
func mergeToolName(cur, next string) string {
	if cur == "" {
		return next
	}
	if next == "" || cur == next {
		return cur
	}
	if strings.HasPrefix(next, cur) {
		return next
	}
	if strings.HasPrefix(cur, next) {
		return cur
	}
	return cur + next
}

func reasoningText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

func mapOpenAIFinish(reason string) schema.StopReason {
	switch reason {
	case "stop":
		return schema.StopEndTurn
	case "tool_calls", "function_call":
		return schema.StopToolUse
	case "length":
		return schema.StopMaxTokens
	default:
		return schema.StopOther
	}
}

// buildBody converts the request into the openai wire JSON.
func (p *openaiProvider) buildBody(req ChatRequest, msgs []schema.Message, maxTokens int) ([]byte, error) {
	id := strings.ToLower(req.Model)
	useMaxCompletion := strings.HasPrefix(id, "o1") || strings.HasPrefix(id, "o3") ||
		strings.HasPrefix(id, "o4") || strings.HasPrefix(id, "gpt-5")
	tokKey := "max_tokens"
	if useMaxCompletion {
		tokKey = "max_completion_tokens"
	}

	body := map[string]any{
		"model":          req.Model,
		tokKey:           maxTokens,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}

	var wireMsgs []map[string]any
	if req.System != "" {
		wireMsgs = append(wireMsgs, map[string]any{"role": "system", "content": req.System})
	}

	for _, m := range msgs {
		switch m.Role {
		case schema.RoleAssistant:
			msg := map[string]any{"role": "assistant"}
			var text strings.Builder
			var toolCalls []map[string]any
			for _, part := range m.Parts {
				switch part.Type {
				case schema.PartText:
					text.WriteString(part.Text)
				case schema.PartToolCall:
					toolCalls = append(toolCalls, map[string]any{
						"id":   part.CallID,
						"type": "function",
						"function": map[string]any{
							"name":      part.Tool,
							"arguments": argsRaw(part.Args, part.InvalidArgs),
						},
					})
				default:
					// reasoning and finish parts are never replayed
				}
			}
			msg["content"] = text.String()
			if len(toolCalls) > 0 {
				msg["tool_calls"] = toolCalls
			}
			wireMsgs = append(wireMsgs, msg)
		case schema.RoleUser:
			var textParts []map[string]any
			var plain strings.Builder
			hasImage := false
			for _, part := range m.Parts {
				switch part.Type {
				case schema.PartText:
					plain.WriteString(part.Text)
					textParts = append(textParts, map[string]any{"type": "text", "text": part.Text})
				case schema.PartToolResult:
					wireMsgs = append(wireMsgs, map[string]any{
						"role":         "tool",
						"tool_call_id": part.CallID,
						"content":      capReplay(part.Output),
					})
				case schema.PartAttachment:
					data, err := os.ReadFile(part.Path)
					if err != nil {
						return nil, err
					}
					mime := part.Mime
					if mime == "" {
						mime = "image/png"
					}
					hasImage = true
					textParts = append(textParts, map[string]any{
						"type":      "image_url",
						"image_url": map[string]any{"url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)},
					})
				}
			}
			if hasImage {
				wireMsgs = append(wireMsgs, map[string]any{"role": "user", "content": textParts})
			} else {
				wireMsgs = append(wireMsgs, map[string]any{"role": "user", "content": plain.String()})
			}
		}
	}
	body["messages"] = wireMsgs

	if len(req.Tools) > 0 {
		var tools []map[string]any
		for _, t := range req.Tools {
			params := t.Parameters
			if params == nil {
				params = map[string]any{"type": "object"}
			}
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t.Name,
					"description": t.Description,
					"parameters":  params,
				},
			})
		}
		body["tools"] = tools
	}

	return json.Marshal(body)
}
