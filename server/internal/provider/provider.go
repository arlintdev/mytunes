// Package provider defines how myTunes acquires music it does not yet have.
//
// This is the abstraction the whole service is built around. The HTTP layer, the
// database schema and the API responses know only about this package's types;
// they never learn which implementation is active. A new provider is a new
// package implementing Provider plus one line in a registry — see
// internal/provider/lidarr and internal/provider/manual.
//
// Rules for implementations:
//
//   - Nothing provider-specific may escape through Result or Status. In
//     particular Result.Ref is opaque to every caller: only the provider that
//     minted it may interpret it.
//   - Any operation an implementation cannot perform returns ErrUnsupported,
//     which the API surfaces as the `provider_unavailable` error code rather
//     than as a server error.
//   - Implementations must respect ctx and must not block indefinitely.
package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/austinarlint/mytunes/server/internal/model"
)

// Kind is the sort of thing being searched for or requested.
//
// KindVideo exists because not every catalogue is organised as artists and
// albums. A YouTube upload is one piece of audio with a title and a channel and
// no release it belongs to; forcing it to call itself an album would be a lie
// told to every client. It is a requestable kind: a video lands in the library
// as a single-track album, so the library stays artists-and-albums even though
// the catalogue was not.
type Kind string

const (
	KindAll    Kind = "all"
	KindArtist Kind = "artist"
	KindAlbum  Kind = "album"
	KindVideo  Kind = "video"
)

// ParseKind validates a `type` query parameter. An empty value means KindAll.
func ParseKind(s string) (Kind, error) {
	switch Kind(s) {
	case "", KindAll:
		return KindAll, nil
	case KindArtist:
		return KindArtist, nil
	case KindAlbum:
		return KindAlbum, nil
	case KindVideo:
		return KindVideo, nil
	}
	return "", fmt.Errorf("unknown type %q (want artist, album, video or all)", s)
}

// Errors returned by implementations. Callers must test these with errors.Is.
var (
	// ErrUnsupported means this provider cannot perform the operation at all
	// (for example a provider with no search capability). It is a permanent,
	// structural condition, not a transient outage.
	ErrUnsupported = errors.New("operation not supported by this provider")

	// ErrUnavailable means the provider is reachable in principle but failed
	// right now: network error, bad credentials, 5xx upstream.
	ErrUnavailable = errors.New("provider unavailable")

	// ErrNotFound means the provider has no record of the ref or request id.
	ErrNotFound = errors.New("not known to provider")
)

// Result is one search hit. Every field is provider-neutral.
type Result struct {
	// Ref is an opaque handle, namespaced `provider:<name>:<kind>:<id>`, which
	// clients store and hand back verbatim. Build it with MakeRef.
	Ref    string `json:"ref"`
	Type   Kind   `json:"type"`
	Title  string `json:"title"`
	Artist string `json:"artist"`
	Year   *int   `json:"year"`
	MBID   string `json:"mbid"`
	ArtURL string `json:"art_url"`

	// Filled in by the API layer, not by providers.
	InLibrary bool   `json:"in_library"`
	Requested bool   `json:"requested"`
	RequestID *int64 `json:"request_id"`
	// AlbumID is the library album this result corresponds to. It is non-nil
	// only when InLibrary is true, so the app can deep-link into the library
	// instead of showing a dead end (§4).
	AlbumID *int64 `json:"album_id"`
}

// Status is a provider's view of one in-flight request.
type Status struct {
	State model.RequestState
	// Progress is 0.0–1.0 and meaningful only while State is
	// model.StateDownloading. It is nil otherwise.
	Progress *float64
	// Detail is short human-readable progress text, e.g. "2 of 10 tracks".
	Detail string
	// Err is a human-readable failure reason, set only with
	// model.StateFailed.
	Err string

	// Path is set by a provider that has finished writing audio to the music
	// library: the file or directory it wrote, relative to the music root. It
	// is advisory and optional — a provider that does not know where the audio
	// landed leaves it empty, and nothing downstream requires it.
	//
	// It exists because "the provider is done" and "the audio is playable" are
	// two different events, separated by a library scan. The scanner is still
	// the only thing that decides what is playable (§9), but a non-empty Path
	// lets the server scan just that directory as soon as the provider
	// finishes, instead of leaving a finished download unplayable until the
	// next scheduled sweep an hour later.
	Path string
}

// Provider acquires music. See §9 of docs/API.md.
type Provider interface {
	// Name is the stable short identifier used in refs and in /healthz.
	Name() string

	// Healthy returns nil when the provider is usable right now.
	Healthy(ctx context.Context) error

	// Search finds candidate releases. limit is already clamped by the caller.
	Search(ctx context.Context, q string, kind Kind, limit int) ([]Result, error)

	// Request asks the provider to acquire ref and returns an opaque handle for
	// following it up. The handle may be empty for providers that have nothing
	// to poll.
	Request(ctx context.Context, ref string) (providerRequestID string, err error)

	// Status reports progress for a handle previously returned by Request.
	Status(ctx context.Context, providerRequestID string) (Status, error)

	// Cancel abandons a request. Cancelling an unknown or finished request is
	// not an error.
	Cancel(ctx context.Context, providerRequestID string) error
}

// MakeRef builds the namespaced opaque handle `provider:<name>:<kind>:<id>`.
func MakeRef(name string, kind Kind, id string) string {
	return fmt.Sprintf("provider:%s:%s:%s", name, kind, id)
}

// Ref is a parsed opaque handle. Only the registry and the owning provider
// should ever look inside one.
type Ref struct {
	Provider string
	Kind     Kind
	ID       string
}

// ParseRef splits a ref into its parts. The id may itself contain colons, so
// only the first three separators are significant.
func ParseRef(ref string) (Ref, error) {
	parts := strings.SplitN(ref, ":", 4)
	if len(parts) != 4 || parts[0] != "provider" {
		return Ref{}, fmt.Errorf("malformed ref %q", ref)
	}
	if parts[1] == "" || parts[2] == "" || parts[3] == "" {
		return Ref{}, fmt.Errorf("malformed ref %q", ref)
	}
	kind, err := ParseKind(parts[2])
	if err != nil {
		return Ref{}, fmt.Errorf("malformed ref %q: %w", ref, err)
	}
	if kind == KindAll {
		return Ref{}, fmt.Errorf("malformed ref %q: kind must be artist, album or video", ref)
	}
	return Ref{Provider: parts[1], Kind: kind, ID: parts[3]}, nil
}
