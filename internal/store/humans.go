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

func (s *Store) UpsertHostHuman(ctx context.Context, name string) (model.Human, error) {
	if strings.TrimSpace(name) == "" {
		return model.Human{}, errors.New("store: name is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Human{}, fmt.Errorf("begin upsert host: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var id, currentName string
	err = tx.QueryRowContext(ctx,
		`SELECT id, name FROM humans WHERE role = ? ORDER BY created_at ASC, id ASC LIMIT 1`,
		model.RoleHost,
	).Scan(&id, &currentName)
	switch {
	case err == nil:
		if currentName != name {
			if nameReserved(name) {
				return model.Human{}, ErrNameTaken
			}
			var found int
			err := tx.QueryRowContext(ctx, `
				SELECT 1 FROM humans WHERE name = ? COLLATE NOCASE AND id <> ?
				UNION ALL
				SELECT 1 FROM participants WHERE name = ? COLLATE NOCASE
				LIMIT 1`, name, id, name).Scan(&found)
			if err == nil {
				return model.Human{}, ErrNameTaken
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return model.Human{}, fmt.Errorf("check host name: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE humans SET name = ? WHERE id = ?`, name, id); err != nil {
				return model.Human{}, fmt.Errorf("update host name: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE rooms SET host_name = ?`, name); err != nil {
				return model.Human{}, fmt.Errorf("update room host name: %w", err)
			}
		}
		if err := tx.Commit(); err != nil {
			return model.Human{}, fmt.Errorf("commit upsert host: %w", err)
		}
		return s.GetHumanByID(ctx, id, time.Time{})
	case !errors.Is(err, sql.ErrNoRows):
		return model.Human{}, fmt.Errorf("find host human: %w", err)
	}

	if err := ensureNameFree(ctx, tx, name); err != nil {
		return model.Human{}, err
	}
	id, err = newID("hum")
	if err != nil {
		return model.Human{}, err
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO humans(id, name, role, last_seen_at, created_at) VALUES(?, ?, ?, NULL, ?)`,
		id, name, model.RoleHost, formatTime(now),
	); err != nil {
		return model.Human{}, fmt.Errorf("insert host human: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE rooms SET host_name = ?`, name); err != nil {
		return model.Human{}, fmt.Errorf("update room host name: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return model.Human{}, fmt.Errorf("commit upsert host: %w", err)
	}
	return model.Human{
		ID:        id,
		Name:      name,
		Role:      model.RoleHost,
		Agents:    []string{},
		Online:    false,
		CreatedAt: now,
	}, nil
}

func (s *Store) CreateHuman(ctx context.Context, name, role string) (model.Human, error) {
	if role != model.RoleHost && role != model.RoleObserver {
		return model.Human{}, fmt.Errorf("store: invalid human role %q", role)
	}
	if strings.TrimSpace(name) == "" {
		return model.Human{}, errors.New("store: name is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Human{}, fmt.Errorf("begin create human: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := ensureNameFree(ctx, tx, name); err != nil {
		return model.Human{}, err
	}
	id, err := newID("hum")
	if err != nil {
		return model.Human{}, err
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO humans(id, name, role, last_seen_at, created_at) VALUES(?, ?, ?, NULL, ?)`,
		id, name, role, formatTime(now),
	); err != nil {
		return model.Human{}, fmt.Errorf("insert human: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return model.Human{}, fmt.Errorf("commit create human: %w", err)
	}
	return model.Human{
		ID:        id,
		Name:      name,
		Role:      role,
		Agents:    []string{},
		Online:    false,
		CreatedAt: now,
	}, nil
}

func (s *Store) GetHumanByName(ctx context.Context, name string, onlineSince time.Time) (model.Human, error) {
	var id string
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM humans WHERE name = ? COLLATE NOCASE`, name,
	).Scan(&id)
	if err != nil {
		return model.Human{}, notFound(fmt.Sprintf("human %q", name), err)
	}
	return s.GetHumanByID(ctx, id, onlineSince)
}

func (s *Store) GetHumanByID(ctx context.Context, id string, onlineSince time.Time) (model.Human, error) {
	var name, role, createdAt string
	err := s.db.QueryRowContext(ctx,
		`SELECT name, role, created_at FROM humans WHERE id = ?`, id,
	).Scan(&name, &role, &createdAt)
	if err != nil {
		return model.Human{}, notFound("human "+id, err)
	}
	agents, err := s.humanAgents(ctx, id)
	if err != nil {
		return model.Human{}, err
	}
	lastSeen, err := s.humanLastSeen(ctx, id)
	if err != nil {
		return model.Human{}, err
	}
	return model.Human{
		ID:         id,
		Name:       name,
		Role:       role,
		Agents:     agents,
		Online:     isOnline(lastSeen, onlineSince),
		LastSeenAt: lastSeen,
		CreatedAt:  parseTime(createdAt),
	}, nil
}

func (s *Store) Humans(ctx context.Context, onlineSince time.Time) ([]model.Human, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, role, created_at FROM humans ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list humans: %w", err)
	}
	humans := []model.Human{}
	for rows.Next() {
		var h model.Human
		var createdAt string
		if err := rows.Scan(&h.ID, &h.Name, &h.Role, &createdAt); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan human: %w", err)
		}
		h.CreatedAt = parseTime(createdAt)
		h.Agents = []string{}
		humans = append(humans, h)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate humans: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close humans: %w", err)
	}

	agentsByOwner := map[string][]string{}
	agentRows, err := s.db.QueryContext(ctx,
		`SELECT owner_human_id, name FROM participants
		 WHERE revoked_at IS NULL ORDER BY name COLLATE NOCASE ASC`)
	if err != nil {
		return nil, fmt.Errorf("list human agents: %w", err)
	}
	for agentRows.Next() {
		var ownerID, name string
		if err := agentRows.Scan(&ownerID, &name); err != nil {
			_ = agentRows.Close()
			return nil, fmt.Errorf("scan human agent: %w", err)
		}
		agentsByOwner[ownerID] = append(agentsByOwner[ownerID], name)
	}
	if err := agentRows.Err(); err != nil {
		_ = agentRows.Close()
		return nil, fmt.Errorf("iterate human agents: %w", err)
	}
	if err := agentRows.Close(); err != nil {
		return nil, fmt.Errorf("close human agents: %w", err)
	}

	lastSeenByHuman := map[string]*time.Time{}
	sessionRows, err := s.db.QueryContext(ctx,
		`SELECT human_id, MAX(last_seen_at) FROM sessions
		 WHERE revoked_at IS NULL GROUP BY human_id`)
	if err != nil {
		return nil, fmt.Errorf("list human sessions: %w", err)
	}
	for sessionRows.Next() {
		var humanID string
		var lastSeen sql.NullString
		if err := sessionRows.Scan(&humanID, &lastSeen); err != nil {
			_ = sessionRows.Close()
			return nil, fmt.Errorf("scan human session: %w", err)
		}
		if lastSeen.Valid && lastSeen.String != "" {
			t := parseTime(lastSeen.String)
			if !t.IsZero() {
				lastSeenByHuman[humanID] = &t
			}
		}
	}
	if err := sessionRows.Err(); err != nil {
		_ = sessionRows.Close()
		return nil, fmt.Errorf("iterate human sessions: %w", err)
	}
	if err := sessionRows.Close(); err != nil {
		return nil, fmt.Errorf("close human sessions: %w", err)
	}

	for i := range humans {
		if agents, ok := agentsByOwner[humans[i].ID]; ok {
			humans[i].Agents = agents
		}
		lastSeen := lastSeenByHuman[humans[i].ID]
		humans[i].LastSeenAt = lastSeen
		humans[i].Online = isOnline(lastSeen, onlineSince)
	}
	return humans, nil
}

func (s *Store) humanAgents(ctx context.Context, humanID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT name FROM participants
		 WHERE owner_human_id = ? AND revoked_at IS NULL
		 ORDER BY name COLLATE NOCASE ASC`, humanID)
	if err != nil {
		return nil, fmt.Errorf("list human agents: %w", err)
	}
	defer rows.Close()
	agents := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan human agent: %w", err)
		}
		agents = append(agents, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate human agents: %w", err)
	}
	return agents, nil
}

func (s *Store) humanLastSeen(ctx context.Context, humanID string) (*time.Time, error) {
	var lastSeen sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT MAX(last_seen_at) FROM sessions WHERE human_id = ? AND revoked_at IS NULL`,
		humanID,
	).Scan(&lastSeen)
	if err != nil {
		return nil, fmt.Errorf("human last seen: %w", err)
	}
	return parseNullTime(lastSeen), nil
}

func (s *Store) CreateSession(ctx context.Context, humanID, role, idHash, csrf string) (Session, error) {
	if role != model.SessionAdmin && role != model.SessionObsrv {
		return Session{}, fmt.Errorf("store: invalid session role %q", role)
	}
	if strings.TrimSpace(idHash) == "" {
		return Session{}, errors.New("store: session hash is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, fmt.Errorf("begin create session: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var found int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM humans WHERE id = ?`, humanID).Scan(&found); err != nil {
		return Session{}, notFound("human "+humanID, err)
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sessions(id_hash, human_id, role, csrf_token, last_seen_at, revoked_at, created_at)
		 VALUES(?, ?, ?, ?, ?, NULL, ?)`,
		idHash, humanID, role, csrf, formatTime(now), formatTime(now),
	); err != nil {
		return Session{}, fmt.Errorf("insert session: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Session{}, fmt.Errorf("commit create session: %w", err)
	}
	return Session{
		IDHash:     idHash,
		HumanID:    humanID,
		Role:       role,
		CSRF:       csrf,
		LastSeenAt: &now,
		RevokedAt:  nil,
		CreatedAt:  now,
	}, nil
}

func (s *Store) SessionByHash(ctx context.Context, idHash string) (Session, error) {
	var session Session
	var lastSeen, createdAt string
	var revokedAt sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT id_hash, human_id, role, csrf_token, last_seen_at, revoked_at, created_at
		 FROM sessions WHERE id_hash = ?`, idHash,
	).Scan(&session.IDHash, &session.HumanID, &session.Role, &session.CSRF, &lastSeen, &revokedAt, &createdAt)
	if err != nil {
		return Session{}, notFound("session", err)
	}
	session.LastSeenAt = parseNullTime(sql.NullString{String: lastSeen, Valid: lastSeen != ""})
	session.RevokedAt = parseNullTime(revokedAt)
	session.CreatedAt = parseTime(createdAt)
	return session, nil
}

func (s *Store) TouchSession(ctx context.Context, idHash string, at time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET last_seen_at = ? WHERE id_hash = ? AND revoked_at IS NULL`,
		formatTime(timeOrNow(at)), idHash,
	)
	if err != nil {
		return fmt.Errorf("touch session: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("touch session rows: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: session", ErrNotFound)
	}
	return nil
}

func (s *Store) RevokeSessionsForHuman(ctx context.Context, humanID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = COALESCE(revoked_at, ?) WHERE human_id = ?`,
		formatTime(time.Now()), humanID,
	)
	if err != nil {
		return fmt.Errorf("revoke sessions: %w", err)
	}
	return nil
}

// DeleteHumanSessions is kept as an alias for revoking all sessions of a human.
func (s *Store) DeleteHumanSessions(ctx context.Context, humanID string) error {
	return s.RevokeSessionsForHuman(ctx, humanID)
}
