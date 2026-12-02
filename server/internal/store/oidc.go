package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// OIDC sign-in state. See docs/API.md §15 for the flow.

// pendingLoginTTL bounds how long a user may sit on the identity provider's
// page. Ten minutes covers a password manager, a second factor and a slow
// phone; anything older is abandoned and its row is swept.
const pendingLoginTTL = 10 * time.Minute

// OIDCLogin is a sign-in between leaving for the identity provider and
// coming back.
type OIDCLogin struct {
	StateHash    string
	Provider     string
	Nonce        string
	IdPVerifier  string
	AppChallenge string
	AppRedirect  string
}

// CreateOIDCLogin records a sign-in that is about to leave for the provider,
// and sweeps any that were abandoned.
func (s *Store) CreateOIDCLogin(ctx context.Context, l OIDCLogin) error {
	now := time.Now()
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM oidc_logins WHERE created_at < ?`,
		formatTime(now.Add(-pendingLoginTTL))); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO oidc_logins (state_hash, provider, nonce, idp_verifier, app_challenge, app_redirect, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		l.StateHash, l.Provider, l.Nonce, l.IdPVerifier, l.AppChallenge, l.AppRedirect, formatTime(now))
	return err
}

// TakeOIDCLogin returns and deletes a pending sign-in, in one transaction, so
// a callback can be used exactly once. An expired one is ErrNotFound.
func (s *Store) TakeOIDCLogin(ctx context.Context, stateHash string) (*OIDCLogin, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var l OIDCLogin
	var created string
	err = tx.QueryRowContext(ctx, `
		SELECT state_hash, provider, nonce, idp_verifier, app_challenge, app_redirect, created_at
		  FROM oidc_logins WHERE state_hash = ?`, stateHash).Scan(
		&l.StateHash, &l.Provider, &l.Nonce, &l.IdPVerifier, &l.AppChallenge, &l.AppRedirect, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM oidc_logins WHERE state_hash = ?`, stateHash); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if time.Since(mustParseTime(created)) > pendingLoginTTL {
		return nil, ErrNotFound
	}
	return &l, nil
}

// CreateOIDCCode stores the one-time code the app will exchange for a session.
func (s *Store) CreateOIDCCode(ctx context.Context, codeHash string, userID int64, appChallenge string, ttl time.Duration) error {
	now := time.Now()
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM oidc_codes WHERE expires_at < ?`, formatTime(now)); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO oidc_codes (code_hash, user_id, app_challenge, expires_at) VALUES (?, ?, ?, ?)`,
		codeHash, userID, appChallenge, formatTime(now.Add(ttl)))
	return err
}

// TakeOIDCCode returns and deletes a one-time code. Expired or unknown is
// ErrNotFound — the caller does not need to know which, and neither does
// anyone guessing codes.
func (s *Store) TakeOIDCCode(ctx context.Context, codeHash string) (userID int64, appChallenge string, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = tx.Rollback() }()

	var expires string
	err = tx.QueryRowContext(ctx,
		`SELECT user_id, app_challenge, expires_at FROM oidc_codes WHERE code_hash = ?`, codeHash).
		Scan(&userID, &appChallenge, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", ErrNotFound
	}
	if err != nil {
		return 0, "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM oidc_codes WHERE code_hash = ?`, codeHash); err != nil {
		return 0, "", err
	}
	if err := tx.Commit(); err != nil {
		return 0, "", err
	}
	if time.Now().After(mustParseTime(expires)) {
		return 0, "", ErrNotFound
	}
	return userID, appChallenge, nil
}

// --- linked identities --------------------------------------------------------

// UserByIdentity finds the account an external identity is linked to.
func (s *Store) UserByIdentity(ctx context.Context, provider, subject string) (*UserRecord, error) {
	var userID int64
	err := s.db.QueryRowContext(ctx,
		`SELECT user_id FROM user_identities WHERE provider = ? AND subject = ?`,
		provider, subject).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE user_identities SET last_used_at = ? WHERE provider = ? AND subject = ?`,
		formatTime(time.Now()), provider, subject); err != nil {
		return nil, err
	}
	return s.UserByID(ctx, userID)
}

// LinkIdentity links an external identity to an account.
//
// One identity per provider per account: linking a second Google account to
// the same myTunes account replaces nothing and is refused, because "which of
// my two Google accounts is this" is a question better answered by unlinking
// first than by guessing.
func (s *Store) LinkIdentity(ctx context.Context, provider, subject string, userID int64, email string) error {
	var existing int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_identities WHERE user_id = ? AND provider = ?`,
		userID, provider).Scan(&existing); err != nil {
		return err
	}
	if existing > 0 {
		return fmt.Errorf("account %d already has a %s identity: %w", userID, provider, ErrConflict)
	}
	now := formatTime(time.Now())
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO user_identities (provider, subject, user_id, email, created_at, last_used_at)
		VALUES (?, ?, ?, ?, ?, ?)`, provider, subject, userID, email, now, now)
	if err != nil && isUniqueViolation(err) {
		return fmt.Errorf("that %s identity is linked to another account: %w", provider, ErrConflict)
	}
	return err
}

// UnlinkIdentity removes an account's identity for a provider.
func (s *Store) UnlinkIdentity(ctx context.Context, userID int64, provider string) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM user_identities WHERE user_id = ? AND provider = ?`, userID, provider)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
