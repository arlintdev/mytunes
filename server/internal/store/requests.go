package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
)

const requestColumns = `
SELECT id, user_id, ref, provider, provider_request_id, artist, title, year,
       remote_art_url, status, progress, status_detail, error, album_id,
       created_at, updated_at, replaces_track_id
  FROM requests`

// NewRequest is the input for creating a request.
type NewRequest struct {
	UserID       int64
	Ref          string
	Provider     string
	Artist       string
	Title        string
	Year         *int
	RemoteArtURL string
	Note         string
	Status       model.RequestState
	// ReplacesTrackID marks this as a replacement for an existing track. The
	// track is deleted only once the replacement is actually in the library;
	// see Scanner.Reconcile.
	ReplacesTrackID *int64
}

// CreateRequest inserts a request. It returns ErrConflict when the user already
// has an open request for the same ref (the 409 in §4).
func (s *Store) CreateRequest(ctx context.Context, nr NewRequest) (*model.Request, error) {
	if nr.Status == "" {
		nr.Status = model.StatePending
	}
	now := time.Now()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO requests (user_id, ref, provider, artist, title, year, remote_art_url,
		                       note, status, status_detail, created_at, updated_at,
		                       replaces_track_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?)`,
		nr.UserID, nr.Ref, nr.Provider, nr.Artist, nr.Title, intPtrToNull(nr.Year),
		nr.RemoteArtURL, nr.Note, string(nr.Status), formatTime(now), formatTime(now),
		nr.ReplacesTrackID)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, fmt.Errorf("an open request for this ref already exists: %w", ErrConflict)
		}
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetRequest(ctx, id)
}

// GetRequest loads one request.
func (s *Store) GetRequest(ctx context.Context, id int64) (*model.Request, error) {
	row := s.db.QueryRowContext(ctx, requestColumns+` WHERE id = ?`, id)
	r, err := scanRequest(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// RequestFilter narrows GET /requests.
type RequestFilter struct {
	// UserID restricts to one user. Nil means every user (admin `all=true`).
	UserID *int64
	// Statuses restricts to these states; empty means all.
	Statuses []model.RequestState
}

// ListRequests returns a page of requests, newest first.
func (s *Store) ListRequests(ctx context.Context, f RequestFilter, p Page) ([]model.Request, int, error) {
	p = p.clamp()

	var conds []string
	var args []any
	if f.UserID != nil {
		conds = append(conds, `user_id = ?`)
		args = append(args, *f.UserID)
	}
	if len(f.Statuses) > 0 {
		marks := make([]string, len(f.Statuses))
		for i, st := range f.Statuses {
			marks[i] = "?"
			args = append(args, string(st))
		}
		conds = append(conds, `status IN (`+strings.Join(marks, ",")+`)`)
	}
	where := ``
	if len(conds) > 0 {
		where = ` WHERE ` + strings.Join(conds, " AND ")
	}

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM requests`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := s.db.QueryContext(ctx,
		requestColumns+where+` ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`,
		append(args, p.Limit, p.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	out := []model.Request{}
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// OpenRequests returns every non-terminal request, for the reconciling poller.
func (s *Store) OpenRequests(ctx context.Context) ([]model.Request, error) {
	rows, err := s.db.QueryContext(ctx,
		requestColumns+` WHERE status NOT IN (?, ?, ?) ORDER BY id ASC`,
		string(model.StateAvailable), string(model.StateFailed), string(model.StateCancelled))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []model.Request{}
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// FindOpenRequestsByRef returns the open requests for a ref, across users. The
// search handler uses it to set `requested`/`request_id`.
func (s *Store) FindOpenRequestsByRef(ctx context.Context, userID int64, refs []string) (map[string]int64, error) {
	if len(refs) == 0 {
		return map[string]int64{}, nil
	}
	marks := make([]string, len(refs))
	args := []any{userID}
	for i, r := range refs {
		marks[i] = "?"
		args = append(args, r)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT ref, id FROM requests
		  WHERE user_id = ? AND ref IN (`+strings.Join(marks, ",")+`)
		    AND status NOT IN ('failed', 'cancelled')
		  ORDER BY id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]int64, len(refs))
	for rows.Next() {
		var ref string
		var id int64
		if err := rows.Scan(&ref, &id); err != nil {
			return nil, err
		}
		if _, seen := out[ref]; !seen {
			out[ref] = id
		}
	}
	return out, rows.Err()
}

// SetProviderRequestID records the opaque handle returned by a provider.
func (s *Store) SetProviderRequestID(ctx context.Context, id int64, handle string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE requests SET provider_request_id = ?, submit_claimed_at = NULL, updated_at = ? WHERE id = ?`,
		handle, formatTime(time.Now()), id)
	return err
}

// submitClaimTTL is how long a claim to submit a request holds. Far longer
// than any provider takes to accept one; it exists so a claim left by a
// process that died mid-submission does not strand the request for ever.
const submitClaimTTL = 5 * time.Minute

// ClaimSubmission reserves the right to hand a request to its provider.
//
// Exactly one caller wins, decided by a single compare-and-set in the
// database. This is the fix for duplicate songs: a new request sat `pending`
// with no provider handle for the seconds it took to submit, which is exactly
// what the poller treats as "never submitted, try again" — so when its tick
// landed in that window, both sent the request, both downloads finished, and
// the library got "Song.m4a" and "Song [id].m4a". Checking the request's state
// first and submitting after would not help: the poller's copy of the request
// was read before the handler set the handle. The claim is checked and taken
// in the same statement, against the row as it is now.
func (s *Store) ClaimSubmission(ctx context.Context, id int64) (bool, error) {
	now := time.Now()
	res, err := s.db.ExecContext(ctx, `
		UPDATE requests SET submit_claimed_at = ?
		 WHERE id = ? AND provider_request_id = '' AND status = ?
		   AND (submit_claimed_at IS NULL OR submit_claimed_at < ?)`,
		formatTime(now), id, string(model.StatePending), formatTime(now.Add(-submitClaimTTL)))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ReleaseSubmission gives a claim back after a submission failed, so the
// poller can try again on its next tick rather than in five minutes.
func (s *Store) ReleaseSubmission(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE requests SET submit_claimed_at = NULL WHERE id = ? AND provider_request_id = ''`, id)
	return err
}

// StatusUpdate is a change to a request's lifecycle fields.
type StatusUpdate struct {
	Status   model.RequestState
	Progress *float64
	Detail   string
	Error    *string
	AlbumID  *int64
}

// UpdateRequestStatus applies a status transition.
//
// `progress` is forced to NULL for every status except `downloading`, which is
// what the contract promises clients, enforced in one place rather than trusted
// of every caller.
func (s *Store) UpdateRequestStatus(ctx context.Context, id int64, u StatusUpdate) error {
	if u.Status != model.StateDownloading {
		u.Progress = nil
	}
	if u.Status != model.StateFailed {
		u.Error = nil
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE requests
		    SET status = ?, progress = ?, status_detail = ?, error = ?,
		        album_id = COALESCE(?, album_id), updated_at = ?
		  WHERE id = ?`,
		string(u.Status), floatPtrToNull(u.Progress), u.Detail, strPtrToNull(u.Error),
		int64PtrToNull(u.AlbumID), formatTime(time.Now()), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkRequestAvailable completes a request against a library album. It is
// idempotent and is the path the library scanner uses, so a request finishes
// even when the provider lost track of it.
func (s *Store) MarkRequestAvailable(ctx context.Context, id, albumID int64, detail string) error {
	return s.UpdateRequestStatus(ctx, id, StatusUpdate{
		Status:  model.StateAvailable,
		Detail:  detail,
		AlbumID: &albumID,
	})
}

func scanRequest(sc scanner) (model.Request, error) {
	var r model.Request
	var year sql.NullInt64
	var progress sql.NullFloat64
	var errMsg sql.NullString
	var albumID, replaces sql.NullInt64
	var status, created, updated string

	err := sc.Scan(&r.ID, &r.UserID, &r.Ref, &r.Provider, &r.ProviderRequestID,
		&r.Artist, &r.Title, &year, &r.RemoteArtURL, &status, &progress,
		&r.StatusDetail, &errMsg, &albumID, &created, &updated, &replaces)
	if err != nil {
		return r, err
	}
	r.Year = nullInt(year)
	r.Status = model.RequestState(status)
	r.Progress = nullFloat(progress)
	r.Error = nullStr(errMsg)
	r.AlbumID = nullInt64(albumID)
	r.ReplacesTrackID = nullInt64(replaces)
	r.CreatedAt = mustParseTime(created)
	r.UpdatedAt = mustParseTime(updated)
	return r, nil
}
