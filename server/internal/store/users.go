package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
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
// hashed password. Kept for the bootstrap and for tests; new code that knows
// about roles uses CreateAccount.
func (s *Store) CreateUser(ctx context.Context, username, passwordHash, displayName string, isAdmin bool) (*model.User, error) {
	role := model.RoleMember
	if isAdmin {
		role = model.RoleAdmin
	}
	return s.CreateAccount(ctx, NewAccount{
		Username: username, PasswordHash: passwordHash, DisplayName: displayName, Role: role,
	})
}

// NewAccount is the input for creating an account.
type NewAccount struct {
	Username    string
	DisplayName string
	// PasswordHash may be empty, for an account that signs in only through
	// an OIDC provider. An empty hash can never match a password: the bcrypt
	// comparison rejects it before comparing anything.
	PasswordHash string
	Role         model.Role
	Email        string
}

// CreateAccount inserts an account with a role.
func (s *Store) CreateAccount(ctx context.Context, a NewAccount) (*model.User, error) {
	if !a.Role.Valid() {
		return nil, fmt.Errorf("role %q: %w", a.Role, ErrBadInput)
	}
	if a.DisplayName == "" {
		a.DisplayName = a.Username
	}
	a.Email = strings.TrimSpace(a.Email)
	now := formatTime(time.Now())
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users (username, password_hash, display_name, is_admin, is_child, email, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		a.Username, a.PasswordHash, a.DisplayName,
		a.Role == model.RoleAdmin, a.Role == model.RoleChild, a.Email, now)
	if err != nil {
		if isUniqueViolation(err) {
			if a.Email != "" && strings.Contains(err.Error(), "email") {
				return nil, fmt.Errorf("email %q is already on another account: %w", a.Email, ErrConflict)
			}
			return nil, fmt.Errorf("username %q is taken: %w", a.Username, ErrConflict)
		}
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return &model.User{
		ID: id, Username: a.Username, DisplayName: a.DisplayName,
		IsAdmin: a.Role == model.RoleAdmin, Role: a.Role, Email: a.Email,
	}, nil
}

// ErrLastAdmin refuses a change that would leave the server with no admin.
//
// A household server with no admin has nobody who can create an account,
// reset a password or share anything, and the only way back is editing the
// database by hand. Refusing is far cheaper than that.
var ErrLastAdmin = errors.New("store: this is the only admin account")

// AccountUpdate is a partial change to an account. Nil fields are untouched.
type AccountUpdate struct {
	DisplayName *string
	Role        *model.Role
	Email       *string
}

// UpdateAccount applies a partial change.
//
// A role change revokes every refresh token the account holds. Role is read
// fresh from the database on every request, so the change is already in
// force for the next call — but a demoted admin's existing sessions were
// issued to an admin, and ending them makes the demotion unambiguous rather
// than something the user discovers one 403 at a time.
func (s *Store) UpdateAccount(ctx context.Context, id int64, u AccountUpdate) (*model.User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var isAdmin, isChild bool
	if err := tx.QueryRowContext(ctx,
		`SELECT is_admin, is_child FROM users WHERE id = ?`, id).Scan(&isAdmin, &isChild); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	current := model.RoleFrom(isAdmin, isChild)

	if u.DisplayName != nil {
		name := strings.TrimSpace(*u.DisplayName)
		if name == "" {
			return nil, fmt.Errorf("display name cannot be empty: %w", ErrBadInput)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET display_name = ? WHERE id = ?`, name, id); err != nil {
			return nil, err
		}
	}
	if u.Email != nil {
		email := strings.TrimSpace(*u.Email)
		if _, err := tx.ExecContext(ctx, `UPDATE users SET email = ? WHERE id = ?`, email, id); err != nil {
			if isUniqueViolation(err) {
				return nil, fmt.Errorf("email %q is already on another account: %w", email, ErrConflict)
			}
			return nil, err
		}
	}
	if u.Role != nil && *u.Role != current {
		if !u.Role.Valid() {
			return nil, fmt.Errorf("role %q: %w", *u.Role, ErrBadInput)
		}
		if current == model.RoleAdmin {
			if err := assertAnotherAdmin(ctx, tx, id); err != nil {
				return nil, err
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE users SET is_admin = ?, is_child = ? WHERE id = ?`,
			*u.Role == model.RoleAdmin, *u.Role == model.RoleChild, id); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE refresh_tokens SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`,
			formatTime(time.Now()), id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	rec, err := s.UserByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return &rec.User, nil
}

// DeleteAccount removes an account and everything that is only theirs:
// playlists, favourites, history, requests, shares, devices, linked identities
// and sessions all go by foreign-key cascade. The library itself is untouched,
// because the library is not anyone's — music a deleted account requested
// stays for everyone else.
func (s *Store) DeleteAccount(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var isAdmin bool
	if err := tx.QueryRowContext(ctx, `SELECT is_admin FROM users WHERE id = ?`, id).Scan(&isAdmin); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if isAdmin {
		if err := assertAnotherAdmin(ctx, tx, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func assertAnotherAdmin(ctx context.Context, tx *sql.Tx, excluding int64) error {
	var n int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM users WHERE is_admin = 1 AND id <> ?`, excluding).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrLastAdmin
	}
	return nil
}

// AccountSummary is an account as the admin's account list shows it.
type AccountSummary struct {
	model.User
	CreatedAt   time.Time `json:"created_at"`
	HasPassword bool      `json:"has_password"`
	// Identities are the OIDC providers linked to the account, by name.
	Identities []string `json:"identities"`
	// Shares counts what has been shared with the account. For a child it is
	// the size of their whole library; for an adult, shared playlists only.
	Shares int `json:"shares"`
}

// ListAccounts returns every account, admins first and then by name.
func (s *Store) ListAccounts(ctx context.Context) ([]AccountSummary, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.username, u.display_name, u.is_admin, u.is_child, u.email,
		       u.created_at, u.password_hash <> '',
		       (SELECT COUNT(*) FROM shares sh WHERE sh.user_id = u.id),
		       COALESCE((SELECT GROUP_CONCAT(provider, ',') FROM user_identities ui WHERE ui.user_id = u.id), '')
		  FROM users u
		 ORDER BY u.is_admin DESC, u.display_name COLLATE NOCASE ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []AccountSummary{}
	for rows.Next() {
		var a AccountSummary
		var isChild bool
		var created, idents string
		if err := rows.Scan(&a.ID, &a.Username, &a.DisplayName, &a.IsAdmin, &isChild, &a.Email,
			&created, &a.HasPassword, &a.Shares, &idents); err != nil {
			return nil, err
		}
		a.Role = model.RoleFrom(a.IsAdmin, isChild)
		a.CreatedAt = mustParseTime(created)
		a.Identities = []string{}
		if idents != "" {
			a.Identities = strings.Split(idents, ",")
		}
		out = append(out, a)
	}
	return out, rows.Err()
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
		`SELECT id, username, password_hash, display_name, is_admin, is_child, email, created_at
		   FROM users WHERE username = ? COLLATE NOCASE`, username)
	return scanUserRecord(row)
}

// UserByID loads a user by id.
func (s *Store) UserByID(ctx context.Context, id int64) (*UserRecord, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, username, password_hash, display_name, is_admin, is_child, email, created_at
		   FROM users WHERE id = ?`, id)
	return scanUserRecord(row)
}

// UserByEmail finds the account an OIDC sign-in's verified email belongs to.
// Case-insensitive, and an empty email never matches anything.
func (s *Store) UserByEmail(ctx context.Context, email string) (*UserRecord, error) {
	email = strings.TrimSpace(email)
	if email == "" {
		return nil, ErrNotFound
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT id, username, password_hash, display_name, is_admin, is_child, email, created_at
		   FROM users WHERE email = ? COLLATE NOCASE AND email <> ''`, email)
	return scanUserRecord(row)
}

func scanUserRecord(row *sql.Row) (*UserRecord, error) {
	var u UserRecord
	var created string
	var isChild bool
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.DisplayName, &u.IsAdmin, &isChild,
		&u.Email, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.Role = model.RoleFrom(u.IsAdmin, isChild)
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

// ErrTokenReuse is returned when a presented refresh token had already been
// rotated and does not qualify for the grace window — a replay, or a stolen
// token. Every live token for that user has been revoked by the time it is
// returned.
//
// It is deliberately distinct from ErrNotFound so the HTTP layer can log the
// difference between "an old token turned up" and "a session was destroyed",
// which is the difference between noise and an incident. Both must look
// identical to the client.
var ErrTokenReuse = errors.New("refresh token reuse detected")

// Rotation is one exchange of a refresh token for its successor.
type Rotation struct {
	// PresentedHash is the hash of the token the client sent.
	PresentedHash string
	// SuccessorHash is the hash of the token to issue in its place. It is
	// generated by the caller before the transaction starts so that revoking
	// the old token and recording the new one are a single atomic step: a
	// window in which the old token is revoked but has no recorded successor
	// is precisely a window in which a concurrent refresh looks like an
	// attack.
	SuccessorHash string
	// ExpiresAt is the successor's expiry.
	ExpiresAt time.Time
	// Grace is how long after this token was rotated it may still be presented
	// without being treated as reuse. Zero disables the window.
	Grace time.Duration
}

// RotateResult is the outcome of a RotateRefreshToken call.
type RotateResult struct {
	UserID int64
	// PresentedID is the row id of the token the client sent.
	PresentedID int64
	// SuccessorID is the row id of the live successor: the row just inserted
	// when Replay is false, or the existing one when it is true.
	SuccessorID int64
	// Replay is true when the presented token had already been exchanged, but
	// for the token that is still live, within the grace window. No new token
	// was issued and nothing was revoked: the caller must answer with the
	// successor's session, which it has not seen before but its sibling
	// request has.
	Replay bool
}

// RotateRefreshToken exchanges a refresh token for its successor, atomically.
//
// Rotation is the whole point: a token presented twice does not get a second
// successor. What a second presentation *does* get is the question this method
// exists to answer carefully, because two very different things look the same
// from the server:
//
//   - A client whose concurrent requests all noticed an expired access token at
//     once and all refreshed with the same stored token. One of them rotates it
//     and the rest arrive moments later holding the token that was live when
//     they started. Treating that as theft logs a legitimate user out, and
//     because the iOS app fires its requests in parallel on resume it did so
//     every time the access token expired.
//   - An attacker replaying a token they captured. That must still revoke every
//     session for the user, which is the only response that actually helps.
//
// The distinction is structural, not a heuristic: the grace window applies only
// to the *immediate predecessor of the live token* — the row whose replaced_by
// points at a successor that has not itself been rotated — and only within
// rot.Grace of the moment it was rotated. Anything older in the chain, or
// anything outside the window, is reuse: ErrTokenReuse, after revoking the
// family. Nothing new is minted for a replay either; the caller replays the
// answer the first call already produced, so the window cannot be used to
// accumulate tokens.
//
// It returns ErrNotFound when the token is unknown or expired — indistinguishable
// to the client on purpose.
func (s *Store) RotateRefreshToken(ctx context.Context, rot Rotation) (*RotateResult, error) {
	if rot.PresentedHash == "" || rot.SuccessorHash == "" {
		return nil, fmt.Errorf("rotation needs both token hashes: %w", ErrBadInput)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var (
		id         int64
		userID     int64
		expiresStr string
		revoked    sql.NullString
		replacedBy sql.NullInt64
	)
	err = tx.QueryRowContext(ctx,
		`SELECT id, user_id, expires_at, revoked_at, replaced_by
		   FROM refresh_tokens WHERE token_hash = ?`,
		rot.PresentedHash).Scan(&id, &userID, &expiresStr, &revoked, &replacedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	now := time.Now()

	if revoked.Valid {
		successorID, ok, err := graceSuccessor(ctx, tx, replacedBy, revoked.String, rot.Grace, now)
		if err != nil {
			return nil, err
		}
		if ok {
			// A sibling of a request already served. Nothing is issued and
			// nothing is revoked; the transaction read only.
			if err := tx.Commit(); err != nil {
				return nil, err
			}
			return &RotateResult{
				UserID: userID, PresentedID: id, SuccessorID: successorID, Replay: true,
			}, nil
		}

		// Reuse. Revoke the whole family: the legitimate client logs in again,
		// and a thief holding any token in the chain gets nothing.
		if _, err := tx.ExecContext(ctx,
			`UPDATE refresh_tokens SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`,
			formatTime(now), userID); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return nil, ErrTokenReuse
	}

	if expires := mustParseTime(expiresStr); !expires.IsZero() && now.After(expires) {
		return nil, ErrNotFound
	}

	res, err := tx.ExecContext(ctx,
		`INSERT INTO refresh_tokens (user_id, token_hash, expires_at, created_at)
		 VALUES (?, ?, ?, ?)`,
		userID, rot.SuccessorHash, formatTime(rot.ExpiresAt), formatTime(now))
	if err != nil {
		return nil, err
	}
	successorID, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE refresh_tokens SET revoked_at = ?, replaced_by = ? WHERE id = ?`,
		formatTime(now), successorID, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &RotateResult{UserID: userID, PresentedID: id, SuccessorID: successorID}, nil
}

// graceSuccessor reports whether an already-rotated token still qualifies for
// the reuse grace window, and the id of the live successor if it does.
//
// Three things must all hold, and each one is load-bearing:
//
//   - The token has a recorded successor. A rotated token with no successor
//     predates this column, or was revoked by a logout or a password change
//     rather than exchanged, and is not a racing refresh.
//   - That successor is itself still live. This is what restricts the window to
//     the *immediate* predecessor: once the successor has been rotated in turn,
//     the presented token is two or more steps behind the live one, which no
//     concurrent burst from a single client can produce.
//   - The rotation happened within the window.
func graceSuccessor(
	ctx context.Context,
	tx *sql.Tx,
	replacedBy sql.NullInt64,
	revokedAt string,
	grace time.Duration,
	now time.Time,
) (successorID int64, ok bool, err error) {
	if grace <= 0 || !replacedBy.Valid {
		return 0, false, nil
	}

	rotatedAt, err := parseTime(revokedAt)
	if err != nil || rotatedAt.IsZero() {
		// An unreadable timestamp cannot be shown to be inside the window, so
		// it is not.
		return 0, false, nil //nolint:nilerr // fail closed, not loudly
	}
	if now.Sub(rotatedAt) > grace {
		return 0, false, nil
	}

	var successorRevoked sql.NullString
	err = tx.QueryRowContext(ctx,
		`SELECT revoked_at FROM refresh_tokens WHERE id = ?`, replacedBy.Int64).
		Scan(&successorRevoked)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if successorRevoked.Valid {
		return 0, false, nil
	}
	return replacedBy.Int64, true, nil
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
