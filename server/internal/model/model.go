// Package model holds the domain types shared by the store, the HTTP layer, the
// scanner and the reconciler.
//
// These types are provider-agnostic by design: nothing here knows that Lidarr
// exists. The JSON tags are the wire format from docs/API.md, so changes here
// are changes to the published contract.
package model

import "time"

// RequestState is the lifecycle of an acquisition request (§4 of the contract).
//
// It deliberately lives outside the provider packages: a provider reports one of
// these states, but so does the library scanner (which can decide a request is
// Available without the provider's involvement at all).
type RequestState string

const (
	// StatePending means accepted, not yet handed to a provider.
	StatePending RequestState = "pending"
	// StateSearching means the provider is looking for a release.
	StateSearching RequestState = "searching"
	// StateDownloading means a release was found and is transferring.
	StateDownloading RequestState = "downloading"
	// StateImporting means the transfer finished and is being moved/tagged.
	StateImporting RequestState = "importing"
	// StateAvailable means it is in the library and playable.
	StateAvailable RequestState = "available"
	// StateFailed means the attempt was abandoned.
	StateFailed RequestState = "failed"
	// StateCancelled means a user cancelled it.
	StateCancelled RequestState = "cancelled"
)

// Valid reports whether s is one of the documented states.
func (s RequestState) Valid() bool {
	switch s {
	case StatePending, StateSearching, StateDownloading, StateImporting,
		StateAvailable, StateFailed, StateCancelled:
		return true
	}
	return false
}

// Terminal reports whether no further transitions are expected, so the
// reconciler can stop polling the provider about it.
func (s RequestState) Terminal() bool {
	switch s {
	case StateAvailable, StateFailed, StateCancelled:
		return true
	}
	return false
}

// User is the `user` object returned by login, refresh and GET /me.
// The password hash is never part of this struct.
type User struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	// IsAdmin is kept alongside Role because every client before family
	// accounts reads it. It is always exactly `Role == RoleAdmin`.
	IsAdmin bool `json:"is_admin"`
	Role    Role `json:"role"`
	// Email is what an OIDC sign-in is matched against when the account has
	// no linked identity yet. Optional; empty means "never match by email".
	Email string `json:"email,omitempty"`
}

// Role is what an account may do.
//
// Three roles rather than a set of permissions, because this is a household
// server and the question a parent is answering is "is this one of the kids",
// not a matrix of capabilities. The capabilities each role implies are spelled
// out in docs/API.md §14 and enforced on the server.
type Role string

const (
	// RoleAdmin runs the server: creates accounts, shares music, and has every
	// member capability.
	RoleAdmin Role = "admin"
	// RoleMember is an adult account: the whole library, search, requests.
	RoleMember Role = "member"
	// RoleChild sees only what an admin has shared with it, and cannot search
	// providers, request music or delete anything.
	RoleChild Role = "child"
)

// Valid reports whether r is one of the three roles.
func (r Role) Valid() bool {
	return r == RoleAdmin || r == RoleMember || r == RoleChild
}

// RoleFrom derives a role from the two stored flags. Admin wins if both are
// somehow set, since an admin who is also restricted is not a state any code
// path creates and the less surprising failure is one that does not lock the
// household out of its own server.
func RoleFrom(isAdmin, isChild bool) Role {
	switch {
	case isAdmin:
		return RoleAdmin
	case isChild:
		return RoleChild
	default:
		return RoleMember
	}
}

// Artist is a library artist.
type Artist struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	AlbumCount int    `json:"album_count"`
	TrackCount int    `json:"track_count"`
	ArtURL     string `json:"art_url"`
}

// ArtistDetail is the GET /library/artists/{id} response.
//
// The artist is nested under its own key rather than flattened: §5 specifies
// {"artist": {...}, "albums": [...]}.
type ArtistDetail struct {
	Artist Artist  `json:"artist"`
	Albums []Album `json:"albums"`
}

// Album is a library album.
type Album struct {
	ID         int64     `json:"id"`
	ArtistID   int64     `json:"artist_id"`
	Artist     string    `json:"artist"`
	Title      string    `json:"title"`
	Year       *int      `json:"year"`
	TrackCount int       `json:"track_count"`
	DurationS  int       `json:"duration_s"`
	ArtURL     string    `json:"art_url"`
	AddedAt    time.Time `json:"added_at"`
}

// AlbumDetail is the GET /library/albums/{id} response: §5 specifies
// {"album": {...}, "tracks": [...]}.
type AlbumDetail struct {
	Album  Album   `json:"album"`
	Tracks []Track `json:"tracks"`
}

// Track is a library track.
type Track struct {
	ID        int64  `json:"id"`
	AlbumID   int64  `json:"album_id"`
	Artist    string `json:"artist"`
	Album     string `json:"album"`
	Title     string `json:"title"`
	Disc      int    `json:"disc"`
	Number    int    `json:"number"`
	DurationS int    `json:"duration_s"`
	Format    string `json:"format"`
	Bitrate   int    `json:"bitrate"`
	Size      int64  `json:"size"`
	StreamURL string `json:"stream_url"`
	Favorite  bool   `json:"favorite"`

	// GainDB is the volume adjustment, in decibels, that brings this track to
	// the server's loudness target. A client that equalises volume applies it;
	// one that does not ignores it and nothing breaks.
	//
	// Absent, rather than 0, when the file has not been analysed yet: 0 is a
	// real answer meaning "already at the target", and a client cannot tell
	// "leave this alone" from "we don't know yet" if both arrive as 0. An
	// unanalysed track plays at its own level, which is what the app did
	// before any of this existed.
	GainDB *float64 `json:"gain_db,omitempty"`

	// LoudnessLUFS is the measured integrated loudness the gain was derived
	// from. The client has no use for it; it is here so that a track that
	// sounds wrong can be diagnosed from the API response instead of by
	// re-running the analyser.
	LoudnessLUFS *float64 `json:"loudness_lufs,omitempty"`

	// Video is the track's music video, or where finding one has got to.
	// Absent when nobody has asked for one. A client plays it only when its
	// status is VideoAvailable, and only on a network it is allowed to.
	Video *TrackVideo `json:"video,omitempty"`

	// Path is the on-disk location. It is internal and never serialised: the
	// filesystem layout is not part of the API.
	Path string `json:"-"`
}

// VideoStatus is where a track's music video has got to.
type VideoStatus string

const (
	// VideoSearching means myTunes is looking for the official video.
	VideoSearching VideoStatus = "searching"
	// VideoDownloading means a video was chosen and is being fetched.
	VideoDownloading VideoStatus = "downloading"
	// VideoAvailable means the video is in the library and can be streamed.
	VideoAvailable VideoStatus = "available"
	// VideoNotFound means nothing found was a good enough match to be this
	// song's video. Asking again searches again.
	VideoNotFound VideoStatus = "not_found"
	// VideoFailed means a video was found but could not be fetched.
	VideoFailed VideoStatus = "failed"
)

// Terminal reports whether the status will not change on its own.
func (s VideoStatus) Terminal() bool {
	return s == VideoAvailable || s == VideoNotFound || s == VideoFailed
}

// TrackVideo is a track's music video (docs/API.md §18).
type TrackVideo struct {
	Status VideoStatus `json:"status"`
	// Progress is 0.0–1.0 while downloading, absent otherwise.
	Progress *float64 `json:"progress,omitempty"`
	// StreamURL is set only when the video is available. Like stream_url,
	// it carries no token; the client appends the stream token it holds.
	StreamURL string `json:"stream_url,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	DurationS int    `json:"duration_s,omitempty"`
	Size      int64  `json:"size,omitempty"`
	// Error says why a failed or not-found search ended, in words a person
	// can act on.
	Error string `json:"error,omitempty"`

	// Internal: where the file is, and which upload it came from.
	Path     string `json:"-"`
	SourceID string `json:"-"`
	JobID    string `json:"-"`
}

// Request is an acquisition request (§4).
type Request struct {
	ID           int64        `json:"id"`
	UserID       int64        `json:"user_id"`
	Ref          string       `json:"ref"`
	Artist       string       `json:"artist"`
	Title        string       `json:"title"`
	Year         *int         `json:"year"`
	ArtURL       string       `json:"art_url"`
	Status       RequestState `json:"status"`
	Progress     *float64     `json:"progress"`
	StatusDetail string       `json:"status_detail"`
	Error        *string      `json:"error"`
	AlbumID      *int64       `json:"album_id"`
	CreatedAt    time.Time    `json:"created_at"`
	UpdatedAt    time.Time    `json:"updated_at"`

	// ReplacesTrackID is the library track this request is meant to replace,
	// for "find me a better copy of this". Serialised so a client can show a
	// pending replacement as such rather than as an unexplained duplicate
	// request for something already in the library.
	ReplacesTrackID *int64 `json:"replaces_track_id,omitempty"`

	// Internal routing/bookkeeping fields, never serialised. The provider name
	// and its opaque request id are implementation detail of acquisition.
	Provider          string `json:"-"`
	ProviderRequestID string `json:"-"`
	RemoteArtURL      string `json:"-"`
}

// Playlist is a per-user playlist (§6).
//
// track_count and duration_s are aggregates over the playlist's membership,
// computed by the store rather than stored.
type Playlist struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	TrackCount int    `json:"track_count"`
	DurationS  int    `json:"duration_s"`
	OwnerID    int64  `json:"owner_id"`
	// Shared is true when the viewer does not own the playlist and sees it
	// because an admin shared it with them. A shared playlist is read-only
	// for them: it can be played, not renamed, reordered or deleted.
	Shared    bool      `json:"shared"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PlaylistDetail is the GET /playlists/{id} response: §6 specifies
// {"playlist": {...}, "tracks": [...]}.
type PlaylistDetail struct {
	Playlist Playlist `json:"playlist"`
	Tracks   []Track  `json:"tracks"`
}

// LibraryStats is the library summary in GET /healthz.
type LibraryStats struct {
	Artists  int        `json:"artists"`
	Albums   int        `json:"albums"`
	Tracks   int        `json:"tracks"`
	LastScan *time.Time `json:"last_scan"`
}
