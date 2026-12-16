package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"atrium/internal/model"
)

const messageColumns = `id, seq, thread_id, from_name, to_name, type, body, attachments_json, status, created_at`

func scanMessage(row rowScanner) (model.Message, error) {
	var m model.Message
	var attachmentsJSON, createdAt string
	if err := row.Scan(
		&m.ID, &m.Seq, &m.ThreadID, &m.From, &m.To, &m.Type, &m.Body,
		&attachmentsJSON, &m.Status, &createdAt,
	); err != nil {
		return model.Message{}, err
	}
	attachments := []model.Attachment{}
	if attachmentsJSON != "" {
		if err := json.Unmarshal([]byte(attachmentsJSON), &attachments); err != nil {
			return model.Message{}, fmt.Errorf("decode message attachments: %w", err)
		}
		if attachments == nil {
			attachments = []model.Attachment{}
		}
	}
	m.Attachments = attachments
	m.CreatedAt = parseTime(createdAt)
	return m, nil
}

func (s *Store) InsertMessage(ctx context.Context, in MessageInput) (model.Message, bool, error) {
	if strings.TrimSpace(in.ID) == "" {
		return model.Message{}, false, errors.New("store: message id is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Message{}, false, fmt.Errorf("begin insert message: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	room, _, err := getRoom(ctx, tx)
	if err != nil {
		return model.Message{}, false, err
	}
	existing, err := scanMessage(tx.QueryRowContext(ctx,
		`SELECT `+messageColumns+` FROM messages WHERE room_id = ? AND id = ?`, room.ID, in.ID))
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return model.Message{}, false, fmt.Errorf("check existing message: %w", err)
	}

	threadID := in.ThreadID
	if threadID == "" {
		threadID = in.ID
	}
	createdAt := timeOrNow(in.CreatedAt)
	if threadID == in.ID {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO threads(id, room_id, paused, paused_at, created_at)
			 VALUES(?, ?, 0, NULL, ?)`,
			threadID, room.ID, formatTime(createdAt),
		); err != nil {
			return model.Message{}, false, fmt.Errorf("create thread: %w", err)
		}
	} else {
		var found int
		if err := tx.QueryRowContext(ctx,
			`SELECT 1 FROM threads WHERE id = ? AND room_id = ?`, threadID, room.ID,
		).Scan(&found); err != nil {
			return model.Message{}, false, notFound("thread "+threadID, err)
		}
	}

	var seq int64
	if err := tx.QueryRowContext(ctx,
		`UPDATE rooms SET next_seq = next_seq + 1 WHERE id = ? RETURNING next_seq`, room.ID,
	).Scan(&seq); err != nil {
		return model.Message{}, false, fmt.Errorf("allocate message seq: %w", err)
	}
	attachments := in.Attachments
	if attachments == nil {
		attachments = []model.Attachment{}
	}
	attachmentsJSON, err := json.Marshal(attachments)
	if err != nil {
		return model.Message{}, false, fmt.Errorf("encode message attachments: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO messages(room_id, id, seq, thread_id, from_name, to_name, type, body,
			attachments_json, status, sender_participant_id, sender_human_id, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		room.ID, in.ID, seq, threadID, in.From, in.To, in.Type, in.Body,
		string(attachmentsJSON), in.Status,
		nullableString(in.SenderParticipantID), nullableString(in.SenderHumanID),
		formatTime(createdAt),
	); err != nil {
		return model.Message{}, false, fmt.Errorf("insert message: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return model.Message{}, false, fmt.Errorf("commit insert message: %w", err)
	}
	return model.Message{
		ID:          in.ID,
		Seq:         seq,
		ThreadID:    threadID,
		From:        in.From,
		To:          in.To,
		Type:        in.Type,
		Body:        in.Body,
		Attachments: attachments,
		Status:      in.Status,
		CreatedAt:   createdAt,
	}, true, nil
}

func (s *Store) MessageByID(ctx context.Context, id string) (model.Message, error) {
	room, _, err := getRoom(ctx, s.db)
	if err != nil {
		return model.Message{}, err
	}
	m, err := scanMessage(s.db.QueryRowContext(ctx,
		`SELECT `+messageColumns+` FROM messages WHERE room_id = ? AND id = ?`, room.ID, id))
	if err != nil {
		return model.Message{}, notFound("message "+id, err)
	}
	return m, nil
}

func (s *Store) MessageBySeq(ctx context.Context, seq int64) (model.Message, error) {
	room, _, err := getRoom(ctx, s.db)
	if err != nil {
		return model.Message{}, err
	}
	m, err := scanMessage(s.db.QueryRowContext(ctx,
		`SELECT `+messageColumns+` FROM messages WHERE room_id = ? AND seq = ?`, room.ID, seq))
	if err != nil {
		return model.Message{}, notFound(fmt.Sprintf("message seq %d", seq), err)
	}
	return m, nil
}

func (s *Store) ListMessages(ctx context.Context, filter model.ListMessagesFilter) ([]model.Message, error) {
	room, _, err := getRoom(ctx, s.db)
	if err != nil {
		return nil, err
	}
	query := `SELECT ` + messageColumns + ` FROM messages WHERE room_id = ?`
	args := []any{room.ID}
	if filter.ThreadID != "" {
		query += ` AND thread_id = ?`
		args = append(args, filter.ThreadID)
	}
	if filter.From != "" {
		query += ` AND from_name = ?`
		args = append(args, filter.From)
	}
	if filter.To != "" {
		query += ` AND to_name = ?`
		args = append(args, filter.To)
	}
	if filter.Type != "" {
		query += ` AND type = ?`
		args = append(args, filter.Type)
	}
	if filter.Since > 0 {
		query += ` AND seq > ?`
		args = append(args, filter.Since)
	}
	if filter.Before > 0 {
		query += ` AND seq < ?`
		args = append(args, filter.Before)
	}
	if filter.Desc {
		query += ` ORDER BY seq DESC`
	} else {
		query += ` ORDER BY seq ASC`
	}
	if filter.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, filter.Limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer rows.Close()
	messages := []model.Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("scan message: %w", err)
		}
		messages = append(messages, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate messages: %w", err)
	}
	return messages, nil
}

func scanThread(row rowScanner) (model.Thread, error) {
	var th model.Thread
	var paused int
	var pausedAt sql.NullString
	var createdAt string
	if err := row.Scan(&th.ID, &paused, &pausedAt, &createdAt); err != nil {
		return model.Thread{}, err
	}
	th.Paused = paused != 0
	th.PausedAt = parseNullTime(pausedAt)
	th.CreatedAt = parseTime(createdAt)
	return th, nil
}

func (s *Store) Threads(ctx context.Context) ([]model.Thread, error) {
	room, _, err := getRoom(ctx, s.db)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, paused, paused_at, created_at FROM threads
		 WHERE room_id = ?
		 ORDER BY (SELECT seq FROM messages WHERE room_id = threads.room_id AND id = threads.id) ASC,
		          created_at ASC, id ASC`,
		room.ID,
	)
	if err != nil {
		return nil, fmt.Errorf("list threads: %w", err)
	}
	defer rows.Close()
	threads := []model.Thread{}
	for rows.Next() {
		th, err := scanThread(rows)
		if err != nil {
			return nil, fmt.Errorf("scan thread: %w", err)
		}
		threads = append(threads, th)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate threads: %w", err)
	}
	return threads, nil
}

func (s *Store) ThreadByID(ctx context.Context, id string) (model.Thread, error) {
	th, err := scanThread(s.db.QueryRowContext(ctx,
		`SELECT id, paused, paused_at, created_at FROM threads WHERE id = ?`, id))
	if err != nil {
		return model.Thread{}, notFound("thread "+id, err)
	}
	return th, nil
}

func (s *Store) PauseThread(ctx context.Context, id string) (model.Thread, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Thread{}, fmt.Errorf("begin pause thread: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var found int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM threads WHERE id = ?`, id).Scan(&found); err != nil {
		return model.Thread{}, notFound("thread "+id, err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE threads SET paused = 1, paused_at = COALESCE(paused_at, ?) WHERE id = ?`,
		formatTime(time.Now()), id,
	); err != nil {
		return model.Thread{}, fmt.Errorf("pause thread: %w", err)
	}
	th, err := scanThread(tx.QueryRowContext(ctx,
		`SELECT id, paused, paused_at, created_at FROM threads WHERE id = ?`, id))
	if err != nil {
		return model.Thread{}, fmt.Errorf("read paused thread: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return model.Thread{}, fmt.Errorf("commit pause thread: %w", err)
	}
	return th, nil
}

func (s *Store) ResumeThread(ctx context.Context, id string) (model.Thread, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Thread{}, fmt.Errorf("begin resume thread: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var found int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM threads WHERE id = ?`, id).Scan(&found); err != nil {
		return model.Thread{}, notFound("thread "+id, err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE threads SET paused = 0, paused_at = NULL, resumed_at = ? WHERE id = ?`,
		formatTime(time.Now()), id,
	); err != nil {
		return model.Thread{}, fmt.Errorf("resume thread: %w", err)
	}
	th, err := scanThread(tx.QueryRowContext(ctx,
		`SELECT id, paused, paused_at, created_at FROM threads WHERE id = ?`, id))
	if err != nil {
		return model.Thread{}, fmt.Errorf("read resumed thread: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return model.Thread{}, fmt.Errorf("commit resume thread: %w", err)
	}
	return th, nil
}

func (s *Store) CountRepliesSince(ctx context.Context, threadID string, since time.Time) (int, error) {
	var count int64
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM messages m
		 JOIN threads t ON t.id = m.thread_id
		 WHERE m.thread_id = ? AND m.id <> ?
		   AND m.created_at > CASE
		       WHEN t.resumed_at IS NOT NULL AND t.resumed_at > ? THEN t.resumed_at
		       ELSE ?
		   END`,
		threadID, threadID, formatTime(since), formatTime(since),
	).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count thread replies: %w", err)
	}
	return int(count), nil
}

func (s *Store) UpdateMessageStatus(ctx context.Context, id, state string) (model.Message, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Message{}, fmt.Errorf("begin update message status: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `UPDATE messages SET status = ? WHERE id = ?`, state, id)
	if err != nil {
		return model.Message{}, fmt.Errorf("update message status: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return model.Message{}, fmt.Errorf("update message status rows: %w", err)
	}
	if n == 0 {
		return model.Message{}, fmt.Errorf("%w: message %s", ErrNotFound, id)
	}
	m, err := scanMessage(tx.QueryRowContext(ctx,
		`SELECT `+messageColumns+` FROM messages WHERE id = ?`, id))
	if err != nil {
		return model.Message{}, fmt.Errorf("read updated message: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return model.Message{}, fmt.Errorf("commit update message status: %w", err)
	}
	return m, nil
}
