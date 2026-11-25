// Package mockapi provides in-process httptest mock servers for the three
// provider wire protocols, driven by ordered response scenarios and
// recording every received request body for assertions.
package mockapi

import (
	"net/http"
	"net/http/httptest"
	"sync"
)

// Response is one HTTP response in a scenario.
type Response struct {
	Status     int               // default 200
	Headers    map[string]string // extra headers
	RetryAfter string            // Retry-After header value
	Body       string            // plain (non-SSE) response body; wins over Events
	Events     []string          // ordered SSE data payloads
}

// Scenario is the ordered list of responses the mock will serve; the last
// response repeats for any further requests.
type Scenario struct {
	Responses []Response
}

// Mock is an httptest server plus a thread-safe record of request bodies.
type Mock struct {
	*httptest.Server
	mu     sync.Mutex
	bodies [][]byte
	proto  string // "anthropic" | "openai" | "gemini"
}

// Bodies returns a copy of all recorded request bodies in order.
func (m *Mock) Bodies() [][]byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([][]byte, len(m.bodies))
	copy(out, m.bodies)
	return out
}

// Count returns the number of requests received.
func (m *Mock) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.bodies)
}

// LastBody returns the most recent request body.
func (m *Mock) LastBody() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.bodies) == 0 {
		return nil
	}
	return m.bodies[len(m.bodies)-1]
}

func newMock(proto string, sc Scenario) *Mock {
	m := &Mock{proto: proto}
	idx := 0
	var mu sync.Mutex
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := make([]byte, r.ContentLength)
		if r.ContentLength > 0 {
			readFull(r, body)
		}
		m.mu.Lock()
		m.bodies = append(m.bodies, body)
		m.mu.Unlock()

		mu.Lock()
		resp := sc.Responses[len(sc.Responses)-1]
		if idx < len(sc.Responses) {
			resp = sc.Responses[idx]
		}
		idx++
		mu.Unlock()

		status := resp.Status
		if status == 0 {
			status = http.StatusOK
		}
		for k, v := range resp.Headers {
			w.Header().Set(k, v)
		}
		if resp.RetryAfter != "" {
			w.Header().Set("Retry-After", resp.RetryAfter)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(status)

		if resp.Body != "" {
			_, _ = w.Write([]byte(resp.Body))
			return
		}
		flusher, _ := w.(http.Flusher)
		for _, ev := range resp.Events {
			_, _ = w.Write([]byte("data: " + ev + "\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	return m
}

func readFull(r *http.Request, buf []byte) {
	off := 0
	for off < len(buf) {
		n, err := r.Body.Read(buf[off:])
		off += n
		if err != nil {
			return
		}
	}
}

// MockAnthropic starts a mock anthropic server.
func MockAnthropic(sc Scenario) *Mock { return newMock("anthropic", sc) }

// MockOpenAI starts a mock openai-compatible server.
func MockOpenAI(sc Scenario) *Mock { return newMock("openai", sc) }

// MockGemini starts a mock gemini server.
func MockGemini(sc Scenario) *Mock { return newMock("gemini", sc) }
