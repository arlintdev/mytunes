package auth

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/austinarlint/mytunes/server/internal/model"
)

// Issuer is the `iss` claim on every access token.
const Issuer = "mytunes"

// ErrInvalidToken covers every reason an access token was rejected.
var ErrInvalidToken = errors.New("invalid or expired access token")

// Claims is the access token payload.
type Claims struct {
	jwt.RegisteredClaims
	Username string `json:"usr"`
	IsAdmin  bool   `json:"adm"`
}

// Signer issues and verifies HS256 access tokens.
type Signer struct {
	secret []byte
	ttl    time.Duration
	// now is swappable in tests.
	now func() time.Time
}

// NewSigner builds a Signer. ttl is the access token lifetime (an hour by
// default; see MYTUNES_ACCESS_TOKEN_TTL and docs/API.md 10.11).
func NewSigner(secret []byte, ttl time.Duration) (*Signer, error) {
	if len(secret) == 0 {
		return nil, errors.New("auth: JWT secret is empty")
	}
	if ttl <= 0 {
		return nil, errors.New("auth: access token TTL must be positive")
	}
	return &Signer{secret: secret, ttl: ttl, now: time.Now}, nil
}

// TTL is the access token lifetime, reported as `expires_in`.
func (s *Signer) TTL() time.Duration { return s.ttl }

// Issue mints an access token for a user.
func (s *Signer) Issue(u model.User) (string, time.Time, error) {
	now := s.now()
	exp := now.Add(s.ttl)
	claims := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   strconv.FormatInt(u.ID, 10),
			Issuer:    Issuer,
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now.Add(-30 * time.Second)),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
		Username: u.Username,
		IsAdmin:  u.IsAdmin,
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString(s.secret)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("signing access token: %w", err)
	}
	return signed, exp, nil
}

// Parse verifies an access token and returns the user it identifies.
//
// The signing method is pinned to HS256: without that, a token with
// `"alg":"none"` would be accepted.
func (s *Signer) Parse(token string) (model.User, error) {
	var claims Claims
	parsed, err := jwt.ParseWithClaims(token, &claims,
		func(*jwt.Token) (any, error) { return s.secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(Issuer),
		jwt.WithTimeFunc(s.now),
	)
	if err != nil || !parsed.Valid {
		return model.User{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	id, err := strconv.ParseInt(claims.Subject, 10, 64)
	if err != nil || id <= 0 {
		return model.User{}, fmt.Errorf("%w: bad subject %q", ErrInvalidToken, claims.Subject)
	}
	return model.User{
		ID:       id,
		Username: claims.Username,
		IsAdmin:  claims.IsAdmin,
	}, nil
}
