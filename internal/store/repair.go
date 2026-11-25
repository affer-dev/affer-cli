package store

import (
	"fmt"

	"github.com/affer-dev/affer/internal/schema"
)

// AddUsage increments the session's cumulative token and cost counters.
// When updateLastInput is true, last_input_tokens is overwritten with
// the prompt count; otherwise it is left untouched.
func (s *Store) AddUsage(sessionID string, prompt, completion, cacheRead int64, cost float64, updateLastInput bool) error {
	if updateLastInput {
		_, err := s.db.Exec(`UPDATE sessions SET
			prompt_tokens = prompt_tokens + ?,
			completion_tokens = completion_tokens + ?,
			cache_read_tokens = cache_read_tokens + ?,
			cost = cost + ?,
			last_input_tokens = ?
			WHERE id = ?`, prompt, completion, cacheRead, cost, prompt, sessionID)
		if err != nil {
			return fmt.Errorf("store: add usage: %w", err)
		}
		return nil
	}
	_, err := s.db.Exec(`UPDATE sessions SET
		prompt_tokens = prompt_tokens + ?,
		completion_tokens = completion_tokens + ?,
		cache_read_tokens = cache_read_tokens + ?,
		cost = cost + ?
		WHERE id = ?`, prompt, completion, cacheRead, cost, sessionID)
	if err != nil {
		return fmt.Errorf("store: add usage: %w", err)
	}
	return nil
}

// SetLastInputTokens overwrites the session's last_input_tokens value.
func (s *Store) SetLastInputTokens(sessionID string, n int64) error {
	_, err := s.db.Exec(`UPDATE sessions SET last_input_tokens = ? WHERE id = ?`, n, sessionID)
	return err
}

// RepairTrailingToolCalls appends a synthetic user message with error
// tool_result parts for unmatched trailing tool_call parts: if the last
// message (by rowid) is an assistant message containing at least one
// tool_call, each unmatched call gets an isError tool_result. Idempotent:
// the last message being user (or having no tool_calls) is a no-op.
func (s *Store) RepairTrailingToolCalls(sessionID string, now int64) error {
	rows, err := s.db.Query(`SELECT rowid, id, role FROM messages WHERE session_id = ? ORDER BY rowid DESC LIMIT 1`, sessionID)
	if err != nil {
		return err
	}
	var lastID, lastRole string
	var lastRowid int64
	hasLast := rows.Next()
	scanErr := rows.Scan(&lastRowid, &lastID, &lastRole)
	rows.Close()
	if !hasLast {
		return nil // empty conversation: nothing to repair
	}
	if scanErr != nil {
		return scanErr
	}
	if lastRole != "assistant" {
		return nil
	}
	parts, err := s.partsForMessage(sessionID, lastID)
	if err != nil {
		return err
	}
	// Collect tool_call parts not answered by a tool_result in this message.
	var calls []schema.Part
	answered := map[string]bool{}
	for _, p := range parts {
		if p.Type == schema.PartToolResult && p.CallID != "" {
			answered[p.CallID] = true
		}
	}
	for _, p := range parts {
		if p.Type == schema.PartToolCall && !answered[p.CallID] {
			calls = append(calls, p)
		}
	}
	if len(calls) == 0 {
		return nil
	}
	msg := &schema.Message{
		ID:          fmt.Sprintf("repair_%s_%d", sessionID, now),
		SessionID:   sessionID,
		Role:        schema.RoleUser,
		TimeCreated: now,
	}
	for i, c := range calls {
		msg.Parts = append(msg.Parts, schema.Part{
			ID:      fmt.Sprintf("repair_part_%d_%d", now, i),
			Type:    schema.PartToolResult,
			CallID:  c.CallID,
			Tool:    c.Tool,
			Output:  "tool call was interrupted; no result recorded",
			IsError: true,
			Time:    now,
		})
	}
	return s.AppendMessage(msg)
}
