package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/auth"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/store"
)

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// sessionResponse is the shared shape of POST /auth/login and /auth/refresh.
type sessionResponse struct {
	AccessToken  string     `json:"access_token"`
	RefreshToken string     `json:"refresh_token"`
	ExpiresIn    int        `json:"expires_in"`
	User         model.User `json:"user"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) error {
	var req loginRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		return apierr.BadRequest("username and password are required")
	}

	// Rate limit before touching the database, so a flood costs nothing.
	if ok, retry := s.Limiter.Allowed(req.Username); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
		return apierr.RateLimited("too many failed login attempts; try again in %ds",
			int(retry.Seconds())+1)
	}

	rec, err := s.Store.UserByUsername(r.Context(), req.Username)
	switch {
	case errors.Is(err, store.ErrNotFound):
		// Deliberately fall through to the password check with an empty hash:
		// CheckPassword then verifies against a placeholder of the same bcrypt
		// cost, so an unknown username takes as long as a wrong password.
		rec = &store.UserRecord{}
	case err != nil:
		return apierr.Internal(err, "looking up the account failed")
	}

	if err := auth.CheckPassword(rec.PasswordHash, req.Password); err != nil {
		s.Limiter.RecordFailure(req.Username)
		s.log.WarnContext(r.Context(), "failed login", "username", req.Username)
		return apierr.Unauthorized("invalid username or password")
	}

	s.Limiter.Reset(req.Username)
	s.log.InfoContext(r.Context(), "login", "user_id", rec.ID, "username", rec.Username)

	sess, hash, err := s.mintSession(rec.User)
	if err != nil {
		return err
	}
	if err := s.Store.StoreRefreshToken(r.Context(), rec.ID, hash,
		time.Now().Add(s.Config.RefreshTokenTTL)); err != nil {
		return apierr.Internal(err, "storing the refresh token failed")
	}
	return writeJSON(w, http.StatusOK, sess)
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

// handleRefresh exchanges a refresh token for a new session.
//
// The interesting case is a refresh token presented twice. The store decides
// which of the two it is — a rotation, a sibling of a refresh that has already
// been answered (see store.Rotation on why that is not an attack), or genuine
// reuse — and this handler's job is to answer a sibling with the *same* tokens
// the first call produced rather than a second session.
func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) error {
	var req refreshRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	if req.RefreshToken == "" {
		return apierr.BadRequest("refresh_token is required")
	}
	presented := auth.HashRefreshToken(req.RefreshToken)

	// The successor is generated before the store call so that revoking the
	// old token and recording the new one are one atomic step; a gap there is
	// exactly the window in which a concurrent refresh looks like a replay.
	refresh, successor, err := auth.NewRefreshToken()
	if err != nil {
		return apierr.Internal(err, "issuing the refresh token failed")
	}

	// Claimed before the rotation, not after: the database may hand the
	// rotation to a sibling request that arrived microseconds later, and that
	// sibling has to find a slot to wait on. Whichever of them the database
	// picks is the one that settles it.
	entry, created := s.refreshReplay.claim(presented, s.Config.RefreshGrace)
	if created {
		defer s.refreshReplay.settle(presented, entry, sessionResponse{}, false)
	}

	rot, err := s.Store.RotateRefreshToken(r.Context(), store.Rotation{
		PresentedHash: presented,
		SuccessorHash: successor,
		ExpiresAt:     time.Now().Add(s.Config.RefreshTokenTTL),
		Grace:         s.Config.RefreshGrace,
	})
	switch {
	case errors.Is(err, store.ErrTokenReuse):
		// Every session for this user has just been revoked. Loud, because it
		// is either a stolen token or a client that is still racing outside
		// the grace window, and both are worth knowing about.
		s.log.WarnContext(r.Context(), "refresh token reuse detected; revoked every "+
			"session for the account", "grace", s.Config.RefreshGrace.String())
		return apierr.Unauthorized("invalid or expired refresh token")
	case errors.Is(err, store.ErrNotFound):
		return apierr.Unauthorized("invalid or expired refresh token")
	case err != nil:
		return apierr.Internal(err, "validating the refresh token failed")
	}

	if rot.Replay {
		// Only wait when a sibling request in this process is the one holding
		// the answer. If this request created the slot itself there is nobody
		// to settle it — the rotation happened before a restart — and waiting
		// would hang until the client gave up.
		if !created {
			if sess, ok := s.refreshReplay.await(r.Context(), entry); ok {
				s.log.InfoContext(r.Context(), "concurrent refresh with the same token; "+
					"answered with the session the first one produced",
					"user_id", rot.UserID)
				return writeJSON(w, http.StatusOK, sess)
			}
		}
		// The chain is intact but this process no longer holds the plaintext
		// of the successor — it restarted inside the window. Nothing is
		// revoked: the client's newest token still works, so the session
		// survives a retry, which is the whole point of not revoking here.
		s.log.InfoContext(r.Context(), "a refresh token was rotated by a request this "+
			"process no longer remembers; the session was left intact",
			"user_id", rot.UserID)
		return apierr.Unauthorized("this refresh token has just been rotated; retry with the newest one")
	}

	rec, err := s.Store.UserByID(r.Context(), rot.UserID)
	if err != nil {
		return apierr.Unauthorized("invalid or expired refresh token")
	}

	sess, err := s.session(rec.User, refresh)
	if err != nil {
		return err
	}
	s.refreshReplay.settle(presented, entry, sess, true)

	return writeJSON(w, http.StatusOK, sess)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) error {
	var req refreshRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	if req.RefreshToken == "" {
		return apierr.BadRequest("refresh_token is required")
	}
	// Revocation is idempotent and never reports whether the token was real,
	// so logout cannot be used as a token oracle.
	if err := s.Store.RevokeRefreshToken(r.Context(), auth.HashRefreshToken(req.RefreshToken)); err != nil {
		return apierr.Internal(err, "revoking the refresh token failed")
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// mintSession generates a session along with the hash of the refresh token in
// it, which the caller must persist. It is the login path's half of what
// handleRefresh does by hand, because a rotation has to generate the refresh
// token before it touches the database.
func (s *Server) mintSession(user model.User) (sessionResponse, string, error) {
	refresh, hash, err := auth.NewRefreshToken()
	if err != nil {
		return sessionResponse{}, "", apierr.Internal(err, "issuing the refresh token failed")
	}
	sess, err := s.session(user, refresh)
	if err != nil {
		return sessionResponse{}, "", err
	}
	return sess, hash, nil
}

// session wraps an already-generated refresh token in a fresh access token.
func (s *Server) session(user model.User, refreshToken string) (sessionResponse, error) {
	access, _, err := s.Signer.Issue(user)
	if err != nil {
		return sessionResponse{}, apierr.Internal(err, "issuing the access token failed")
	}
	return sessionResponse{
		AccessToken:  access,
		RefreshToken: refreshToken,
		ExpiresIn:    int(s.Signer.TTL().Seconds()),
		User:         user,
	}, nil
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)
	// Read through to the database so display name or admin changes show up
	// without waiting for a token refresh.
	rec, err := s.Store.UserByID(r.Context(), user.ID)
	if err != nil {
		return storeError(err, "user %d", user.ID)
	}
	return writeJSON(w, http.StatusOK, rec.User)
}

type streamTokenResponse struct {
	Token     string `json:"token"`
	ExpiresIn int    `json:"expires_in"`
}

func (s *Server) handleStreamToken(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)
	token, _ := s.StreamSigner.Issue(user.ID)
	return writeJSON(w, http.StatusOK, streamTokenResponse{
		Token:     token,
		ExpiresIn: int(s.StreamSigner.TTL().Seconds()),
	})
}
