package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"atrium/internal/model"
)

func getRoom(ctx context.Context, q dbtx) (model.Room, int64, error) {
	var id, status, hostName, createdAt string
	var nextSeq int64
	err := q.QueryRowContext(ctx,
		`SELECT id, status, host_name, next_seq, created_at
		 FROM rooms ORDER BY created_at ASC, id ASC LIMIT 1`,
	).Scan(&id, &status, &hostName, &nextSeq, &createdAt)
	if err != nil {
		return model.Room{}, 0, notFound("room", err)
	}
	return model.Room{
		ID:        id,
		Status:    status,
		HostName:  hostName,
		CreatedAt: parseTime(createdAt),
	}, nextSeq, nil
}

func (s *Store) EnsureRoom(ctx context.Context, hostName string) (model.Room, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Room{}, fmt.Errorf("begin ensure room: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	room, _, err := getRoom(ctx, tx)
	if err == nil {
		if hostName != "" && room.HostName != hostName {
			if _, err := tx.ExecContext(ctx, `UPDATE rooms SET host_name = ? WHERE id = ?`, hostName, room.ID); err != nil {
				return model.Room{}, fmt.Errorf("update room host name: %w", err)
			}
			room.HostName = hostName
		}
		if err := tx.Commit(); err != nil {
			return model.Room{}, fmt.Errorf("commit ensure room: %w", err)
		}
		return room, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return model.Room{}, err
	}
	id, err := newID("room")
	if err != nil {
		return model.Room{}, err
	}
	now := time.Now().UTC()
	room = model.Room{
		ID:        id,
		Status:    model.RoomStatusActive,
		HostName:  hostName,
		CreatedAt: now,
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO rooms(id, status, host_name, next_seq, created_at) VALUES(?, ?, ?, 0, ?)`,
		room.ID, room.Status, room.HostName, formatTime(room.CreatedAt),
	); err != nil {
		return model.Room{}, fmt.Errorf("insert room: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return model.Room{}, fmt.Errorf("commit ensure room: %w", err)
	}
	return room, nil
}

func (s *Store) Room(ctx context.Context) (model.Room, error) {
	room, _, err := getRoom(ctx, s.db)
	return room, err
}

func (s *Store) SetRoomStatus(ctx context.Context, status string) (model.Room, error) {
	if status != model.RoomStatusActive && status != model.RoomStatusPaused {
		return model.Room{}, fmt.Errorf("store: invalid room status %q", status)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Room{}, fmt.Errorf("begin set room status: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	room, _, err := getRoom(ctx, tx)
	if err != nil {
		return model.Room{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE rooms SET status = ? WHERE id = ?`, status, room.ID); err != nil {
		return model.Room{}, fmt.Errorf("update room status: %w", err)
	}
	room.Status = status
	if err := tx.Commit(); err != nil {
		return model.Room{}, fmt.Errorf("commit set room status: %w", err)
	}
	return room, nil
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	if key == "" {
		return errors.New("store: setting key is required")
	}
	now := formatTime(time.Now())
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings(key, value, updated_at) VALUES(?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, now,
	)
	if err != nil {
		return fmt.Errorf("set setting %q: %w", key, err)
	}
	return nil
}

func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("%w: setting %q", ErrNotFound, key)
		}
		return "", fmt.Errorf("get setting %q: %w", key, err)
	}
	return value, nil
}
