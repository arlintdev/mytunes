package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrInvalidStreamToken covers a malformed, mis-signed or expired media token.
var ErrInvalidStreamToken = errors.New("invalid or expired stream token")

// StreamSigner mints and verifies the signed media tokens from §3.
//
// AVPlayer will not reliably attach an Authorization header, so audio and
// artwork URLs carry a token in the query string instead. A stream token is
// strictly weaker than an access token: it authorises reading audio and artwork
// and nothing else, and it is signed with a separate key so that a leaked media
// URL can never be turned into API access.
//
// Wire format (a single base64url blob, as the contract requires):
//
//	base64url_raw( "<user_id>|<expiry_unix>|<hex(HMAC_SHA256(key, "<user_id>|<expiry_unix>"))>" )
//
// The signed payload is exactly `user_id|expiry`; the hex MAC travels alongside
// it inside the same blob, because a signature with no payload could not be
// verified.
type StreamSigner struct {
	key []byte
	ttl time.Duration
	now func() time.Time
}

// NewStreamSigner builds a StreamSigner.
func NewStreamSigner(key []byte, ttl time.Duration) (*StreamSigner, error) {
	if len(key) == 0 {
		return nil, errors.New("auth: stream token key is empty")
	}
	if ttl <= 0 {
		return nil, errors.New("auth: stream token TTL must be positive")
	}
	return &StreamSigner{key: key, ttl: ttl, now: time.Now}, nil
}

// TTL is the stream token lifetime, reported as `expires_in`.
func (s *StreamSigner) TTL() time.Duration { return s.ttl }

// Issue mints a stream token for a user.
func (s *StreamSigner) Issue(userID int64) (string, time.Time) {
	exp := s.now().Add(s.ttl)
	payload := payloadFor(userID, exp.Unix())
	blob := payload + "|" + hex.EncodeToString(s.mac(payload))
	return base64.RawURLEncoding.EncodeToString([]byte(blob)), exp
}

// Verify checks a stream token and returns the user id it authorises.
func (s *StreamSigner) Verify(token string) (int64, error) {
	if token == "" {
		return 0, ErrInvalidStreamToken
	}
	// Accept padded base64url too: some HTTP clients re-encode query strings.
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "="))
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrInvalidStreamToken, err)
	}

	parts := strings.Split(string(raw), "|")
	if len(parts) != 3 {
		return 0, fmt.Errorf("%w: malformed payload", ErrInvalidStreamToken)
	}
	userID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || userID <= 0 {
		return 0, fmt.Errorf("%w: bad user id", ErrInvalidStreamToken)
	}
	expUnix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: bad expiry", ErrInvalidStreamToken)
	}
	gotMAC, err := hex.DecodeString(parts[2])
	if err != nil {
		return 0, fmt.Errorf("%w: bad signature encoding", ErrInvalidStreamToken)
	}

	// Verify the signature before trusting the expiry, and compare in constant
	// time so the MAC cannot be discovered a byte at a time.
	want := s.mac(payloadFor(userID, expUnix))
	if !hmac.Equal(gotMAC, want) {
		return 0, fmt.Errorf("%w: signature mismatch", ErrInvalidStreamToken)
	}
	if s.now().After(time.Unix(expUnix, 0)) {
		return 0, fmt.Errorf("%w: expired", ErrInvalidStreamToken)
	}
	return userID, nil
}

func payloadFor(userID, expUnix int64) string {
	return strconv.FormatInt(userID, 10) + "|" + strconv.FormatInt(expUnix, 10)
}

func (s *StreamSigner) mac(payload string) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(payload))
	return m.Sum(nil)
}
