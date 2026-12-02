package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Storage for myTunes as an OAuth authorization server for /mcp. See
// docs/API.md §16 and httpapi/mcpauth.go for the flow.

// OAuthClient is a dynamically registered MCP client.
type OAuthClient struct {
	ClientID     string
	Name         string
	RedirectURIs []string
	CreatedAt    time.Time
}

// unusedClientTTL is how long a registered client that never completed a
// sign-in is kept. Registration is unauthenticated, so without this anyone
// could fill the table; a client that is used is kept indefinitely.
const unusedClientTTL = 24 * time.Hour

// RegisterOAuthClient stores a new client, and sweeps clients that registered
// and then never signed anyone in.
func (s *Store) RegisterOAuthClient(ctx context.Context, c OAuthClient) error {
	uris, err := json.Marshal(c.RedirectURIs)
	if err != nil {
		return err
	}
	now := time.Now()
	if _, err := s.db.ExecContext(ctx, `
		DELETE FROM oauth_clients
		 WHERE last_used_at IS NULL AND created_at < ?
		   AND client_id NOT IN (SELECT client_id FROM oauth_grants)`,
		formatTime(now.Add(-unusedClientTTL))); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO oauth_clients (client_id, name, redirect_uris, created_at) VALUES (?, ?, ?, ?)`,
		c.ClientID, c.Name, string(uris), formatTime(now))
	return err
}

// OAuthClientByID loads a registered client.
func (s *Store) OAuthClientByID(ctx context.Context, id string) (*OAuthClient, error) {
	var c OAuthClient
	var uris, created string
	err := s.db.QueryRowContext(ctx,
		`SELECT client_id, name, redirect_uris, created_at FROM oauth_clients WHERE client_id = ?`, id).
		Scan(&c.ClientID, &c.Name, &uris, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(uris), &c.RedirectURIs); err != nil {
		return nil, fmt.Errorf("client %s has unreadable redirect URIs: %w", id, err)
	}
	c.CreatedAt = mustParseTime(created)
	return &c, nil
}

// OAuthCode is an issued authorization code, as the token endpoint checks it.
type OAuthCode struct {
	ClientID      string
	UserID        int64
	RedirectURI   string
	CodeChallenge string
}

// CreateOAuthCode stores a one-time authorization code.
func (s *Store) CreateOAuthCode(ctx context.Context, codeHash string, c OAuthCode, ttl time.Duration) error {
	now := time.Now()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM oauth_codes WHERE expires_at < ?`, formatTime(now)); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO oauth_codes (code_hash, client_id, user_id, redirect_uri, code_challenge, expires_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		codeHash, c.ClientID, c.UserID, c.RedirectURI, c.CodeChallenge, formatTime(now.Add(ttl)))
	return err
}

// TakeOAuthCode returns and deletes a code, so it works exactly once. Expired
// or unknown is ErrNotFound.
func (s *Store) TakeOAuthCode(ctx context.Context, codeHash string) (*OAuthCode, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var c OAuthCode
	var expires string
	err = tx.QueryRowContext(ctx, `
		SELECT client_id, user_id, redirect_uri, code_challenge, expires_at
		  FROM oauth_codes WHERE code_hash = ?`, codeHash).
		Scan(&c.ClientID, &c.UserID, &c.RedirectURI, &c.CodeChallenge, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM oauth_codes WHERE code_hash = ?`, codeHash); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if time.Now().After(mustParseTime(expires)) {
		return nil, ErrNotFound
	}
	return &c, nil
}

// OAuthTokenPair is what the token endpoint hands out, already hashed for
// storage by the caller.
type OAuthTokenPair struct {
	AccessHash     string
	AccessExpires  time.Time
	RefreshHash    string
	RefreshExpires time.Time
}

// GrantTokens records a sign-in for (user, client) — creating the grant, or
// reusing the one already there — and stores a fresh token pair under it.
// Returns the grant id.
func (s *Store) GrantTokens(ctx context.Context, userID int64, clientID, clientName string, p OAuthTokenPair) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	now := formatTime(time.Now())
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO oauth_grants (user_id, client_id, client_name, created_at, last_used_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (user_id, client_id) DO UPDATE SET
			client_name = excluded.client_name, last_used_at = excluded.last_used_at`,
		userID, clientID, clientName, now, now); err != nil {
		return 0, err
	}
	var grantID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM oauth_grants WHERE user_id = ? AND client_id = ?`, userID, clientID).
		Scan(&grantID); err != nil {
		return 0, err
	}
	if err := insertTokenPair(ctx, tx, grantID, p); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE oauth_clients SET last_used_at = ? WHERE client_id = ?`, now, clientID); err != nil {
		return 0, err
	}
	return grantID, tx.Commit()
}

func insertTokenPair(ctx context.Context, tx *sql.Tx, grantID int64, p OAuthTokenPair) error {
	// Expired tokens of this grant go as the new ones arrive, so a long-lived
	// connection does not accumulate a row per hour forever.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM oauth_tokens WHERE grant_id = ? AND expires_at < ?`,
		grantID, formatTime(time.Now())); err != nil {
		return err
	}
	for _, t := range []struct {
		hash, kind string
		exp        time.Time
	}{{p.AccessHash, "access", p.AccessExpires}, {p.RefreshHash, "refresh", p.RefreshExpires}} {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO oauth_tokens (token_hash, grant_id, kind, expires_at) VALUES (?, ?, ?, ?)`,
			t.hash, grantID, t.kind, formatTime(t.exp)); err != nil {
			return err
		}
	}
	return nil
}

// OAuthAccess is what a valid access token resolves to.
type OAuthAccess struct {
	GrantID   int64
	UserID    int64
	ClientID  string
	ExpiresAt time.Time
}

// LookupOAuthAccess resolves an access token. Unknown, expired, or a refresh
// token presented as an access token are all ErrNotFound.
func (s *Store) LookupOAuthAccess(ctx context.Context, tokenHash string) (*OAuthAccess, error) {
	var a OAuthAccess
	var expires string
	err := s.db.QueryRowContext(ctx, `
		SELECT g.id, g.user_id, g.client_id, t.expires_at
		  FROM oauth_tokens t JOIN oauth_grants g ON g.id = t.grant_id
		 WHERE t.token_hash = ? AND t.kind = 'access'`, tokenHash).
		Scan(&a.GrantID, &a.UserID, &a.ClientID, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.ExpiresAt = mustParseTime(expires)
	if time.Now().After(a.ExpiresAt) {
		return nil, ErrNotFound
	}
	return &a, nil
}

// TouchGrant records that a grant was used, at most once a minute — this runs
// on every MCP request and does not need finer resolution than "Last used".
func (s *Store) TouchGrant(ctx context.Context, grantID int64) error {
	now := time.Now()
	_, err := s.db.ExecContext(ctx, `
		UPDATE oauth_grants SET last_used_at = ?
		 WHERE id = ? AND (last_used_at IS NULL OR last_used_at < ?)`,
		formatTime(now), grantID, formatTime(now.Add(-time.Minute)))
	return err
}

// RotateOAuthRefresh spends a refresh token and stores a new pair under the
// same grant. The old refresh token works exactly once; the client presenting
// it must match the client it was issued to.
func (s *Store) RotateOAuthRefresh(ctx context.Context, oldHash, clientID string, p OAuthTokenPair) (*OAuthAccess, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var a OAuthAccess
	var expires string
	err = tx.QueryRowContext(ctx, `
		SELECT g.id, g.user_id, g.client_id, t.expires_at
		  FROM oauth_tokens t JOIN oauth_grants g ON g.id = t.grant_id
		 WHERE t.token_hash = ? AND t.kind = 'refresh'`, oldHash).
		Scan(&a.GrantID, &a.UserID, &a.ClientID, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if a.ClientID != clientID || time.Now().After(mustParseTime(expires)) {
		return nil, ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM oauth_tokens WHERE token_hash = ?`, oldHash); err != nil {
		return nil, err
	}
	if err := insertTokenPair(ctx, tx, a.GrantID, p); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE oauth_grants SET last_used_at = ? WHERE id = ?`, formatTime(time.Now()), a.GrantID); err != nil {
		return nil, err
	}
	a.ExpiresAt = p.AccessExpires
	return &a, tx.Commit()
}

// RevokeOAuthToken deletes one token, for RFC 7009 revocation. Revoking a
// token that does not exist is not an error: the spec says to answer 200
// either way, so a client cannot use revocation to probe for valid tokens.
func (s *Store) RevokeOAuthToken(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM oauth_tokens WHERE token_hash = ?`, tokenHash)
	return err
}

// ConnectedAgent is a grant as the person who made it sees it.
type ConnectedAgent struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// ConnectedAgents lists a user's grants, most recently used first.
func (s *Store) ConnectedAgents(ctx context.Context, userID int64) ([]ConnectedAgent, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, client_name, created_at, last_used_at
		  FROM oauth_grants WHERE user_id = ?
		 ORDER BY COALESCE(last_used_at, created_at) DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []ConnectedAgent{}
	for rows.Next() {
		var a ConnectedAgent
		var created string
		var last sql.NullString
		if err := rows.Scan(&a.ID, &a.Name, &created, &last); err != nil {
			return nil, err
		}
		a.CreatedAt = mustParseTime(created)
		if last.Valid {
			t := mustParseTime(last.String)
			a.LastUsedAt = &t
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// RevokeGrant disconnects an agent: the grant and every token under it go at
// once, by cascade. Scoped to the user, so nobody can revoke someone else's.
func (s *Store) RevokeGrant(ctx context.Context, userID, grantID int64) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM oauth_grants WHERE id = ? AND user_id = ?`, grantID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
