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

const tokenColumns = `id, kind, owner_name, uses_left, expires_at, revoked_at, created_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanToken(row rowScanner) (model.TokenInfo, error) {
	var info model.TokenInfo
	var expiresAt, createdAt string
	var revokedAt sql.NullString
	if err := row.Scan(&info.ID, &info.Kind, &info.Owner, &info.UsesLeft, &expiresAt, &revokedAt, &createdAt); err != nil {
		return model.TokenInfo{}, err
	}
	info.ExpiresAt = parseTime(expiresAt)
	info.Revoked = revokedAt.Valid && revokedAt.String != ""
	info.CreatedAt = parseTime(createdAt)
	return info, nil
}

func (s *Store) CreateToken(ctx context.Context, kind, owner, tokenHash string, usesLeft int, expiresAt time.Time) (model.TokenInfo, error) {
	if kind != model.TokenKindAgent && kind != model.TokenKindInvite {
		return model.TokenInfo{}, fmt.Errorf("store: invalid token kind %q", kind)
	}
	if strings.TrimSpace(tokenHash) == "" {
		return model.TokenInfo{}, errors.New("store: token hash is required")
	}
	if usesLeft <= 0 {
		usesLeft = 1
	}
	if expiresAt.IsZero() {
		expiresAt = time.Now().Add(24 * time.Hour)
	}
	id, err := newID("tok")
	if err != nil {
		return model.TokenInfo{}, err
	}
	now := time.Now().UTC()
	expiresAt = expiresAt.UTC()
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO tokens(id, kind, token_hash, owner_name, uses_left, expires_at, revoked_at, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, NULL, ?)`,
		id, kind, tokenHash, owner, usesLeft, formatTime(expiresAt), formatTime(now),
	); err != nil {
		return model.TokenInfo{}, fmt.Errorf("insert token: %w", err)
	}
	return model.TokenInfo{
		ID:        id,
		Kind:      kind,
		Owner:     owner,
		UsesLeft:  usesLeft,
		ExpiresAt: expiresAt,
		Revoked:   false,
		CreatedAt: now,
	}, nil
}

func (s *Store) TokenByHash(ctx context.Context, tokenHash string) (model.TokenInfo, error) {
	info, err := scanToken(s.db.QueryRowContext(ctx,
		`SELECT `+tokenColumns+` FROM tokens WHERE token_hash = ?`, tokenHash))
	if err != nil {
		return model.TokenInfo{}, notFound("token", err)
	}
	return info, nil
}

func (s *Store) TokenByID(ctx context.Context, id string) (model.TokenInfo, error) {
	info, err := scanToken(s.db.QueryRowContext(ctx,
		`SELECT `+tokenColumns+` FROM tokens WHERE id = ?`, id))
	if err != nil {
		return model.TokenInfo{}, notFound("token "+id, err)
	}
	return info, nil
}

func (s *Store) ListTokens(ctx context.Context) ([]model.TokenInfo, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+tokenColumns+` FROM tokens ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	defer rows.Close()
	tokens := []model.TokenInfo{}
	for rows.Next() {
		info, err := scanToken(rows)
		if err != nil {
			return nil, fmt.Errorf("scan token: %w", err)
		}
		tokens = append(tokens, info)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate tokens: %w", err)
	}
	return tokens, nil
}

func (s *Store) ConsumeToken(ctx context.Context, tokenHash string) (model.TokenInfo, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.TokenInfo{}, fmt.Errorf("begin consume token: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	info, err := scanToken(tx.QueryRowContext(ctx,
		`SELECT `+tokenColumns+` FROM tokens WHERE token_hash = ?`, tokenHash))
	if err != nil {
		return model.TokenInfo{}, notFound("token", err)
	}
	now := time.Now().UTC()
	if info.Revoked {
		return model.TokenInfo{}, ErrTokenRevoked
	}
	if !info.ExpiresAt.After(now) {
		return model.TokenInfo{}, ErrTokenExpired
	}
	if info.UsesLeft <= 0 {
		return model.TokenInfo{}, ErrTokenUsed
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE tokens SET uses_left = uses_left - 1
		 WHERE id = ? AND uses_left > 0 AND revoked_at IS NULL AND expires_at > ?`,
		info.ID, formatTime(now),
	)
	if err != nil {
		return model.TokenInfo{}, fmt.Errorf("consume token: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return model.TokenInfo{}, fmt.Errorf("consume token rows: %w", err)
	}
	if n != 1 {
		return model.TokenInfo{}, ErrTokenUsed
	}
	if err := tx.Commit(); err != nil {
		return model.TokenInfo{}, fmt.Errorf("commit consume token: %w", err)
	}
	info.UsesLeft--
	return info, nil
}

func (s *Store) RotateToken(ctx context.Context, oldID, newTokenHash string, usesLeft int, expiresAt time.Time) (model.TokenInfo, error) {
	if strings.TrimSpace(newTokenHash) == "" {
		return model.TokenInfo{}, errors.New("store: token hash is required")
	}
	if usesLeft <= 0 {
		usesLeft = 1
	}
	if expiresAt.IsZero() {
		expiresAt = time.Now().Add(24 * time.Hour)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.TokenInfo{}, fmt.Errorf("begin rotate token: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	old, err := scanToken(tx.QueryRowContext(ctx,
		`SELECT `+tokenColumns+` FROM tokens WHERE id = ?`, oldID))
	if err != nil {
		return model.TokenInfo{}, notFound("token "+oldID, err)
	}
	if old.Revoked {
		return model.TokenInfo{}, ErrTokenRevoked
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`UPDATE tokens SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?`,
		formatTime(now), oldID,
	); err != nil {
		return model.TokenInfo{}, fmt.Errorf("revoke old token: %w", err)
	}
	newTokenID, err := newID("tok")
	if err != nil {
		return model.TokenInfo{}, err
	}
	expiresAt = expiresAt.UTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO tokens(id, kind, token_hash, owner_name, uses_left, expires_at, revoked_at, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, NULL, ?)`,
		newTokenID, old.Kind, newTokenHash, old.Owner, usesLeft, formatTime(expiresAt), formatTime(now),
	); err != nil {
		return model.TokenInfo{}, fmt.Errorf("insert rotated token: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return model.TokenInfo{}, fmt.Errorf("commit rotate token: %w", err)
	}
	return model.TokenInfo{
		ID:        newTokenID,
		Kind:      old.Kind,
		Owner:     old.Owner,
		UsesLeft:  usesLeft,
		ExpiresAt: expiresAt,
		Revoked:   false,
		CreatedAt: now,
	}, nil
}

func (s *Store) RevokeToken(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin revoke token: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var found int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM tokens WHERE id = ?`, id).Scan(&found); err != nil {
		return notFound("token "+id, err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE tokens SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?`,
		formatTime(time.Now()), id,
	); err != nil {
		return fmt.Errorf("revoke token: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit revoke token: %w", err)
	}
	return nil
}
