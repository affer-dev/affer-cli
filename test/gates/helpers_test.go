package gates

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// sseBody writes an SSE Anthropic message stream.
func sseBody(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		b.WriteString("data: " + e + "\n\n")
	}
	return b.String()
}

// apiMock is a test HTTP server that counts requests.
type apiMock struct {
	*httptest.Server
	mu    sync.Mutex
	count int
}

func (m *apiMock) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.count
}

// startAnthropicTextMock serves one scripted Anthropic SSE round that
// streams the sentinel reply, then repeats it for further requests.
func startAnthropicTextMock(t *testing.T) *apiMock {
	t.Helper()
	body := sseBody(
		`{"type":"message_start","message":{"usage":{"input_tokens":10}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"MOCK_REPLY_SENTINEL"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		`{"type":"message_stop"}`,
	)
	m := &apiMock{}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		m.mu.Lock()
		m.count++
		m.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(body))
	}))
	t.Cleanup(m.Close)
	return m
}

// startSlowAnthropicMock streams a long SSE response slowly so the CLI
// run can be interrupted mid-round.
func startSlowAnthropicMock(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		chunks := []string{
			`{"type":"message_start","message":{"usage":{"input_tokens":10}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`,
		}
		for _, c := range chunks {
			w.Write([]byte("data: " + c + "\n\n"))
			fl.Flush()
			time.Sleep(100 * time.Millisecond)
		}
		// Drip text deltas for a long time.
		for i := 0; i < 600; i++ {
			ev, _ := json.Marshal(map[string]any{
				"type":  "content_block_delta",
				"index": 0,
				"delta": map[string]any{"type": "text_delta", "text": "still working "},
			})
			w.Write([]byte("data: " + string(ev) + "\n\n"))
			fl.Flush()
			time.Sleep(50 * time.Millisecond)
		}
	})
	return httptest.NewServer(mux)
}
