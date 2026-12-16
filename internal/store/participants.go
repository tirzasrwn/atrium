package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"atrium/internal/model"
)

const participantSelect = `SELECT p.id, p.name, h.name, p.muted, p.last_seen_at, p.created_at
	FROM participants p JOIN humans h ON h.id = p.owner_human_id`

func scanParticipant(row rowScanner, onlineSince time.Time) (model.Participant, error) {
	var p model.Participant
	var muted int
	var lastSeen sql.NullString
	var createdAt string
	if err := row.Scan(&p.ID, &p.Name, &p.Owner, &muted, &lastSeen, &createdAt); err != nil {
		return model.Participant{}, err
	}
	p.Muted = muted != 0
	p.LastSeenAt = parseNullTime(lastSeen)
	p.Online = isOnline(p.LastSeenAt, onlineSince)
	p.CreatedAt = parseTime(createdAt)
	return p, nil
}

func (s *Store) CreateParticipant(ctx context.Context, name, ownerHumanID, tokenHash string) (model.Participant, error) {
	if strings.TrimSpace(name) == "" {
		return model.Participant{}, errors.New("store: name is required")
	}
	if strings.TrimSpace(tokenHash) == "" {
		return model.Participant{}, errors.New("store: token hash is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Participant{}, fmt.Errorf("begin create participant: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var ownerName string
	if err := tx.QueryRowContext(ctx,
		`SELECT name FROM humans WHERE id = ?`, ownerHumanID,
	).Scan(&ownerName); err != nil {
		return model.Participant{}, notFound("owner human "+ownerHumanID, err)
	}
	if err := ensureNameFree(ctx, tx, name); err != nil {
		return model.Participant{}, err
	}
	id, err := newID("part")
	if err != nil {
		return model.Participant{}, err
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO participants(id, name, owner_human_id, token_hash, muted, revoked_at,
			last_seen_at, last_delivered_seq, created_at)
		 VALUES(?, ?, ?, ?, 0, NULL, NULL, 0, ?)`,
		id, name, ownerHumanID, tokenHash, formatTime(now),
	); err != nil {
		return model.Participant{}, fmt.Errorf("insert participant: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return model.Participant{}, fmt.Errorf("commit create participant: %w", err)
	}
	return model.Participant{
		ID:         id,
		Name:       name,
		Owner:      ownerName,
		Muted:      false,
		Online:     false,
		LastSeenAt: nil,
		CreatedAt:  now,
	}, nil
}

func (s *Store) ParticipantByTokenHash(ctx context.Context, tokenHash string, onlineSince time.Time) (model.Participant, error) {
	p, err := scanParticipant(s.db.QueryRowContext(ctx,
		participantSelect+` WHERE p.token_hash = ? AND p.revoked_at IS NULL`, tokenHash), onlineSince)
	if err != nil {
		return model.Participant{}, notFound("participant", err)
	}
	return p, nil
}

func (s *Store) ParticipantByID(ctx context.Context, id string, onlineSince time.Time) (model.Participant, error) {
	p, err := scanParticipant(s.db.QueryRowContext(ctx,
		participantSelect+` WHERE p.id = ? AND p.revoked_at IS NULL`, id), onlineSince)
	if err != nil {
		return model.Participant{}, notFound("participant "+id, err)
	}
	return p, nil
}

func (s *Store) Participants(ctx context.Context, onlineSince time.Time) ([]model.Participant, error) {
	rows, err := s.db.QueryContext(ctx,
		participantSelect+` WHERE p.revoked_at IS NULL ORDER BY p.created_at ASC, p.id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list participants: %w", err)
	}
	defer rows.Close()
	participants := []model.Participant{}
	for rows.Next() {
		p, err := scanParticipant(rows, onlineSince)
		if err != nil {
			return nil, fmt.Errorf("scan participant: %w", err)
		}
		participants = append(participants, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate participants: %w", err)
	}
	return participants, nil
}

func (s *Store) TouchParticipant(ctx context.Context, id string, at time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE participants SET last_seen_at = ? WHERE id = ? AND revoked_at IS NULL`,
		formatTime(timeOrNow(at)), id,
	)
	if err != nil {
		return fmt.Errorf("touch participant: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("touch participant rows: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: participant %s", ErrNotFound, id)
	}
	return nil
}

func (s *Store) SetParticipantMuted(ctx context.Context, id string, muted bool) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE participants SET muted = ? WHERE id = ? AND revoked_at IS NULL`,
		boolToInt(muted), id,
	)
	if err != nil {
		return fmt.Errorf("set participant muted: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set participant muted rows: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: participant %s", ErrNotFound, id)
	}
	return nil
}

func (s *Store) RevokeParticipant(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin revoke participant: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var found int
	if err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM participants WHERE id = ?`, id,
	).Scan(&found); err != nil {
		return notFound("participant "+id, err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE participants SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?`,
		formatTime(time.Now()), id,
	); err != nil {
		return fmt.Errorf("revoke participant: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit revoke participant: %w", err)
	}
	return nil
}

func (s *Store) GetParticipantCursor(ctx context.Context, id string) (int64, error) {
	var cursor int64
	err := s.db.QueryRowContext(ctx,
		`SELECT last_delivered_seq FROM participants WHERE id = ? AND revoked_at IS NULL`, id,
	).Scan(&cursor)
	if err != nil {
		return 0, notFound("participant "+id, err)
	}
	return cursor, nil
}

// SetParticipantCursorIf advances the participant's cursor only when seq is
// greater than the stored value, and returns the resulting cursor.
func (s *Store) SetParticipantCursorIf(ctx context.Context, id string, seq int64) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin set participant cursor: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var current int64
	if err := tx.QueryRowContext(ctx,
		`SELECT last_delivered_seq FROM participants WHERE id = ? AND revoked_at IS NULL`, id,
	).Scan(&current); err != nil {
		return 0, notFound("participant "+id, err)
	}
	if seq > current {
		if _, err := tx.ExecContext(ctx,
			`UPDATE participants SET last_delivered_seq = ?
			 WHERE id = ? AND revoked_at IS NULL AND last_delivered_seq < ?`,
			seq, id, seq,
		); err != nil {
			return 0, fmt.Errorf("advance participant cursor: %w", err)
		}
		current = seq
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit set participant cursor: %w", err)
	}
	return current, nil
}
