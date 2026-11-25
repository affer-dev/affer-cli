package mockapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestScenarioSequencingAndRecording(t *testing.T) {
	m := MockAnthropic(Scenario{Responses: []Response{
		{Status: 429, RetryAfter: "0", Body: `{"error":{"message":"rate limit"}}`},
		{Events: []string{
			`{"type":"message_start","message":{"usage":{"input_tokens":3}}}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
			`{"type":"message_stop"}`,
		}},
	}})
	defer m.Close()

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Post(m.URL, "application/json", strings.NewReader(`{"model":"m"}`))
			if err != nil {
				t.Error(err)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}()
	}
	wg.Wait()

	if m.Count() != 2 {
		t.Fatalf("count = %d", m.Count())
	}
	var bodies []map[string]any
	for _, b := range m.Bodies() {
		var bm map[string]any
		if err := json.Unmarshal(b, &bm); err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, bm)
	}
	if bodies[0]["model"] != "m" || bodies[1]["model"] != "m" {
		t.Fatal("bodies not recorded")
	}

	// Second request to the running server repeats the last response.
	resp, err := http.Post(m.URL, "application/json", strings.NewReader(`{"again":true}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(raw), "message_delta") {
		t.Fatalf("last response not repeated: %s", raw)
	}
}

func TestOpenAIAndGeminiSSEFormat(t *testing.T) {
	mo := MockOpenAI(Scenario{Responses: []Response{{Events: []string{`{"choices":[]}`, `[DONE]`}}}})
	resp, err := http.Post(mo.URL, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	mo.Close()
	if !strings.Contains(string(raw), "data: {\"choices\":[]}") ||
		!strings.Contains(string(raw), "data: [DONE]") {
		t.Fatalf("openai sse = %q", raw)
	}

	mg := MockGemini(Scenario{Responses: []Response{{Events: []string{`{"candidates":[]}`}}}})
	resp2, err := http.Post(mg.URL, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	raw2, _ := io.ReadAll(resp2.Body)
	mg.Close()
	if !strings.Contains(string(raw2), "data: {\"candidates\":[]}") {
		t.Fatalf("gemini sse = %q", raw2)
	}
}
