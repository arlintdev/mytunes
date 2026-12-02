package main

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/auth"
	"github.com/austinarlint/mytunes/server/internal/config"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// bootstrapAdmin is declarative: MYTUNES_ADMIN_USER / MYTUNES_ADMIN_PASSWORD
// describe what the admin account should be, and every boot reconciles the
// database against them. These tests pin that behaviour, including the two
// properties that matter most in operation — it is idempotent, and a password
// change kills existing sessions.

func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func adminCfg(user, pass string) *config.Config {
	return &config.Config{AdminUser: user, AdminPassword: pass}
}

// An expiry comfortably beyond the test run, so a token is only ever invalid
// because something revoked it rather than because the clock caught up.
func timeFarFuture() time.Time {
	return time.Now().Add(24 * time.Hour)
}

func TestBootstrapAdminCreatesAccountWhenMissing(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)

	if err := bootstrapAdmin(ctx, st, adminCfg("austin", "correct-horse-24"), quietLogger()); err != nil {
		t.Fatalf("bootstrapAdmin: %v", err)
	}

	rec, err := st.UserByUsername(ctx, "austin")
	if err != nil {
		t.Fatalf("UserByUsername: %v", err)
	}
	if !rec.IsAdmin {
		t.Error("account was created without admin rights")
	}
	if err := auth.CheckPassword(rec.PasswordHash, "correct-horse-24"); err != nil {
		t.Errorf("password does not verify: %v", err)
	}
}

// The point of the change: the password can be corrected by editing the
// environment, without deleting the database.
func TestBootstrapAdminResetsChangedPassword(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)

	if err := bootstrapAdmin(ctx, st, adminCfg("austin", "first-password-24"), quietLogger()); err != nil {
		t.Fatalf("first bootstrapAdmin: %v", err)
	}
	if err := bootstrapAdmin(ctx, st, adminCfg("austin", "second-password-24"), quietLogger()); err != nil {
		t.Fatalf("second bootstrapAdmin: %v", err)
	}

	rec, err := st.UserByUsername(ctx, "austin")
	if err != nil {
		t.Fatalf("UserByUsername: %v", err)
	}
	if err := auth.CheckPassword(rec.PasswordHash, "second-password-24"); err != nil {
		t.Errorf("new password does not verify: %v", err)
	}
	if err := auth.CheckPassword(rec.PasswordHash, "first-password-24"); err == nil {
		t.Error("the old password still works after a reset")
	}

	if n, err := st.CountUsers(ctx); err != nil {
		t.Fatalf("CountUsers: %v", err)
	} else if n != 1 {
		t.Errorf("want 1 user after a password reset, got %d (a duplicate was created)", n)
	}
}

// Restarts are the common case and must not churn the hash or revoke sessions.
func TestBootstrapAdminIsIdempotent(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	cfg := adminCfg("austin", "steady-password-24")

	if err := bootstrapAdmin(ctx, st, cfg, quietLogger()); err != nil {
		t.Fatalf("first bootstrapAdmin: %v", err)
	}
	before, err := st.UserByUsername(ctx, "austin")
	if err != nil {
		t.Fatalf("UserByUsername: %v", err)
	}

	for i := 0; i < 3; i++ {
		if err := bootstrapAdmin(ctx, st, cfg, quietLogger()); err != nil {
			t.Fatalf("bootstrapAdmin rerun %d: %v", i, err)
		}
	}

	after, err := st.UserByUsername(ctx, "austin")
	if err != nil {
		t.Fatalf("UserByUsername: %v", err)
	}
	// bcrypt salts every hash, so an unchanged hash proves no rewrite happened.
	if before.PasswordHash != after.PasswordHash {
		t.Error("an unchanged password was re-hashed; restarts are not a no-op")
	}
}

// A password reset must not leave an old session usable.
func TestBootstrapAdminRevokesSessionsOnPasswordChange(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)

	if err := bootstrapAdmin(ctx, st, adminCfg("austin", "first-password-24"), quietLogger()); err != nil {
		t.Fatalf("bootstrapAdmin: %v", err)
	}
	rec, err := st.UserByUsername(ctx, "austin")
	if err != nil {
		t.Fatalf("UserByUsername: %v", err)
	}

	const tokenHash = "a-refresh-token-hash"
	if err := st.StoreRefreshToken(ctx, rec.ID, tokenHash, timeFarFuture()); err != nil {
		t.Fatalf("StoreRefreshToken: %v", err)
	}
	if _, err := rotate(ctx, st, tokenHash, "its-successor"); err != nil {
		t.Fatalf("sanity: the token should be usable before the reset: %v", err)
	}

	const tokenHash2 = "another-refresh-token-hash"
	if err := st.StoreRefreshToken(ctx, rec.ID, tokenHash2, timeFarFuture()); err != nil {
		t.Fatalf("StoreRefreshToken: %v", err)
	}
	if err := bootstrapAdmin(ctx, st, adminCfg("austin", "second-password-24"), quietLogger()); err != nil {
		t.Fatalf("bootstrapAdmin with a new password: %v", err)
	}
	if _, err := rotate(ctx, st, tokenHash2, "its-successor-too"); err == nil {
		t.Error("a refresh token issued before the password change is still usable")
	}
}

// rotate exchanges a refresh token with no grace window, which is the plain
// "is this token still usable?" question these tests are asking.
func rotate(ctx context.Context, st *store.Store, presented, successor string) (*store.RotateResult, error) {
	return st.RotateRefreshToken(ctx, store.Rotation{
		PresentedHash: presented,
		SuccessorHash: successor,
		ExpiresAt:     timeFarFuture(),
	})
}

// With the variables unset, an existing account is left completely alone.
func TestBootstrapAdminIgnoresUnsetEnvironment(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)

	if err := bootstrapAdmin(ctx, st, adminCfg("austin", "original-password-24"), quietLogger()); err != nil {
		t.Fatalf("bootstrapAdmin: %v", err)
	}
	before, err := st.UserByUsername(ctx, "austin")
	if err != nil {
		t.Fatalf("UserByUsername: %v", err)
	}

	if err := bootstrapAdmin(ctx, st, adminCfg("", ""), quietLogger()); err != nil {
		t.Fatalf("bootstrapAdmin with no admin env: %v", err)
	}

	after, err := st.UserByUsername(ctx, "austin")
	if err != nil {
		t.Fatalf("UserByUsername: %v", err)
	}
	if before.PasswordHash != after.PasswordHash {
		t.Error("the account was modified even though the admin variables were unset")
	}
}

// A password below the minimum must fail loudly at boot rather than silently
// leaving the old one in place.
func TestBootstrapAdminRejectsShortPassword(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)

	if err := bootstrapAdmin(ctx, st, adminCfg("austin", "short"), quietLogger()); err == nil {
		t.Fatal("want an error for a password under the minimum length, got nil")
	}
	if n, err := st.CountUsers(ctx); err != nil {
		t.Fatalf("CountUsers: %v", err)
	} else if n != 0 {
		t.Errorf("a rejected password still created %d user(s)", n)
	}
}
