package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// RefreshTokenBytes is the entropy of an opaque refresh token (§2).
const RefreshTokenBytes = 32

// NewRefreshToken returns a fresh opaque refresh token and the hash to store.
//
// Only the hash is persisted: a database dump does not yield usable tokens. The
// hash is a bare SHA-256 rather than bcrypt because the input is 256 bits of
// randomness, so there is nothing to brute-force, and refresh happens often
// enough that a deliberately slow hash would be a real cost.
func NewRefreshToken() (token, hash string, err error) {
	buf := make([]byte, RefreshTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generating refresh token: %w", err)
	}
	token = hex.EncodeToString(buf)
	return token, HashRefreshToken(token), nil
}

// HashRefreshToken hashes a presented refresh token for lookup.
func HashRefreshToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
