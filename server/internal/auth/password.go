// Package auth implements password hashing, JWT access tokens, rotating opaque
// refresh tokens, login rate limiting and signed media (stream) tokens.
package auth

import (
	"crypto/subtle"
	"errors"
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

// BcryptCost is fixed by the contract (§2).
const BcryptCost = 12

// MinPasswordLength is enforced when creating accounts, including the admin
// bootstrap, so a deployment cannot end up with a one-character admin password.
const MinPasswordLength = 8

// ErrBadCredentials is the single error returned for every authentication
// failure: wrong password, unknown user, disabled account. Callers must not
// distinguish between them, or usernames become enumerable.
var ErrBadCredentials = errors.New("invalid username or password")

// HashPassword hashes a plaintext password with bcrypt at BcryptCost.
func HashPassword(plaintext string) (string, error) {
	if len(plaintext) < MinPasswordLength {
		return "", fmt.Errorf("password must be at least %d characters", MinPasswordLength)
	}
	h, err := bcrypt.GenerateFromPassword([]byte(plaintext), BcryptCost)
	if err != nil {
		return "", fmt.Errorf("hashing password: %w", err)
	}
	return string(h), nil
}

// dummyHash is a valid bcrypt hash at BcryptCost of an unguessable value. When
// no such user exists we verify against this instead of returning early, so the
// response time of "no such user" matches "wrong password".
//
// It is generated once at init rather than hard-coded, so it is never a known
// value that could be matched deliberately.
var dummyHash []byte

func init() {
	h, err := bcrypt.GenerateFromPassword(
		[]byte("mytunes-nonexistent-account-placeholder-do-not-use"), BcryptCost)
	if err != nil {
		panic("auth: cannot generate placeholder hash: " + err.Error())
	}
	dummyHash = h
}

// CheckPassword verifies a plaintext password against a stored hash.
//
// Pass an empty hash when the account does not exist: the comparison still runs
// against a placeholder of the same cost, so the work done — and therefore the
// time taken — does not reveal whether the username was real.
func CheckPassword(hash, plaintext string) error {
	candidate := []byte(hash)
	real := true
	if hash == "" {
		candidate = dummyHash
		real = false
	}

	err := bcrypt.CompareHashAndPassword(candidate, []byte(plaintext))

	// subtle.ConstantTimeByteEqual keeps the branch below from being the thing
	// that distinguishes the two cases.
	ok := subtle.ConstantTimeEq(int32(boolToInt(err == nil)), 1) == 1
	if ok && real {
		return nil
	}
	return ErrBadCredentials
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
