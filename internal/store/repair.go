package store

import (
	"database/sql"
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
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var lastID, lastRole string
	err = tx.QueryRow(`SELECT id, role FROM messages WHERE session_id = ? ORDER BY rowid DESC LIMIT 1`, sessionID).Scan(&lastID, &lastRole)
	if err == sql.ErrNoRows {
		return nil // empty conversation: nothing to repair
	}
	if err != nil {
		return err
	}
	if lastRole != "assistant" {
		return nil
	}

	rows, err := tx.Query(`SELECT id, data FROM parts WHERE message_id = ? AND session_id = ? ORDER BY rowid`, lastID, sessionID)
	if err != nil {
		return err
	}
	var parts []schema.Part
	for rows.Next() {
		var id, data string
		if err := rows.Scan(&id, &data); err != nil {
			rows.Close()
			return err
		}
		p, err := unmarshalPart(id, data)
		if err != nil {
			rows.Close()
			return err
		}
		parts = append(parts, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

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
	if _, err := tx.Exec(`INSERT INTO messages(id, session_id, role, time_created) VALUES(?,?,?,?)`,
		msg.ID, msg.SessionID, string(msg.Role), msg.TimeCreated); err != nil {
		return fmt.Errorf("store: append repair message: %w", err)
	}
	for i, c := range calls {
		p := schema.Part{
			ID:      fmt.Sprintf("repair_part_%s_%d_%d", sessionID, now, i),
			Type:    schema.PartToolResult,
			CallID:  c.CallID,
			Tool:    c.Tool,
			Output:  "tool call was interrupted; no result recorded",
			IsError: true,
			Time:    now,
		}
		data, err := marshalPart(p)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO parts(id, message_id, session_id, type, call_id, data, time_created)
			VALUES(?,?,?,?,?,?,?)`,
			p.ID, msg.ID, msg.SessionID, string(p.Type), nullString(p.CallID), data, p.Time); err != nil {
			return fmt.Errorf("store: append repair part: %w", err)
		}
	}
	return tx.Commit()
}
