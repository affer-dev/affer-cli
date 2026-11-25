// Command mockllm serves a standalone Anthropic-protocol mock on a fixed
// port for interactive testing. Behavior is driven by the last user text:
//   - contains "slow"  -> waits 6s before answering (interrupt tests)
//   - contains "long"  -> streams 200 numbered lines
//   - contains "error" -> HTTP 500
//   - contains "tool"  -> returns a run_shell tool call
//   - contains "think" -> reasoning deltas then text
//   - otherwise        -> short text reply
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func lastUserText(body []byte) string {
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(body, &req)
	for i := len(req.Messages) - 1; i >= 0; i-- {
		m := req.Messages[i]
		if m.Role != "user" {
			continue
		}
		var sb strings.Builder
		for _, c := range m.Content {
			if c.Type == "text" {
				sb.WriteString(c.Text)
			}
		}
		if s := sb.String(); s != "" {
			return s
		}
	}
	return ""
}

func main() {
	port := "8791"
	if len(os.Args) > 1 {
		port = os.Args[1]
	}
	http.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(io.LimitReader(r.Body, 1<<20))
		}
		text := lastUserText(body)

		if strings.Contains(text, "error") {
			w.WriteHeader(500)
			fmt.Fprint(w, `{"type":"error","error":{"type":"api_error","message":"mock upstream failure"}}`)
			return
		}
		if strings.Contains(text, "slow") {
			time.Sleep(6 * time.Second)
		}

		w.Header().Set("Content-Type", "text/event-stream")
		f := w.(http.Flusher)
		ev := func(name, data string) {
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data)
			f.Flush()
		}
		ev("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":11}}}`)

		switch {
		case strings.Contains(text, "tool"):
			ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_mock1","name":"bash"}}`)
			ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"command\":"}}`)
			ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"echo mock-shell-ok\"}"}}`)
			ev("content_block_stop", `{"type":"content_block_stop","index":0}`)
			ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":21}}`)
		case strings.Contains(text, "think"):
			ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`)
			for _, piece := range []string{"Let me look at ", "the repository ", "structure first."} {
				b, _ := json.Marshal(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": piece}})
				ev("content_block_delta", string(b))
				time.Sleep(80 * time.Millisecond)
			}
			ev("content_block_stop", `{"type":"content_block_stop","index":0}`)
			ev("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text"}}`)
			ev("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Done thinking — the answer is 42."}}`)
			ev("content_block_stop", `{"type":"content_block_stop","index":1}`)
			ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":30}}`)
		case strings.Contains(text, "long"):
			ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`)
			for i := 1; i <= 200; i++ {
				b, _ := json.Marshal(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": fmt.Sprintf("line %03d of a long streamed answer\n", i)}})
				ev("content_block_delta", string(b))
			}
			ev("content_block_stop", `{"type":"content_block_stop","index":0}`)
			ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":900}}`)
		default:
			ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`)
			ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello from the mock. The harness is alive."}}`)
			ev("content_block_stop", `{"type":"content_block_stop","index":0}`)
			ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":20}}`)
		}
		ev("message_stop", `{"type":"message_stop"}`)
	})
	fmt.Println("mock llm listening on 127.0.0.1:" + port)
	if err := http.ListenAndServe("127.0.0.1:"+port, nil); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
