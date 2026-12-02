package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
)

// UserRecord is a user row including the password hash, which never leaves the
// auth path.
type UserRecord struct {
	model.User
	PasswordHash string
	CreatedAt    time.Time
}

// CountUsers returns the number of accounts, used by the admin bootstrap.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// CreateUser inserts a user and returns it. The caller supplies an already
// hashed password.
func (s *Store) CreateUser(ctx context.Context, username, passwordHash, displayName string, isAdmin bool) (*model.User, error) {
	if displayName == "" {
		displayName = username
	}
	now := formatTime(time.Now())
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users (username, password_hash, display_name, is_admin, created_at)
		 VALUES (?, ?, ?, ?, ?)`,
		username, passwordHash, displayName, isAdmin, now)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, fmt.Errorf("username %q is taken: %w", username, ErrConflict)
		}
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return &model.User{ID: id, Username: username, DisplayName: displayName, IsAdmin: isAdmin}, nil
}

// SetPasswordHash replaces a user's password and revokes every refresh token
// they hold, so a password change cannot leave an old session alive. Both
// happen in one transaction: a new password with the old sessions still valid
// would be worse than not changing it at all.
//
// The caller supplies an already hashed password, as with CreateUser.
func (s *Store) SetPasswordHash(ctx context.Context, userID int64, passwordHash string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`UPDATE users SET password_hash = ? WHERE id = ?`, passwordHash, userID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("user %d: %w", userID, ErrNotFound)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE refresh_tokens SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`,
		formatTime(time.Now()), userID); err != nil {
		return err
	}
	return tx.Commit()
}

// UserByUsername looks a user up for login. Comparison is case-insensitive.
func (s *Store) UserByUsername(ctx context.Context, username string) (*UserRecord, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, username, password_hash, display_name, is_admin, created_at
		   FROM users WHERE username = ? COLLATE NOCASE`, username)
	return scanUserRecord(row)
}

// UserByID loads a user by id.
func (s *Store) UserByID(ctx context.Context, id int64) (*UserRecord, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, username, password_hash, display_name, is_admin, created_at
		   FROM users WHERE id = ?`, id)
	return scanUserRecord(row)
}

func scanUserRecord(row *sql.Row) (*UserRecord, error) {
	var u UserRecord
	var created string
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.DisplayName, &u.IsAdmin, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.CreatedAt = mustParseTime(created)
	return &u, nil
}

// --- refresh tokens ---------------------------------------------------------

// StoreRefreshToken records a hashed refresh token for a user.
func (s *Store) StoreRefreshToken(ctx context.Context, userID int64, tokenHash string, expiresAt time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO refresh_tokens (user_id, token_hash, expires_at, created_at)
		 VALUES (?, ?, ?, ?)`,
		userID, tokenHash, formatTime(expiresAt), formatTime(time.Now()))
	return err
}

// RefreshToken is a stored refresh token.
type RefreshToken struct {
	ID        int64
	UserID    int64
	ExpiresAt time.Time
	Revoked   bool
}

// ConsumeRefreshToken atomically validates and revokes a refresh token,
// returning the row it matched. Rotation is the whole point: a token presented
// twice fails the second time, which is how replay is detected.
//
// It returns ErrNotFound when the token is unknown, already used, or expired —
// all indistinguishable to the client on purpose.
func (s *Store) ConsumeRefreshToken(ctx context.Context, tokenHash string) (*RefreshToken, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var rt RefreshToken
	var expires string
	var revoked sql.NullString
	err = tx.QueryRowContext(ctx,
		`SELECT id, user_id, expires_at, revoked_at FROM refresh_tokens WHERE token_hash = ?`,
		tokenHash).Scan(&rt.ID, &rt.UserID, &expires, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rt.ExpiresAt = mustParseTime(expires)
	rt.Revoked = revoked.Valid

	if rt.Revoked {
		// Presenting an already-rotated token means either a replay or a
		// stolen token. Revoke the whole family: the legitimate client will
		// simply log in again.
		if _, err := tx.ExecContext(ctx,
			`UPDATE refresh_tokens SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`,
			formatTime(time.Now()), rt.UserID); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return nil, ErrNotFound
	}
	if !rt.ExpiresAt.IsZero() && time.Now().After(rt.ExpiresAt) {
		return nil, ErrNotFound
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE refresh_tokens SET revoked_at = ? WHERE id = ?`,
		formatTime(time.Now()), rt.ID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &rt, nil
}

// RevokeRefreshToken marks a token revoked. It is idempotent and reports no
// error for an unknown token, so logout never leaks whether a token was valid.
func (s *Store) RevokeRefreshToken(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE refresh_tokens SET revoked_at = ? WHERE token_hash = ? AND revoked_at IS NULL`,
		formatTime(time.Now()), tokenHash)
	return err
}

// PurgeExpiredRefreshTokens deletes rows that expired or were revoked long
// enough ago to be of no forensic interest.
func (s *Store) PurgeExpiredRefreshTokens(ctx context.Context, revokedBefore time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM refresh_tokens
		  WHERE expires_at < ? OR (revoked_at IS NOT NULL AND revoked_at < ?)`,
		formatTime(time.Now()), formatTime(revokedBefore))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
