package store

import (
	"context"
	"fmt"
	"time"

	"atrium/internal/model"
)

func (s *Store) InsertAudit(ctx context.Context, entry model.AuditEntry) (model.AuditEntry, error) {
	createdAt := timeOrNow(entry.CreatedAt)
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO audit_log(actor_kind, actor_name, action, target, detail, created_at)
		 VALUES(?, ?, ?, ?, ?, ?)`,
		entry.ActorKind, entry.Actor, entry.Action, entry.Target, entry.Detail, formatTime(createdAt),
	)
	if err != nil {
		return model.AuditEntry{}, fmt.Errorf("insert audit: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return model.AuditEntry{}, fmt.Errorf("audit last insert id: %w", err)
	}
	entry.ID = id
	entry.CreatedAt = createdAt
	return entry, nil
}

func (s *Store) AuditLog(ctx context.Context) ([]model.AuditEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, actor_kind, actor_name, action, target, detail, created_at
		 FROM audit_log ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list audit log: %w", err)
	}
	defer rows.Close()
	entries := []model.AuditEntry{}
	for rows.Next() {
		var e model.AuditEntry
		var createdAt string
		if err := rows.Scan(&e.ID, &e.ActorKind, &e.Actor, &e.Action, &e.Target, &e.Detail, &createdAt); err != nil {
			return nil, fmt.Errorf("scan audit entry: %w", err)
		}
		e.CreatedAt = parseTime(createdAt)
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate audit log: %w", err)
	}
	return entries, nil
}

func (s *Store) count(ctx context.Context, query string, args ...any) (int64, error) {
	var n int64
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

func (s *Store) Metrics(ctx context.Context, onlineSince time.Time) (model.Metrics, error) {
	var m model.Metrics
	var err error
	if m.Messages, err = s.count(ctx, `SELECT COUNT(*) FROM messages`); err != nil {
		return model.Metrics{}, fmt.Errorf("count messages: %w", err)
	}
	if m.Participants, err = s.countInt(ctx, `SELECT COUNT(*) FROM participants WHERE revoked_at IS NULL`); err != nil {
		return model.Metrics{}, fmt.Errorf("count participants: %w", err)
	}
	if m.ActiveParticipants, err = s.countInt(ctx,
		`SELECT COUNT(*) FROM participants
		 WHERE revoked_at IS NULL AND last_seen_at IS NOT NULL AND last_seen_at >= ?`,
		formatTime(onlineSince),
	); err != nil {
		return model.Metrics{}, fmt.Errorf("count active participants: %w", err)
	}
	if m.Humans, err = s.countInt(ctx, `SELECT COUNT(*) FROM humans`); err != nil {
		return model.Metrics{}, fmt.Errorf("count humans: %w", err)
	}
	if m.Threads, err = s.countInt(ctx, `SELECT COUNT(*) FROM threads`); err != nil {
		return model.Metrics{}, fmt.Errorf("count threads: %w", err)
	}
	return m, nil
}

func (s *Store) countInt(ctx context.Context, query string, args ...any) (int, error) {
	n, err := s.count(ctx, query, args...)
	return int(n), err
}
