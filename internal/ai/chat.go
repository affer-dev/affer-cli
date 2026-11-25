package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/affer-dev/affer/internal/paths"
	"github.com/affer-dev/affer/internal/schema"
)

const (
	defaultMaxTokens   = 4096
	minMaxTokens       = 1024
	maxRetryAttempts   = 8
	maxOverflowAdapt   = 3
	costTailGuard      = 1000
	replayCapChars     = 12000
	replayHeadShare    = 0.65
	retryCapDelay      = 60 * time.Second
	maxStreamEventSize = 64
)

// retryBaseDelay is the first backoff step (2000ms per spec). Tests lower it.
var retryBaseDelay = 2000 * time.Millisecond

var newHTTPClient = func() *http.Client {
	return &http.Client{}
}

// precheck enforces fail-fast for missing API keys and clamps max_tokens to
// the model context window. It returns the effective max_tokens or an error
// event.
func (b *baseProvider) precheck(req ChatRequest) (int, *schema.AiEvent) {
	if !b.cfg.NoAuth && b.cfg.APIKey == "" {
		u, err := url.Parse(b.cfg.BaseURL)
		host := ""
		if err == nil {
			host = u.Hostname()
		}
		if !paths.IsLocalHost(host) {
			ev := schema.AiEvent{
				Type: "error",
				Message: fmt.Sprintf("ai: provider %q has no API key; set %s",
					b.cfg.Name, b.envKey()),
				Status: http.StatusUnauthorized,
			}
			return 0, &ev
		}
	}

	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = b.price.DefaultMaxTokens
	}
	if maxTok <= 0 {
		maxTok = defaultMaxTokens
	}

	if b.price.ContextWindow > 0 {
		est := estimateInputTokens(req)
		if est+costTailGuard >= b.price.ContextWindow {
			ev := schema.AiEvent{
				Type:    "error",
				Message: fmt.Sprintf("ai: input of ~%d tokens exceeds model context window of %d", est, b.price.ContextWindow),
				Status:  http.StatusRequestEntityTooLarge,
			}
			return 0, &ev
		}
		clamped := b.price.ContextWindow - est - costTailGuard
		if clamped < minMaxTokens {
			clamped = minMaxTokens
		}
		if maxTok > clamped {
			maxTok = clamped
		}
	}
	if maxTok < minMaxTokens {
		maxTok = minMaxTokens
	}
	return maxTok, nil
}

// estimateInputTokens is a coarse character-based estimate.
func estimateInputTokens(req ChatRequest) int {
	n := len(req.System)
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			n += len(p.Text) + len(p.Output) + len(p.InvalidArgs)
			if p.Path != "" {
				n += 512
			}
		}
	}
	for _, t := range req.Tools {
		n += len(t.Name) + len(t.Description)
		if b, err := json.Marshal(t.Parameters); err == nil {
			n += len(b)
		}
	}
	return n/4 + len(req.Messages)*8
}

// capReplay bounds a tool_result output for wire replay only (head+tail with
// an explicit omission marker). Stored messages are never modified.
func capReplay(s string) string {
	if len(s) <= replayCapChars {
		return s
	}
	head := int(float64(replayCapChars) * replayHeadShare)
	omitted := len(s) - replayCapChars
	marker := fmt.Sprintf("[... omitted %d chars ...]", omitted)
	tail := replayCapChars - head - len(marker)
	if tail < 0 {
		tail = 0
	}
	// Recompute the true omitted count once for an accurate marker.
	omitted = len(s) - head - tail
	marker = fmt.Sprintf("[... omitted %d chars ...]", omitted)
	tail = replayCapChars - head - len(marker)
	if tail < 0 {
		tail = 0
	}
	return s[:head] + marker + s[len(s)-tail:]
}

// sendEvent delivers ev unless the context is done.
func sendEvent(ctx context.Context, ch chan schema.AiEvent, ev schema.AiEvent) bool {
	if ctx != nil {
		select {
		case <-ctx.Done():
			return false
		default:
		}
	}
	ch <- ev
	return true
}

func emitError(ctx context.Context, ch chan schema.AiEvent, status int, msg string) {
	sendEvent(ctx, ch, schema.AiEvent{Type: "error", Status: status, Message: msg})
}

func emitEnd(ctx context.Context, ch chan schema.AiEvent, stop schema.StopReason) {
	sendEvent(ctx, ch, schema.AiEvent{Type: "end", StopReason: stop})
}

// ---- retry / backoff ----

var retryableStatuses = map[int]bool{
	http.StatusTooManyRequests:     true, // 429
	529:                            true, // anthropic overloaded
	http.StatusInternalServerError: true,
	http.StatusBadGateway:          true,
	http.StatusServiceUnavailable:  true,
	http.StatusGatewayTimeout:      true,
}

var rateLimitMarkers = []string{
	"rate limit", "rate_limit", "ratelimit", "too many requests",
	"quota exceeded", "quota_exceeded", "overloaded",
}

func isRateLimitBody(body string) bool {
	lb := strings.ToLower(body)
	for _, m := range rateLimitMarkers {
		if strings.Contains(lb, m) {
			return true
		}
	}
	return false
}

func isRetryableNetErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	s := strings.ToLower(err.Error())
	for _, m := range []string{"connection reset", "connection refused", "broken pipe",
		"unexpected eof", "eof", "timeout", "temporary failure", "no such host", "i/o timeout"} {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

func backoffDelay(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		if retryAfter > retryCapDelay {
			return retryCapDelay
		}
		return retryAfter
	}
	d := retryBaseDelay
	for i := 1; i < attempt; i++ {
		d *= 2
		if d >= retryCapDelay {
			d = retryCapDelay
			break
		}
	}
	// jitter up to 20%
	if d > 0 {
		j := time.Duration(rand.Int63n(int64(d)/5 + 1))
		d += j
	}
	if d > retryCapDelay {
		d = retryCapDelay
	}
	return d
}

func parseRetryAfter(h string) time.Duration {
	if h == "" {
		return 0
	}
	h = strings.TrimSpace(h)
	if secs, err := strconv.Atoi(h); err == nil {
		if secs < 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		d := time.Until(t)
		if d > 0 {
			return d
		}
	}
	return 0
}

// doWithRetry issues one HTTP request with retry/backoff on 429/529/5xx,
// rate-limit bodies and transient network errors. The returned response is a
// non-retryable response whose body the caller must close/read.
func (b *baseProvider) doWithRetry(ctx context.Context, client *http.Client, endpoint string, headers map[string]string, body []byte) (*http.Response, error) {
	var lastErr error
	for attempt := 1; attempt <= maxRetryAttempts; attempt++ {
		var wait time.Duration
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			if attempt == maxRetryAttempts || !isRetryableNetErr(err) {
				return nil, err
			}
			wait = backoffDelay(attempt, 0)
		} else {
			retry := retryableStatuses[resp.StatusCode]
			var bodyText string
			if !retry && (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity) {
				rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
				resp.Body.Close()
				bodyText = string(rb)
				retry = isRateLimitBody(bodyText)
				if !retry {
					// Not retryable: restore the body for the caller.
					resp.Body = io.NopCloser(bytes.NewReader(rb))
					return resp, nil
				}
			}
			if !retry {
				return resp, nil
			}
			if attempt == maxRetryAttempts {
				if bodyText != "" {
					lastErr = fmt.Errorf("ai: %s: %s", resp.Status, strings.TrimSpace(bodyText))
				} else {
					lastErr = fmt.Errorf("ai: %s", resp.Status)
				}
				resp.Body.Close()
				return nil, lastErr
			}
			wait = backoffDelay(attempt, parseRetryAfter(resp.Header.Get("Retry-After")))
			io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("ai: retries exhausted")
	}
	return nil, lastErr
}

// ---- context overflow ----

var overflowMarkers = []string{
	"context length", "context_length_exceeded", "context window",
	"context window exceeded", "prompt is too long", "maximum context",
	"input is too long", "too many tokens", "exceeds the model",
	"reduce the length", "token limit",
}

func isOverflowBody(body string) bool {
	lb := strings.ToLower(body)
	for _, m := range overflowMarkers {
		if strings.Contains(lb, m) {
			return true
		}
	}
	return false
}

var overflowTokenPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(?:prompt|input)[^0-9]{0,40}?(\d{3,9})\s*tokens`),
	regexp.MustCompile(`(?i)(\d{3,9})\s*(?:input\s+|prompt\s+)?tokens[^0-9]{0,20}(?:exceed|too many|maximum)`),
	regexp.MustCompile(`(?i)"prompt_tokens"\s*:\s*(\d{1,9})`),
	regexp.MustCompile(`(?i)"input_tokens"\s*:\s*(\d{1,9})`),
	regexp.MustCompile(`(?i)maximum[^0-9]{0,40}?(\d{3,9})\s*tokens`),
}

// parseOverflowTokens extracts the reported input/prompt token count from an
// overflow error body.
func parseOverflowTokens(body string) (int, bool) {
	for _, re := range overflowTokenPatterns {
		if m := re.FindStringSubmatch(body); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				return n, true
			}
		}
	}
	return 0, false
}

// adaptMaxTokens shrinks max_tokens after a context-overflow error.
func (b *baseProvider) adaptMaxTokens(cur, reportedInput int) int {
	next := cur / 2
	if reportedInput > 0 && b.price.ContextWindow > 0 {
		next = b.price.ContextWindow - reportedInput - costTailGuard
	}
	if next >= cur {
		next = cur / 2
	}
	if next < minMaxTokens {
		next = minMaxTokens
	}
	if next == cur {
		next = cur - 256
		if next < minMaxTokens {
			next = minMaxTokens
		}
	}
	return next
}

// readJSONBody reads a bounded body and closes it.
func readJSONBody(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, 1<<20))
	return string(b)
}

// jsonArgs renders an args value for wire use.
func jsonArgs(args any, invalid string) any {
	if args != nil {
		return args
	}
	// Note: json.RawMessage{} (empty) is rejected by Go's json v2 marshaler
	// ("unexpected end of JSON input"); invalid args degrade to {} on wire.
	_ = invalid
	return map[string]any{}
}

// argsRaw renders tool args as a JSON string (openai wire format).
func argsRaw(args any, invalid string) string {
	if invalid != "" {
		return invalid
	}
	if args == nil {
		return "{}"
	}
	b, err := json.Marshal(args)
	if err != nil {
		return "{}"
	}
	return string(b)
}
