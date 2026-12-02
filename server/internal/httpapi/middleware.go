package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/store"
)

type ctxKey int

const (
	ctxKeyUser ctxKey = iota
	ctxKeyRequestID
)

// userFrom returns the authenticated user attached by requireUser.
func userFrom(ctx context.Context) (model.User, bool) {
	u, ok := ctx.Value(ctxKeyUser).(model.User)
	return u, ok
}

// mustUser returns the authenticated user. Handlers behind requireUser can rely
// on it; it is a programming error to call it elsewhere.
func mustUser(r *http.Request) model.User {
	u, ok := userFrom(r.Context())
	if !ok {
		panic("httpapi: handler requires authentication but is not behind requireUser")
	}
	return u
}

// requireUser authenticates a Bearer access token.
func (s *Server) requireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearerToken(r)
		if !ok {
			apierr.Write(w, r, apierr.Unauthorized("an Authorization: Bearer <access_token> header is required"))
			return
		}
		user, err := s.Signer.Parse(token)
		if err != nil {
			apierr.Write(w, r, apierr.Unauthorized("invalid or expired access token"))
			return
		}
		s.serveAs(w, r, next, user)
	})
}

// requireMediaUser authenticates a signed stream token from the query string,
// falling back to a Bearer access token.
//
// The fallback is a convenience for anything that *can* send headers (curl, a
// web client); it does not weaken anything, since an access token is strictly
// more privileged than a stream token.
func (s *Server) requireMediaUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tok := r.URL.Query().Get("token"); tok != "" {
			userID, err := s.StreamSigner.Verify(tok)
			if err != nil {
				apierr.Write(w, r, apierr.Unauthorized("invalid or expired stream token"))
				return
			}
			rec, err := s.Store.UserByID(r.Context(), userID)
			if err != nil {
				// The token is well-formed but its user is gone.
				apierr.Write(w, r, apierr.Unauthorized("invalid or expired stream token"))
				return
			}
			s.serveAs(w, r, next, rec.User)
			return
		}

		if token, ok := bearerToken(r); ok {
			if user, err := s.Signer.Parse(token); err == nil {
				s.serveAs(w, r, next, user)
				return
			}
		}
		apierr.Write(w, r, apierr.Unauthorized("a stream token (?token=) or Bearer access token is required"))
	})
}

// serveAs runs a handler as an account, reloaded from the database.
//
// Every authenticated request reads the account fresh — the token says *who*,
// the database says *what they may do*. That is what makes an admin's changes
// immediate for the household: making an account a child, or deleting it,
// takes effect on its next request rather than when its access token next
// expires up to an hour later. A deleted account's tokens stop working at
// once. The cost is one primary-key lookup per request, which on SQLite is
// microseconds and well below anything a range request for audio notices.
func (s *Server) serveAs(w http.ResponseWriter, r *http.Request, next http.Handler, user model.User) {
	rec, err := s.Store.UserByID(r.Context(), user.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			apierr.Write(w, r, apierr.Unauthorized("this account no longer exists"))
			return
		}
		apierr.Write(w, r, apierr.Internal(err, "loading the account failed"))
		return
	}
	ctx := context.WithValue(r.Context(), ctxKeyUser, rec.User)
	next.ServeHTTP(w, r.WithContext(ctx))
}

// forbidChild rejects a child account with a plain explanation.
//
// Used on the handful of capabilities a child does not have — searching
// providers, requesting, deleting. Visibility of the library itself is not
// enforced here; that is in the store's queries, where it cannot be missed by
// a new endpoint. This is for *actions*.
func forbidChild(r *http.Request, what string) error {
	if u, ok := userFrom(r.Context()); ok && u.Role == model.RoleChild {
		return apierr.Forbidden("%s is not available on a child account", what)
	}
	return nil
}

// requireAdmin rejects non-admin users. It must sit behind requireUser.
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := userFrom(r.Context())
		if !ok {
			apierr.Write(w, r, apierr.Unauthorized("authentication is required"))
			return
		}
		// The admin flag is read fresh from the database rather than trusted
		// from the token, so revoking admin takes effect immediately instead of
		// at the next token refresh.
		rec, err := s.Store.UserByID(r.Context(), user.ID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				apierr.Write(w, r, apierr.Unauthorized("account no longer exists"))
				return
			}
			apierr.Write(w, r, apierr.Internal(err, "checking privileges failed"))
			return
		}
		if !rec.IsAdmin {
			apierr.Write(w, r, apierr.Forbidden("this endpoint requires an administrator"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if h == "" {
		return "", false
	}
	const prefix = "bearer "
	if len(h) < len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return "", false
	}
	tok := strings.TrimSpace(h[len(prefix):])
	return tok, tok != ""
}

// --- logging and panic recovery ---------------------------------------------

// statusRecorder captures the response status and size for the access log.
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer, which
// http.ServeContent needs for flushing large range responses.
func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := newRequestID()
		ctx := context.WithValue(r.Context(), ctxKeyRequestID, id)
		r = r.WithContext(ctx)

		rec := &statusRecorder{ResponseWriter: w}
		rec.Header().Set("X-Request-Id", id)

		start := time.Now()
		next.ServeHTTP(rec, r)
		dur := time.Since(start)

		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}

		attrs := []any{
			"request_id", id,
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"bytes", rec.bytes,
			"duration_ms", dur.Milliseconds(),
		}
		if rng := r.Header.Get("Range"); rng != "" {
			attrs = append(attrs, "range", rng)
		}
		if user, ok := userFrom(r.Context()); ok {
			attrs = append(attrs, "user_id", user.ID)
		}

		switch {
		case status >= 500:
			s.log.ErrorContext(r.Context(), "request", attrs...)
		case status >= 400:
			s.log.WarnContext(r.Context(), "request", attrs...)
		default:
			s.log.InfoContext(r.Context(), "request", attrs...)
		}
	})
}

func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				// http.ErrAbortHandler is the documented way for a handler to
				// drop a connection; it is not a bug.
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.log.ErrorContext(r.Context(), "panic serving request",
					"method", r.Method, "path", r.URL.Path,
					"panic", v, "stack", string(debug.Stack()))
				apierr.Write(w, r, apierr.Internal(errors.New("panic"), "internal server error"))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func newRequestID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "unknown"
	}
	return hex.EncodeToString(buf[:])
}
