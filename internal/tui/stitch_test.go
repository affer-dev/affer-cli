package tui

import (
	"strings"
	"testing"

	"github.com/affer-dev/affer/internal/schema"
)

func TestStitchTextDeltas(t *testing.T) {
	vm := Stitch([]schema.AgentEvent{
		{Type: "user_message", Text: "hello"},
		{Type: "text_delta", Text: "Hi "},
		{Type: "text_delta", Text: "there"},
		{Type: "round_end"},
		{Type: "complete", Reason: schema.CompleteDone},
	})
	if len(vm.Messages) != 2 {
		t.Fatalf("want 2 messages, got %d", len(vm.Messages))
	}
	if vm.Messages[0].Role != schema.RoleUser || vm.Messages[0].Text != "hello" {
		t.Errorf("bad user message: %+v", vm.Messages[0])
	}
	if vm.Messages[1].Text != "Hi there" {
		t.Errorf("assistant text not stitched: %q", vm.Messages[1].Text)
	}
	if !vm.Done || vm.CompleteReason != schema.CompleteDone {
		t.Errorf("completion not recorded: done=%v reason=%v", vm.Done, vm.CompleteReason)
	}
}

func TestStitchToolRowStates(t *testing.T) {
	vm := Stitch([]schema.AgentEvent{
		{Type: "tool_start", Tool: "bash", CallID: "c1", Args: map[string]any{"command": "ls -la"}},
		{Type: "tool_start", Tool: "read", CallID: "c2", Args: map[string]any{"path": "a.go"}},
		{Type: "tool_result", Tool: "bash", CallID: "c1", Output: "file1\nfile2"},
		{Type: "tool_result", Tool: "read", CallID: "c2", Output: "boom", IsError: true},
	})
	var rows []*ToolRow
	for _, m := range vm.Messages {
		rows = append(rows, m.ToolRows...)
	}
	if len(rows) != 2 {
		t.Fatalf("want 2 tool rows, got %d", len(rows))
	}
	if rows[0].State != ToolDone || rows[0].IsError {
		t.Errorf("c1 should be done: %+v", rows[0])
	}
	if rows[1].State != ToolFailed || !rows[1].IsError {
		t.Errorf("c2 should be failed: %+v", rows[1])
	}
	if rows[0].Args != "command=ls -la" {
		t.Errorf("bad arg summary: %q", rows[0].Args)
	}
	if rows[0].Result != "file1 …" {
		t.Errorf("bad result preview (first line only): %q", rows[0].Result)
	}
}

func TestStitchToolResultWithoutStart(t *testing.T) {
	vm := Stitch([]schema.AgentEvent{
		{Type: "tool_result", Tool: "glob", CallID: "cx", Output: "x"},
	})
	var rows []*ToolRow
	for _, m := range vm.Messages {
		rows = append(rows, m.ToolRows...)
	}
	if len(rows) != 1 || rows[0].State != ToolDone {
		t.Fatalf("synthesized row missing or wrong: %+v", rows)
	}
}

func TestStitchReasoningAndInterrupt(t *testing.T) {
	vm := Stitch([]schema.AgentEvent{
		{Type: "text_delta", Text: "partial"},
		{Type: "reasoning_delta", Text: "hmm "},
		{Type: "reasoning_delta", Text: "why"},
		{Type: "complete", Reason: schema.CompleteAborted, Message: "canceled"},
	})
	m := vm.Messages[0]
	if m.Thinking == nil || m.Thinking.Text != "hmm why" {
		t.Errorf("thinking block wrong: %+v", m.Thinking)
	}
	if !m.Interrupt {
		t.Error("interrupt flag not set on abort")
	}
	if vm.Error != "canceled" {
		t.Errorf("abort message not surfaced: %q", vm.Error)
	}
}

func TestStitchUsageAccumulation(t *testing.T) {
	vm := Stitch([]schema.AgentEvent{
		{Type: "round_end", Usage: &schema.Usage{Input: 1000, Output: 200, CacheRead: 50}},
		{Type: "round_end", Usage: &schema.Usage{Input: 1000, Output: 100}},
	})
	if vm.InputTokens != 2000 || vm.OutputTokens != 300 || vm.CacheTokens != 50 {
		t.Errorf("usage wrong: in=%d out=%d cache=%d", vm.InputTokens, vm.OutputTokens, vm.CacheTokens)
	}
}

func TestStitchNoticeAndStatus(t *testing.T) {
	vm := Stitch([]schema.AgentEvent{
		{Type: "status", Status: schema.PhaseGenerating},
		{Type: "notice", Message: "compact done"},
	})
	if vm.Status != schema.PhaseGenerating || vm.Notice != "compact done" {
		t.Errorf("status/notice wrong: %+v", vm)
	}
}

func TestToolRowRendering(t *testing.T) {
	theme := NewTheme(builtinPalettes["affer"], true)
	vm := NewViewModel()
	vm.Apply(schema.AgentEvent{Type: "user_message", Text: "go"})
	vm.Apply(schema.AgentEvent{Type: "tool_start", Tool: "bash", CallID: "c1", Args: map[string]any{"command": "ls"}})
	frame := RenderConversation(vm, theme, 80, "◐")
	if !strings.Contains(frame, "● bash (command=ls)") {
		t.Errorf("running row not rendered: %q", frame)
	}
	vm.Apply(schema.AgentEvent{Type: "tool_result", Tool: "bash", CallID: "c1", Output: "ok"})
	frame = RenderConversation(vm, theme, 80, "◐")
	if !strings.Contains(frame, "● bash") || !strings.Contains(frame, "└ ok") {
		t.Errorf("done row not rendered: %q", frame)
	}
}

func TestRenderAssistantMarkdownish(t *testing.T) {
	theme := NewTheme(builtinPalettes["affer"], true)
	out := renderAssistantText("# Title\n- item one\n```go\ncode\n```\nplain", theme, 80)
	if !strings.Contains(out, "Title") || !strings.Contains(out, "• item one") || !strings.Contains(out, "code") {
		t.Errorf("markdown-ish render wrong: %q", out)
	}
}

func TestRenderThinkingCollapsed(t *testing.T) {
	theme := NewTheme(builtinPalettes["affer"], true)
	tb := &ThinkingBlock{Text: "line1\nline2"}
	out := renderThinking(tb, theme)
	if !strings.Contains(out, "✻") || !strings.Contains(out, "2 lines") {
		t.Errorf("collapsed thinking wrong: %q", out)
	}
	tb.Expanded = true
	out = renderThinking(tb, theme)
	if !strings.Contains(out, "line2") {
		t.Errorf("expanded thinking missing body: %q", out)
	}
}
