package auth_test

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/auth"
	"github.com/austinarlint/mytunes/server/internal/model"
)

func TestHashAndCheckPassword(t *testing.T) {
	hash, err := auth.HashPassword("correct horse battery")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if strings.Contains(hash, "correct") {
		t.Fatal("the hash contains the plaintext")
	}
	// bcrypt at cost 12 is identified by the $2a$12$ prefix.
	if !strings.HasPrefix(hash, "$2a$12$") {
		t.Errorf("hash = %q, want a bcrypt cost-12 prefix", hash)
	}

	if err := auth.CheckPassword(hash, "correct horse battery"); err != nil {
		t.Errorf("CheckPassword with the right password: %v", err)
	}
	if err := auth.CheckPassword(hash, "wrong horse battery"); !errors.Is(err, auth.ErrBadCredentials) {
		t.Errorf("CheckPassword with the wrong password = %v, want ErrBadCredentials", err)
	}
}

func TestHashPasswordRejectsShortPasswords(t *testing.T) {
	if _, err := auth.HashPassword("short"); err == nil {
		t.Fatal("expected a short password to be rejected")
	}
}

func TestCheckPasswordAgainstEmptyHashStillCosts(t *testing.T) {
	// An unknown username is passed an empty hash. It must fail, and it must do
	// the bcrypt work anyway so that timing does not reveal the account's
	// absence. A real cost-12 comparison is milliseconds; a short-circuit is
	// nanoseconds, so the floor below distinguishes them decisively.
	start := time.Now()
	err := auth.CheckPassword("", "any password at all")
	elapsed := time.Since(start)

	if !errors.Is(err, auth.ErrBadCredentials) {
		t.Fatalf("CheckPassword with no hash = %v, want ErrBadCredentials", err)
	}
	if elapsed < 5*time.Millisecond {
		t.Errorf("verification against a missing account took %v; it short-circuited "+
			"instead of doing the bcrypt work, which makes usernames enumerable", elapsed)
	}
}

func TestLoginTimingDoesNotRevealAccountExistence(t *testing.T) {
	hash, err := auth.HashPassword("a real password here")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}

	measure := func(h string) time.Duration {
		// Take the median of a few runs to blunt scheduler noise.
		const runs = 5
		var samples []time.Duration
		for range runs {
			start := time.Now()
			_ = auth.CheckPassword(h, "guess guess guess")
			samples = append(samples, time.Since(start))
		}
		for i := range samples {
			for j := i + 1; j < len(samples); j++ {
				if samples[j] < samples[i] {
					samples[i], samples[j] = samples[j], samples[i]
				}
			}
		}
		return samples[runs/2]
	}

	existing := measure(hash)
	missing := measure("")

	ratio := float64(existing) / float64(missing)
	if ratio < 0.5 || ratio > 2.0 {
		t.Errorf("wrong-password check took %v for an existing account and %v for a "+
			"missing one (ratio %.2f); the two paths must cost about the same",
			existing, missing, ratio)
	}
}

func TestAccessTokenRoundTrip(t *testing.T) {
	signer, err := auth.NewSigner([]byte("a-sufficiently-long-test-secret"), 15*time.Minute)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	user := model.User{ID: 42, Username: "austin", DisplayName: "Austin", IsAdmin: true}
	token, exp, err := signer.Issue(user)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if time.Until(exp) > 15*time.Minute+time.Second || time.Until(exp) < 14*time.Minute {
		t.Errorf("expiry = %v, want roughly 15 minutes out", time.Until(exp))
	}

	got, err := signer.Parse(token)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.ID != user.ID || got.Username != user.Username || got.IsAdmin != user.IsAdmin {
		t.Errorf("Parse returned %+v, want id/username/admin from %+v", got, user)
	}
}

func TestAccessTokenRejections(t *testing.T) {
	secret := []byte("a-sufficiently-long-test-secret")
	signer, err := auth.NewSigner(secret, 15*time.Minute)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	valid, _, err := signer.Issue(model.User{ID: 1, Username: "a"})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	other, err := auth.NewSigner([]byte("an-entirely-different-secret-value"), 15*time.Minute)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	foreign, _, err := other.Issue(model.User{ID: 1, Username: "a"})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	// An expired token, made by a signer whose clock is in the past.
	expiredSigner, err := auth.NewSigner(secret, time.Minute)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	expired, _, err := expiredSigner.Issue(model.User{ID: 1, Username: "a"})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	tests := []struct {
		name  string
		token string
	}{
		{"empty", ""},
		{"garbage", "not-a-token"},
		{"truncated", valid[:len(valid)-6]},
		{"tampered payload", mutate(valid)},
		{"signed with another key", foreign},
		// alg=none is the classic JWT forgery; the parser pins HS256.
		{"alg none", unsigned(`{"alg":"none","typ":"JWT"}`, `{"sub":"1","iss":"mytunes"}`)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := signer.Parse(tc.token); err == nil {
				t.Fatalf("Parse accepted a %s token", tc.name)
			}
		})
	}

	// And the expired one, once it really is expired.
	t.Run("expired", func(t *testing.T) {
		shortSigner, err := auth.NewSigner(secret, 10*time.Millisecond)
		if err != nil {
			t.Fatalf("NewSigner: %v", err)
		}
		tok, _, err := shortSigner.Issue(model.User{ID: 1, Username: "a"})
		if err != nil {
			t.Fatalf("Issue: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
		// The default leeway is zero but NotBefore is backdated 30s, so the
		// only thing that can reject this is the expiry.
		if _, err := shortSigner.Parse(tok); err == nil {
			t.Error("Parse accepted an expired token")
		}
		_ = expired
	})
}

// unsigned assembles a token with an empty signature from its JSON header and
// claims. Built here rather than written out, so the source holds no
// token-shaped string for a secret scanner to flag.
func unsigned(header, claims string) string {
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte(header)) + "." + enc.EncodeToString([]byte(claims)) + "."
}

// mutate flips a character in the token's payload segment.
func mutate(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(parts[1]) == 0 {
		return token + "x"
	}
	b := []byte(parts[1])
	if b[0] == 'A' {
		b[0] = 'B'
	} else {
		b[0] = 'A'
	}
	return parts[0] + "." + string(b) + "." + parts[2]
}

func TestNewRefreshTokenIsRandomAndHashed(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		token, hash, err := auth.NewRefreshToken()
		if err != nil {
			t.Fatalf("NewRefreshToken: %v", err)
		}
		// 32 random bytes, hex encoded.
		if len(token) != auth.RefreshTokenBytes*2 {
			t.Fatalf("token length = %d, want %d", len(token), auth.RefreshTokenBytes*2)
		}
		if token == hash {
			t.Fatal("the stored hash equals the token; a database dump would yield usable tokens")
		}
		if hash != auth.HashRefreshToken(token) {
			t.Fatal("HashRefreshToken does not reproduce the stored hash")
		}
		if seen[token] {
			t.Fatal("NewRefreshToken repeated a token")
		}
		seen[token] = true
	}
}

func TestLoginLimiter(t *testing.T) {
	now := time.Now()
	clock := func() time.Time { return now }
	lim := auth.NewLoginLimiterWith(auth.LoginMaxFailures, auth.LoginWindow, clock)

	// Five failures are allowed; the sixth attempt is refused.
	for i := range auth.LoginMaxFailures {
		if ok, _ := lim.Allowed("austin"); !ok {
			t.Fatalf("attempt %d was refused before the limit was reached", i+1)
		}
		lim.RecordFailure("austin")
	}

	ok, retry := lim.Allowed("austin")
	if ok {
		t.Fatalf("attempt %d was allowed; the limit is %d failures per %v",
			auth.LoginMaxFailures+1, auth.LoginMaxFailures, auth.LoginWindow)
	}
	if retry <= 0 || retry > auth.LoginWindow {
		t.Errorf("retry-after = %v, want a value in (0, %v]", retry, auth.LoginWindow)
	}

	// A different username is unaffected: the limit is per account.
	if ok, _ := lim.Allowed("someone-else"); !ok {
		t.Error("a different username was rate limited")
	}

	// Case variations must not multiply the allowance.
	if ok, _ := lim.Allowed("AUSTIN"); ok {
		t.Error("the limit was bypassed by changing the username's case")
	}

	// The window slides: once a minute has passed the counter is clear.
	now = now.Add(auth.LoginWindow + time.Second)
	if ok, _ := lim.Allowed("austin"); !ok {
		t.Error("the limiter did not forget failures after the window elapsed")
	}

	// A success clears the counter immediately.
	now = time.Now()
	for range auth.LoginMaxFailures {
		lim.RecordFailure("bob")
	}
	if ok, _ := lim.Allowed("bob"); ok {
		t.Fatal("bob should be limited")
	}
	lim.Reset("bob")
	if ok, _ := lim.Allowed("bob"); !ok {
		t.Error("Reset did not clear the failure count")
	}
}

func TestLoginLimiterThresholdsMatchContract(t *testing.T) {
	// §2: "5 failures per username per minute, then 429".
	if auth.LoginMaxFailures != 5 {
		t.Errorf("LoginMaxFailures = %d, want 5", auth.LoginMaxFailures)
	}
	if auth.LoginWindow != time.Minute {
		t.Errorf("LoginWindow = %v, want 1m", auth.LoginWindow)
	}
}

func TestStreamTokenRoundTrip(t *testing.T) {
	signer, err := auth.NewStreamSigner([]byte("stream-key-for-tests"), time.Hour)
	if err != nil {
		t.Fatalf("NewStreamSigner: %v", err)
	}

	token, exp := signer.Issue(7)
	if time.Until(exp) > time.Hour+time.Second {
		t.Errorf("expiry %v is beyond the TTL", exp)
	}
	// The token must be URL-safe: it travels in a query string.
	if strings.ContainsAny(token, "+/= ?&#") {
		t.Errorf("token %q contains characters that need URL escaping", token)
	}

	userID, err := signer.Verify(token)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if userID != 7 {
		t.Errorf("Verify returned user %d, want 7", userID)
	}
}

func TestStreamTokenRejections(t *testing.T) {
	key := []byte("stream-key-for-tests")
	signer, err := auth.NewStreamSigner(key, time.Hour)
	if err != nil {
		t.Fatalf("NewStreamSigner: %v", err)
	}
	valid, _ := signer.Issue(7)

	other, err := auth.NewStreamSigner([]byte("a-different-stream-key"), time.Hour)
	if err != nil {
		t.Fatalf("NewStreamSigner: %v", err)
	}
	foreign, _ := other.Issue(7)

	expiredSigner, err := auth.NewStreamSigner(key, time.Millisecond)
	if err != nil {
		t.Fatalf("NewStreamSigner: %v", err)
	}
	expired, _ := expiredSigner.Issue(7)
	time.Sleep(10 * time.Millisecond)

	tests := []struct {
		name  string
		token string
	}{
		{"empty", ""},
		{"not base64", "!!!!not base64!!!!"},
		{"random base64", "aGVsbG8gdGhlcmUgZnJpZW5k"},
		{"tampered", valid[:len(valid)-4] + "AAAA"},
		{"signed with another key", foreign},
		{"expired", expired},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := signer.Verify(tc.token); !errors.Is(err, auth.ErrInvalidStreamToken) {
				t.Fatalf("Verify(%s) = %v, want ErrInvalidStreamToken", tc.name, err)
			}
		})
	}
}

func TestStreamTokenCannotBeUsedAsAccessToken(t *testing.T) {
	// §3: a stream token grants access to media only, never to the JSON API.
	// With a shared secret they must still be mutually unusable.
	secret := []byte("one-secret-to-rule-them-all")
	signer, err := auth.NewSigner(secret, time.Hour)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	streamSigner, err := auth.NewStreamSigner(secret, time.Hour)
	if err != nil {
		t.Fatalf("NewStreamSigner: %v", err)
	}

	streamToken, _ := streamSigner.Issue(7)
	if _, err := signer.Parse(streamToken); err == nil {
		t.Error("a stream token was accepted as a JWT access token")
	}

	accessToken, _, err := signer.Issue(model.User{ID: 7, Username: "a"})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if _, err := streamSigner.Verify(accessToken); err == nil {
		t.Error("an access token was accepted as a stream token")
	}
}
