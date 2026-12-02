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
	return s.issueSession(w, r, rec.User, http.StatusOK)
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) error {
	var req refreshRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	if req.RefreshToken == "" {
		return apierr.BadRequest("refresh_token is required")
	}

	// ConsumeRefreshToken validates and revokes in one transaction: a token
	// presented twice fails the second time, which is what makes rotation
	// meaningful rather than decorative.
	rt, err := s.Store.ConsumeRefreshToken(r.Context(), auth.HashRefreshToken(req.RefreshToken))
	if errors.Is(err, store.ErrNotFound) {
		return apierr.Unauthorized("invalid or expired refresh token")
	}
	if err != nil {
		return apierr.Internal(err, "validating the refresh token failed")
	}

	rec, err := s.Store.UserByID(r.Context(), rt.UserID)
	if err != nil {
		return apierr.Unauthorized("invalid or expired refresh token")
	}

	return s.issueSession(w, r, rec.User, http.StatusOK)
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

// issueSession mints a fresh access token and a fresh refresh token.
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, user model.User, status int) error {
	access, _, err := s.Signer.Issue(user)
	if err != nil {
		return apierr.Internal(err, "issuing the access token failed")
	}

	refresh, hash, err := auth.NewRefreshToken()
	if err != nil {
		return apierr.Internal(err, "issuing the refresh token failed")
	}
	expires := time.Now().Add(s.Config.RefreshTokenTTL)
	if err := s.Store.StoreRefreshToken(r.Context(), user.ID, hash, expires); err != nil {
		return apierr.Internal(err, "storing the refresh token failed")
	}

	return writeJSON(w, status, sessionResponse{
		AccessToken:  access,
		RefreshToken: refresh,
		ExpiresIn:    int(s.Signer.TTL().Seconds()),
		User:         user,
	})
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
