package httpapi

import (
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/auth"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// Family accounts (docs/API.md §14): the admin creates accounts and decides
// what music each child account can see.
//
// Every route here is admin-only, and the admin check reads the database fresh
// on each request (requireAdmin), so demoting an admin ends their access to
// these at once.

// usernamePattern is deliberately plain: letters, digits, and . _ - — the
// characters a child can type on a phone keyboard without hunting for them,
// and nothing that needs escaping anywhere it is displayed.
var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{2,40}$`)

func (s *Server) handleListAccounts(w http.ResponseWriter, r *http.Request) error {
	accounts, err := s.Store.ListAccounts(r.Context())
	if err != nil {
		return apierr.Internal(err, "listing accounts failed")
	}
	return writeJSON(w, http.StatusOK, map[string]any{"accounts": accounts})
}

type createAccountBody struct {
	Username    string     `json:"username"`
	DisplayName string     `json:"display_name"`
	Password    string     `json:"password"`
	Role        model.Role `json:"role"`
	Email       string     `json:"email"`
}

func (s *Server) handleCreateAccount(w http.ResponseWriter, r *http.Request) error {
	var body createAccountBody
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	body.Username = strings.TrimSpace(body.Username)
	if !usernamePattern.MatchString(body.Username) {
		return apierr.BadRequest("username must be 2–40 letters, digits, dots, dashes or underscores")
	}
	if body.Role == "" {
		body.Role = model.RoleMember
	}
	if !body.Role.Valid() {
		return apierr.BadRequest("role must be admin, member or child")
	}
	email := strings.TrimSpace(body.Email)
	if email != "" && !strings.Contains(email, "@") {
		return apierr.BadRequest("that does not look like an email address")
	}

	// A password is optional — an account can sign in only through an OIDC
	// provider — but an account with neither can never sign in at all, and
	// creating one is always a mistake.
	if body.Password == "" && (email == "" || len(s.OIDC.Names()) == 0) {
		return apierr.BadRequest(
			"set a password, or an email and an OIDC provider to sign in with; otherwise this account could never sign in")
	}
	hash := ""
	if body.Password != "" {
		h, err := auth.HashPassword(body.Password)
		if err != nil {
			return apierr.BadRequest("%s", err.Error())
		}
		hash = h
	}

	user, err := s.Store.CreateAccount(r.Context(), store.NewAccount{
		Username: body.Username, DisplayName: strings.TrimSpace(body.DisplayName),
		PasswordHash: hash, Role: body.Role, Email: email,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return apierr.Conflict("%s", conflictMessage(err))
		}
		return apierr.Internal(err, "creating the account failed")
	}
	s.log.InfoContext(r.Context(), "account created",
		"by", mustUser(r).ID, "user", user.ID, "username", user.Username, "role", user.Role)
	return writeJSON(w, http.StatusCreated, user)
}

type updateAccountBody struct {
	DisplayName *string     `json:"display_name"`
	Role        *model.Role `json:"role"`
	Email       *string     `json:"email"`
	// Password resets the account's password and signs it out everywhere.
	Password *string `json:"password"`
}

func (s *Server) handleUpdateAccount(w http.ResponseWriter, r *http.Request) error {
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	var body updateAccountBody
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.Role != nil && !body.Role.Valid() {
		return apierr.BadRequest("role must be admin, member or child")
	}
	if body.Email != nil {
		e := strings.TrimSpace(*body.Email)
		if e != "" && !strings.Contains(e, "@") {
			return apierr.BadRequest("that does not look like an email address")
		}
	}

	user, err := s.Store.UpdateAccount(r.Context(), id, store.AccountUpdate{
		DisplayName: body.DisplayName, Role: body.Role, Email: body.Email,
	})
	if err != nil {
		return accountError(err, id)
	}

	if body.Password != nil {
		hash, err := auth.HashPassword(*body.Password)
		if err != nil {
			return apierr.BadRequest("%s", err.Error())
		}
		if err := s.Store.SetPasswordHash(r.Context(), id, hash); err != nil {
			return accountError(err, id)
		}
	}

	s.log.InfoContext(r.Context(), "account updated",
		"by", mustUser(r).ID, "user", id, "role_changed", body.Role != nil,
		"password_reset", body.Password != nil)
	return writeJSON(w, http.StatusOK, user)
}

func (s *Server) handleDeleteAccount(w http.ResponseWriter, r *http.Request) error {
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	// Not yourself. An admin deleting their own account mid-session would sign
	// themselves out of the screen they did it from, and if they were the only
	// admin the last-admin guard would catch it anyway — but the message for
	// that case should be about what they did, not about admins.
	if id == mustUser(r).ID {
		return apierr.BadRequest("you cannot delete the account you are signed in with")
	}
	if err := s.Store.DeleteAccount(r.Context(), id); err != nil {
		return accountError(err, id)
	}
	s.log.InfoContext(r.Context(), "account deleted", "by", mustUser(r).ID, "user", id)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handleDeleteMe deletes the signed-in account and everything that belongs to
// it: playlists, favourites, requests, devices, sign-in tokens and connected
// agents all go with the row. The music stays; it belongs to the library.
//
// A child cannot: their account is the admin's to manage, and a kid tapping
// through a confirmation should not be able to lose what was shared with them.
// The last admin cannot either, for the reason the admin endpoint gives.
func (s *Server) handleDeleteMe(w http.ResponseWriter, r *http.Request) error {
	if err := forbidChild(r, "deleting the account"); err != nil {
		return err
	}
	me := mustUser(r)
	if err := s.Store.DeleteAccount(r.Context(), me.ID); err != nil {
		return accountError(err, me.ID)
	}
	s.log.InfoContext(r.Context(), "account deleted by its owner", "user", me.ID)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleUnlinkIdentity(w http.ResponseWriter, r *http.Request) error {
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	provider := strings.TrimSpace(r.PathValue("provider"))
	if err := s.Store.UnlinkIdentity(r.Context(), id, provider); err != nil {
		return accountError(err, id)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// --- shares -------------------------------------------------------------------

func (s *Server) handleListShares(w http.ResponseWriter, r *http.Request) error {
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	if _, err := s.Store.UserByID(r.Context(), id); err != nil {
		return accountError(err, id)
	}
	shares, err := s.Store.Shares(r.Context(), id)
	if err != nil {
		return apierr.Internal(err, "listing shares failed")
	}
	for i := range shares {
		if shares[i].AlbumID != nil {
			shares[i].ArtURL = albumArtURL(*shares[i].AlbumID)
		}
	}
	return writeJSON(w, http.StatusOK, map[string]any{"shares": shares})
}

type shareBody struct {
	Kind store.ShareKind `json:"kind"`
	ID   int64           `json:"id"`
}

func (s *Server) handleAddShare(w http.ResponseWriter, r *http.Request) error {
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	var body shareBody
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if !body.Kind.Valid() {
		return apierr.BadRequest("kind must be track, album or playlist")
	}
	if body.ID <= 0 {
		return apierr.BadRequest("id is required")
	}

	target, err := s.Store.UserByID(r.Context(), id)
	if err != nil {
		return accountError(err, id)
	}
	// An adult already sees the whole library, so sharing a song or album
	// with one would succeed and change nothing — which reads as a bug when
	// they go looking for it. Playlists are the one thing worth sharing with
	// an adult: theirs are their own, and a shared one appears beside them.
	if target.Role != model.RoleChild && body.Kind != store.SharePlaylist {
		return apierr.BadRequest(
			"%s already sees the whole library; only playlists can be shared with adult accounts",
			target.DisplayName)
	}

	if err := s.Store.AddShare(r.Context(), id, body.Kind, body.ID, mustUser(r).ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return apierr.NotFound("no such %s", body.Kind)
		}
		return apierr.Internal(err, "sharing failed")
	}
	s.log.InfoContext(r.Context(), "shared",
		"by", mustUser(r).ID, "with", id, "kind", body.Kind, "target", body.ID)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleRemoveShare(w http.ResponseWriter, r *http.Request) error {
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	kind := store.ShareKind(r.PathValue("kind"))
	if !kind.Valid() {
		return apierr.BadRequest("kind must be track, album or playlist")
	}
	targetID, err := pathInt(r, "target_id")
	if err != nil {
		return err
	}
	if err := s.Store.RemoveShare(r.Context(), id, kind, targetID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return apierr.NotFound("that was not shared with this account")
		}
		return apierr.Internal(err, "unsharing failed")
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handleSharedWith answers "who has this", for the share sheet's checkmarks.
func (s *Server) handleSharedWith(w http.ResponseWriter, r *http.Request) error {
	kind := store.ShareKind(r.URL.Query().Get("kind"))
	if !kind.Valid() {
		return apierr.BadRequest("kind must be track, album or playlist")
	}
	targetID, err := queryID(r, "id")
	if err != nil {
		return err
	}
	if targetID == nil {
		return apierr.BadRequest("id is required")
	}
	ids, err := s.Store.SharedWith(r.Context(), kind, *targetID)
	if err != nil {
		return apierr.Internal(err, "listing shares failed")
	}
	return writeJSON(w, http.StatusOK, map[string]any{"user_ids": ids})
}

func accountError(err error, id int64) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return apierr.NotFound("account %d does not exist", id)
	case errors.Is(err, store.ErrLastAdmin):
		return apierr.Conflict(
			"this is the only admin account; make someone else an admin first, or the server would have nobody who can manage it")
	case errors.Is(err, store.ErrConflict):
		return apierr.Conflict("%s", conflictMessage(err))
	case errors.Is(err, store.ErrBadInput):
		return apierr.BadRequest("%s", err.Error())
	}
	return apierr.Internal(err, "updating account %d failed", id)
}

// conflictMessage strips the sentinel's suffix from a store conflict, leaving
// the sentence that says which field collided.
func conflictMessage(err error) string {
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i > 0 {
		msg = msg[:i]
	}
	return msg
}
