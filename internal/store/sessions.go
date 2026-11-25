package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/affer-dev/affer/internal/schema"
)

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("store: not found")

const sessionCols = `id, parent_id, title, project_dir, time_created, time_updated,
	parent_session_id, summary_message_id, model,
	prompt_tokens, completion_tokens, cache_read_tokens, cost, finished_at,
	todos_json, last_input_tokens`

func scanSession(row interface{ Scan(...any) error }) (*schema.Session, error) {
	var s schema.Session
	var parentID, parentSessionID, summaryID, model, todos sql.NullString
	var finishedAt sql.NullInt64
	err := row.Scan(&s.ID, &parentID, &s.Title, &s.ProjectDir, &s.TimeCreated, &s.TimeUpdated,
		&parentSessionID, &summaryID, &model,
		&s.PromptTokens, &s.CompletionTokens, &s.CacheReadTokens, &s.Cost, &finishedAt,
		&todos, &s.LastInputTokens)
	if err != nil {
		return nil, err
	}
	s.ParentID = parentID.String
	s.ParentSessionID = parentSessionID.String
	s.SummaryMessageID = summaryID.String
	s.Model = model.String
	s.FinishedAt = finishedAt.Int64
	s.TodosJSON = todos.String
	return &s, nil
}

// CreateSession inserts a session. If a session with the same explicit
// ID already exists, the existing row is returned instead (idempotent).
func (s *Store) CreateSession(sess *schema.Session) (*schema.Session, error) {
	if _, err := s.db.Exec(`INSERT INTO sessions(
		id, parent_id, title, project_dir, time_created, time_updated,
		parent_session_id, summary_message_id, model,
		prompt_tokens, completion_tokens, cache_read_tokens, cost, finished_at,
		todos_json, last_input_tokens)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		sess.ID, nullString(sess.ParentID), sess.Title, sess.ProjectDir,
		sess.TimeCreated, sess.TimeUpdated,
		nullString(sess.ParentSessionID), nullString(sess.SummaryMessageID), nullString(sess.Model),
		sess.PromptTokens, sess.CompletionTokens, sess.CacheReadTokens, sess.Cost,
		nullInt64(sess.FinishedAt), nullString(sess.TodosJSON), sess.LastInputTokens); err != nil {
		if existing, gerr := s.GetSession(sess.ID); gerr == nil {
			return existing, nil
		}
		return nil, fmt.Errorf("store: create session: %w", err)
	}
	return sess, nil
}

// GetSession returns the session with the given ID.
func (s *Store) GetSession(id string) (*schema.Session, error) {
	row := s.db.QueryRow(`SELECT `+sessionCols+` FROM sessions WHERE id = ?`, id)
	sess, err := scanSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return sess, err
}

// ListSessions returns sessions for a project ordered by time_updated
// desc. If all is false, at most limit sessions are returned.
func (s *Store) ListSessions(projectDir string, limit int, all bool) ([]*schema.Session, error) {
	q := `SELECT ` + sessionCols + ` FROM sessions WHERE project_dir = ? ORDER BY time_updated DESC, id DESC`
	args := []any{projectDir}
	if !all && limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*schema.Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// UpdateSessionTouch bumps time_updated to now.
func (s *Store) UpdateSessionTouch(id string, now int64) error {
	_, err := s.db.Exec(`UPDATE sessions SET time_updated = ? WHERE id = ?`, now, id)
	return err
}

// SetTitle sets the session title and touches it.
func (s *Store) SetTitle(id, title string, now int64) error {
	_, err := s.db.Exec(`UPDATE sessions SET title = ?, time_updated = ? WHERE id = ?`, title, now, id)
	return err
}

// SetSessionMeta updates summary/model/todos/finished fields.
func (s *Store) SetSessionMeta(id string, summaryMessageID, model, todosJSON string, finishedAt int64) error {
	_, err := s.db.Exec(`UPDATE sessions SET
		summary_message_id = ?, model = ?, todos_json = ?, finished_at = ?
		WHERE id = ?`,
		nullString(summaryMessageID), nullString(model), nullString(todosJSON),
		nullInt64(finishedAt), id)
	return err
}

// descendantIDs returns the transitive set of session IDs descending
// from rootID, following parent_id and parent_session_id.
func descendantIDs(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, rootID string) (map[string]bool, error) {
	ids := map[string]bool{rootID: true}
	frontier := []string{rootID}
	for len(frontier) > 0 {
		next := []string{}
		for _, id := range frontier {
			rows, err := q.Query(`SELECT id FROM sessions WHERE parent_id = ? OR parent_session_id = ?`, id, id)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var child string
				if err := rows.Scan(&child); err != nil {
					rows.Close()
					return nil, err
				}
				if !ids[child] {
					ids[child] = true
					next = append(next, child)
				}
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, err
			}
		}
		frontier = next
	}
	return ids, nil
}

// DeleteSession recursively deletes the session and all descendants
// (their parts, messages, files and session rows) in one transaction.
func (s *Store) DeleteSession(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	ids, err := descendantIDs(tx, id)
	if err != nil {
		tx.Rollback()
		return err
	}
	for sid := range ids {
		for _, q := range []string{
			`DELETE FROM parts WHERE session_id = ?`,
			`DELETE FROM messages WHERE session_id = ?`,
			`DELETE FROM files WHERE session_id = ?`,
			`DELETE FROM sessions WHERE id = ?`,
		} {
			if _, err := tx.Exec(q, sid); err != nil {
				tx.Rollback()
				return fmt.Errorf("store: delete session %s: %w", sid, err)
			}
		}
	}
	return tx.Commit()
}

// History returns the session messages ordered by insertion (rowid).
// When the session has a summary_message_id and includeBeforeSummary is
// false, messages before the summary message are excluded.
func (s *Store) History(sessionID string, includeBeforeSummary bool) ([]schema.Message, error) {
	sess, err := s.GetSession(sessionID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT rowid, id, role, time_created FROM messages WHERE session_id = ? ORDER BY rowid`, sessionID)
	if err != nil {
		return nil, err
	}
	type rowMeta struct {
		id    string
		role  schema.Role
		ts    int64
		rowid int64
	}
	var metas []rowMeta
	for rows.Next() {
		var m rowMeta
		if err := rows.Scan(&m.rowid, &m.id, &m.role, &m.ts); err != nil {
			rows.Close()
			return nil, err
		}
		metas = append(metas, m)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	if sess.SummaryMessageID != "" && !includeBeforeSummary {
		for i, m := range metas {
			if m.id == sess.SummaryMessageID {
				metas = metas[i:]
				break
			}
		}
	}

	var out []schema.Message
	for _, m := range metas {
		msg := schema.Message{ID: m.id, SessionID: sessionID, Role: m.role, TimeCreated: m.ts}
		parts, err := s.partsForMessage(sessionID, m.id)
		if err != nil {
			return nil, err
		}
		msg.Parts = parts
		out = append(out, msg)
	}
	return out, nil
}

func (s *Store) partsForMessage(sessionID, messageID string) ([]schema.Part, error) {
	rows, err := s.db.Query(`SELECT rowid, id, data FROM parts WHERE message_id = ? AND session_id = ? ORDER BY rowid`, messageID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []schema.Part
	for rows.Next() {
		var id, data string
		var rowid int64
		if err := rows.Scan(&rowid, &id, &data); err != nil {
			return nil, err
		}
		p, err := unmarshalPart(id, data)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// AppendMessage inserts a message and its parts in one transaction.
func (s *Store) AppendMessage(msg *schema.Message) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO messages(id, session_id, role, time_created) VALUES(?,?,?,?)`,
		msg.ID, msg.SessionID, string(msg.Role), msg.TimeCreated); err != nil {
		tx.Rollback()
		return fmt.Errorf("store: append message: %w", err)
	}
	for i := range msg.Parts {
		p := msg.Parts[i]
		data, err := marshalPart(p)
		if err != nil {
			tx.Rollback()
			return err
		}
		if _, err := tx.Exec(`INSERT INTO parts(id, message_id, session_id, type, call_id, data, time_created)
			VALUES(?,?,?,?,?,?,?)`,
			p.ID, msg.ID, msg.SessionID, string(p.Type), nullString(p.CallID), data, p.Time); err != nil {
			tx.Rollback()
			return fmt.Errorf("store: append part: %w", err)
		}
	}
	return tx.Commit()
}

// DeleteMessagesAfter truncates messages (and their parts) after the
// given message id; the message itself is kept. If messageID is empty,
// all messages are removed.
func (s *Store) DeleteMessagesAfter(sessionID, messageID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	var cutoff int64
	if messageID != "" {
		err = tx.QueryRow(`SELECT rowid FROM messages WHERE id = ? AND session_id = ?`, messageID, sessionID).Scan(&cutoff)
		if err == sql.ErrNoRows {
			tx.Rollback()
			return ErrNotFound
		}
		if err != nil {
			tx.Rollback()
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM parts WHERE session_id = ? AND message_id IN
		(SELECT id FROM messages WHERE session_id = ? AND rowid > ?)`, sessionID, sessionID, cutoff); err != nil {
		tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`DELETE FROM messages WHERE session_id = ? AND rowid > ?`, sessionID, cutoff); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// ForkSession atomically copies all messages and parts of srcID into a
// new session newID. The summary_message_id of the source is remapped
// to the copy of that message in the fork, and todos_json is copied.
func (s *Store) ForkSession(srcID, newID, newTitle string) error {
	src, err := s.GetSession(srcID)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO sessions(
			id, parent_id, title, project_dir, time_created, time_updated,
			parent_session_id, summary_message_id, model,
			prompt_tokens, completion_tokens, cache_read_tokens, cost, finished_at,
			todos_json, last_input_tokens)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		newID, src.ID, newTitle, src.ProjectDir, src.TimeUpdated, src.TimeUpdated,
		src.ID, nil, src.Model,
		0, 0, 0, 0.0, nil,
		nullString(src.TodosJSON), src.LastInputTokens); err != nil {
		tx.Rollback()
		return fmt.Errorf("store: fork session: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO messages(id, session_id, role, time_created)
		SELECT id || '_fork_' || ?, ?, role, time_created FROM messages WHERE session_id = ?`, newID, newID, srcID); err != nil {
		tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`INSERT INTO parts(id, message_id, session_id, type, call_id, data, time_created)
		SELECT id || '_fork_' || ?, message_id || '_fork_' || ?, ?, type, call_id, data, time_created
		FROM parts WHERE session_id = ?`, newID, newID, newID, srcID); err != nil {
		tx.Rollback()
		return err
	}
	if src.SummaryMessageID != "" {
		if _, err := tx.Exec(`UPDATE sessions SET summary_message_id = ? WHERE id = ?`,
			src.SummaryMessageID+"_fork_"+newID, newID); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// SuggestForkTitle suggests a title for a fork of the given base title:
// "Foo" -> "Foo (fork)" -> "Foo (fork x2)" -> "Foo (fork x3)".
func SuggestForkTitle(base string) string {
	const marker = " (fork"
	idx := strings.LastIndex(base, marker)
	if idx == -1 {
		return base + " (fork)"
	}
	rest := base[idx+len(marker):] // e.g. ")", " x2)", " x3)"
	if rest != ")" && !strings.HasPrefix(rest, " x") || !strings.HasSuffix(rest, ")") {
		return base + " (fork)"
	}
	n := 1
	inner := strings.TrimSuffix(strings.TrimPrefix(rest, " "), ")")
	if inner != "" {
		if strings.HasPrefix(inner, "x") {
			inner = inner[1:]
		} else if inner != "" {
			return base + " (fork)"
		}
		if v, err := strconv.Atoi(inner); err == nil {
			n = v
		} else {
			return base + " (fork)"
		}
	}
	return base[:idx] + fmt.Sprintf(" (fork x%d)", n+1)
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullInt64(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}
