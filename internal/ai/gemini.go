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
	"github.com/google/uuid"
)

type geminiProvider struct {
	baseProvider
}

func newGeminiProvider(cfg ProviderConfig) *geminiProvider {
	return &geminiProvider{baseProvider{cfg: cfg}}
}

// Chat streams one gemini :streamGenerateContent completion.
func (p *geminiProvider) Chat(ctx context.Context, req ChatRequest) (chan schema.AiEvent, error) {
	price, priced := p.cfg.Models[req.Model]
	if !priced {
		price.PricingUnknown = true
	}

	maxTok, errEv := p.precheck(req, price)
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
		useThinking := req.ThinkingBudget > 0 || req.ReasoningEffort != ""
		for adapt := 0; adapt <= maxOverflowAdapt; adapt++ {
			body, err := p.buildBody(req, msgs, max, useThinking)
			if err != nil {
				emitError(ctx, ch, http.StatusInternalServerError, "ai: gemini: build request: "+err.Error())
				return
			}
			endpoint := strings.TrimSuffix(p.cfg.BaseURL, "/") + "/models/" + req.Model + ":streamGenerateContent?alt=sse"
			resp, err := p.doWithRetry(ctx, newHTTPClient(), endpoint, p.headers(), body, req.OnRetry)
			if err != nil {
				emitError(ctx, ch, 0, "ai: gemini: "+err.Error())
				return
			}
			if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity {
				text := readJSONBody(resp.Body)
				resp.Body.Close()
				// Legacy budget-only callers retain the compatibility retry. An
				// explicit effort must never be silently discarded on an API error.
				if useThinking && req.ReasoningEffort == "" && strings.Contains(strings.ToLower(text), "thinking") {
					if req.OnStatus != nil {
						req.OnStatus("Gemini rejected the thinking budget; retrying with provider defaults")
					}
					useThinking = false
					adapt--
					continue
				}
				if adapt < maxOverflowAdapt && isOverflowBody(text) {
					reported, _ := parseOverflowTokens(text)
					if nextMax, ok := p.adaptMaxTokens(max, reported, price); ok {
						max = nextMax
						continue
					}
				}
				emitError(ctx, ch, resp.StatusCode, "ai: gemini: "+resp.Status+": "+strings.TrimSpace(text))
				return
			}
			if resp.StatusCode != http.StatusOK {
				text := readJSONBody(resp.Body)
				resp.Body.Close()
				emitError(ctx, ch, resp.StatusCode, "ai: gemini: "+resp.Status+": "+strings.TrimSpace(text))
				return
			}
			p.stream(ctx, resp.Body, price, req.OnStatus, ch)
			resp.Body.Close()
			return
		}
		emitError(ctx, ch, http.StatusBadRequest, "ai: gemini: context overflow retries exhausted")
	}()
	return ch, nil
}

func (p *geminiProvider) headers() map[string]string {
	h := map[string]string{"accept": "text/event-stream"}
	if p.cfg.APIKey != "" {
		h["x-goog-api-key"] = p.cfg.APIKey
	}
	for k, v := range p.cfg.Headers {
		h[k] = v
	}
	return h
}

func (p *geminiProvider) stream(ctx context.Context, body io.ReadCloser, price schema.ModelPrice, onStatus func(string), ch chan schema.AiEvent) {
	var stop schema.StopReason
	stopSet := false
	usage := schema.Usage{}
	aborted := false
	var calls []schema.AiEvent

	err := readSSEStream(ctx, body, onStatus, func(payload string) bool {
		var ev struct {
			Error *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
				Status  string `json:"status"`
			} `json:"error"`
			PromptFeedback *struct {
				BlockReason string `json:"blockReason"`
			} `json:"promptFeedback"`
			Candidates []struct {
				Content struct {
					Parts []map[string]any `json:"parts"`
				} `json:"content"`
				FinishReason *string `json:"finishReason"`
			} `json:"candidates"`
			UsageMetadata *struct {
				PromptTokenCount        int `json:"promptTokenCount"`
				CandidatesTokenCount    int `json:"candidatesTokenCount"`
				ThoughtsTokenCount      int `json:"thoughtsTokenCount"`
				CachedContentTokenCount int `json:"cachedContentTokenCount"`
			} `json:"usageMetadata"`
		}
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			return true
		}
		if ev.Error != nil && (ev.Error.Message != "" || ev.Error.Code != 0) {
			status := ev.Error.Code
			if status == 0 {
				status = http.StatusInternalServerError
			}
			msg := ev.Error.Message
			if msg == "" {
				msg = ev.Error.Status
			}
			emitError(ctx, ch, status, "ai: gemini: "+msg)
			aborted = true
			return false
		}
		if ev.PromptFeedback != nil && ev.PromptFeedback.BlockReason != "" && len(ev.Candidates) == 0 {
			emitError(ctx, ch, http.StatusBadRequest, "ai: gemini: prompt blocked: "+ev.PromptFeedback.BlockReason)
			aborted = true
			return false
		}
		if ev.UsageMetadata != nil {
			u := ev.UsageMetadata
			in := u.PromptTokenCount - u.CachedContentTokenCount
			if in < 0 {
				in = 0
			}
			usage.Input = in
			usage.CacheRead = u.CachedContentTokenCount
			if u.CandidatesTokenCount > 0 || u.ThoughtsTokenCount > 0 {
				usage.Output = u.CandidatesTokenCount + u.ThoughtsTokenCount
			}
			usage.Cost = usage.ComputeCost(price)
			usage.PricingUnknown = price.PricingUnknown
			currentUsage := usage
			sendEvent(ctx, ch, schema.AiEvent{Type: "usage", Usage: &currentUsage})
		}
		for _, c := range ev.Candidates {
			if c.FinishReason != nil && *c.FinishReason != "" {
				switch *c.FinishReason {
				case "CONTINUATION":
					emitError(ctx, ch, http.StatusNotImplemented, "ai: gemini: response requires unsupported long-decode continuation; increase the thinking efficiency or use a shorter request")
					aborted = true
					return false
				case "STOP":
					stop, stopSet = schema.StopEndTurn, true
				case "MAX_TOKENS":
					stop, stopSet = schema.StopMaxTokens, true
				default:
					stop, stopSet = schema.StopOther, true
				}
			}
			for _, part := range c.Content.Parts {
				sig, _ := part["thoughtSignature"].(string)
				if fc, ok := part["functionCall"].(map[string]any); ok {
					name, _ := fc["name"].(string)
					var args any = fc["args"]
					if args == nil {
						args = map[string]any{}
					}
					tEv := schema.AiEvent{
						Type:   "tool_call",
						CallID: geminiCallID(),
						Tool:   name,
						Args:   args,
					}
					if sig != "" {
						tEv.ExtraContent = map[string]any{
							"google": map[string]any{"thought_signature": sig},
						}
					}
					// A later MAX_TOKENS or CONTINUATION can invalidate the
					// call. Release calls only after a complete response.
					calls = append(calls, tEv)
					continue
				}
				text, _ := part["text"].(string)
				if text == "" && sig == "" {
					continue
				}
				thought, _ := part["thought"].(bool)
				typ := "text_delta"
				if thought {
					typ = "reasoning_delta"
				}
				dEv := schema.AiEvent{Type: typ, Text: text}
				if sig != "" {
					dEv.ExtraContent = map[string]any{
						"google": map[string]any{"thought_signature": sig},
					}
				}
				sendEvent(ctx, ch, dEv)
			}
		}
		return true
	})
	if err != nil {
		emitError(ctx, ch, 0, "ai: gemini: "+err.Error())
		return
	}
	if aborted {
		return
	}
	if !stopSet {
		emitEnd(ctx, ch, schema.StopTruncated)
		return
	}
	if stop == schema.StopEndTurn {
		for _, call := range calls {
			sendEvent(ctx, ch, call)
		}
	}
	emitEnd(ctx, ch, stop)
}

// geminiCallID produces a collision-free call id from a fresh uuid.
func geminiCallID() string {
	u := uuid.New()
	return "call_g_" + hexN(u, 12)
}

func hexN(u uuid.UUID, n int) string {
	var buf [32]byte
	const hexdigits = "0123456789abcdef"
	for i, b := range u {
		buf[i*2] = hexdigits[b>>4]
		buf[i*2+1] = hexdigits[b&0x0f]
	}
	return string(buf[:n])
}

// googleSig extracts a preserved gemini thought signature from ExtraContent.
func googleSig(ec any) string {
	m, ok := ec.(map[string]any)
	if !ok {
		return ""
	}
	g, ok := m["google"].(map[string]any)
	if !ok {
		return ""
	}
	s, _ := g["thought_signature"].(string)
	return s
}

// buildBody converts the request into the gemini wire JSON.
func (p *geminiProvider) buildBody(req ChatRequest, msgs []schema.Message, maxTokens int, thinking bool) ([]byte, error) {
	body := map[string]any{}

	if req.System != "" {
		body["systemInstruction"] = map[string]any{
			"parts": []map[string]any{{"text": req.System}},
		}
	}

	gc := map[string]any{"maxOutputTokens": maxTokens}
	model := geminiThinkingModel(req.Model)
	if thinking && !strings.HasPrefix(model, "gemini-2.0-") && !strings.HasPrefix(model, "gemini-1.") {
		tc := map[string]any{"includeThoughts": true}
		if !geminiUsesThinkingBudget(model) && req.ReasoningEffort != "" {
			// generateContent uses enum names; Interactions uses lowercase.
			tc["thinkingLevel"] = strings.ToUpper(geminiThinkingLevel(model, req.ReasoningEffort))
		} else if geminiUsesThinkingBudget(model) && req.ThinkingBudget > 0 {
			tc["thinkingBudget"] = req.ThinkingBudget
		} else if req.ThinkingBudget > 0 && req.ReasoningEffort == "" && !strings.HasPrefix(model, "gemini-") {
			// Preserve budget-only custom endpoints without guessing a future
			// Gemini model's budget support.
			tc["thinkingBudget"] = req.ThinkingBudget
		}
		gc["thinkingConfig"] = tc
	}
	body["generationConfig"] = gc

	callNames := make(map[string]string)
	for _, m := range msgs {
		for _, part := range m.Parts {
			if part.Type == schema.PartToolCall && part.CallID != "" && part.Tool != "" {
				callNames[part.CallID] = part.Tool
			}
		}
	}

	var contents []map[string]any
	for _, m := range msgs {
		role := "user"
		if m.Role == schema.RoleAssistant {
			role = "model"
		}
		var parts []map[string]any
		for _, part := range m.Parts {
			switch part.Type {
			case schema.PartText, schema.PartContext:
				if part.Text == "" && googleSig(part.ExtraContent) == "" {
					continue
				}
				pm := map[string]any{"text": part.Text}
				if sig := googleSig(part.ExtraContent); sig != "" {
					pm["thoughtSignature"] = sig
				}
				parts = append(parts, pm)
			case schema.PartReasoning:
				// reasoning text is only replayed when it carries a
				// thoughtSignature (otherwise gemini rejects it)
				if sig := googleSig(part.ExtraContent); sig != "" {
					parts = append(parts, map[string]any{
						"text":             part.Text,
						"thought":          true,
						"thoughtSignature": sig,
					})
				}
			case schema.PartToolCall:
				fc := map[string]any{"name": part.Tool, "args": jsonArgs(part.Args, part.InvalidArgs)}
				pm := map[string]any{"functionCall": fc}
				if sig := googleSig(part.ExtraContent); sig != "" {
					pm["thoughtSignature"] = sig
				}
				parts = append(parts, pm)
			case schema.PartToolResult:
				toolName := part.Tool
				if toolName == "" {
					toolName = callNames[part.CallID]
				}
				parts = append(parts, map[string]any{
					"functionResponse": map[string]any{
						"name": toolName,
						"response": map[string]any{
							"result": capReplay(part.Output),
						},
					},
				})
			case schema.PartAttachment:
				if strings.HasPrefix(part.Mime, "text/") {
					parts = append(parts, map[string]any{"text": "[Attached file: " + part.Path + "]\n" + part.Text})
					continue
				}
				data, err := os.ReadFile(part.Path)
				if err != nil {
					return nil, fmt.Errorf("read attachment %q: %w", part.Path, err)
				}
				mime := part.Mime
				if mime == "" {
					mime = "image/png"
				}
				parts = append(parts, map[string]any{
					"inlineData": map[string]any{
						"mimeType": mime,
						"data":     base64.StdEncoding.EncodeToString(data),
					},
				})
			default:
			}
		}
		if len(parts) == 0 {
			continue
		}
		contents = append(contents, map[string]any{"role": role, "parts": parts})
	}
	body["contents"] = contents

	if len(req.Tools) > 0 {
		var decls []map[string]any
		for _, t := range req.Tools {
			params := stripGeminiSchemaKeys(t.Parameters)
			if params == nil {
				params = map[string]any{"type": "object"}
			}
			decls = append(decls, map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  params,
			})
		}
		body["tools"] = []map[string]any{{"functionDeclarations": decls}}
	}

	return json.Marshal(body)
}

// stripGeminiSchemaKeys removes $schema and additionalProperties recursively.
func stripGeminiSchemaKeys(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if k == "$schema" || k == "additionalProperties" {
			continue
		}
		switch tv := v.(type) {
		case map[string]any:
			out[k] = stripGeminiSchemaKeys(tv)
		case []any:
			out[k] = stripGeminiSchemaSlice(tv)
		default:
			out[k] = v
		}
	}
	return out
}

func stripGeminiSchemaSlice(s []any) []any {
	out := make([]any, 0, len(s))
	for _, v := range s {
		switch tv := v.(type) {
		case map[string]any:
			out = append(out, stripGeminiSchemaKeys(tv))
		case []any:
			out = append(out, stripGeminiSchemaSlice(tv))
		default:
			out = append(out, v)
		}
	}
	return out
}
