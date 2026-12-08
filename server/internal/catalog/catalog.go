// Package catalog is how myTunes shows music it does not have: an artist's
// albums, singles and best-known songs, from an outside music database, so that
// a person can find something and add it to Wanted.
//
// A catalog is a plugin in the same sense a provider is (docs/PLUGINS.md), and
// follows the same rule: the apps know nothing about any of them. They ask the
// server for artists, artist pages and album pages, and get the same shapes
// whichever database answered. Catalogs are off until an admin turns one on,
// because every search a person makes through one is sent to that service.
//
// Catalogs only describe music. They never fetch it: wanting something from a
// catalog page is turned into an ordinary Wanted item by a provider, which is
// what downloads it (see httpapi/catalog.go).
package catalog

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Kind is what a catalog ref points at.
type Kind string

const (
	KindArtist Kind = "artist"
	KindAlbum  Kind = "album"
	KindTrack  Kind = "track"
)

// Errors a catalog returns. Callers test them with errors.Is.
var (
	// ErrNotFound means the catalog has no such artist or album.
	ErrNotFound = errors.New("not in this catalog")
	// ErrUnavailable means the service failed right now: network, rate limit,
	// a 5xx. Nothing is wrong with the request.
	ErrUnavailable = errors.New("catalog unavailable")
	// ErrNotConfigured means the catalog is missing something it needs, such
	// as an API key, and cannot be used at all.
	ErrNotConfigured = errors.New("catalog not configured")
)

// Artist is one artist as a catalog knows them.
type Artist struct {
	Ref  string `json:"ref"`
	Name string `json:"name"`
	// Disambiguation tells two artists with the same name apart ("UK rock
	// band"). Often empty.
	Disambiguation string `json:"disambiguation,omitempty"`
	ImageURL       string `json:"image_url,omitempty"`
	// MBID is the MusicBrainz id, when the catalog knows it. It is what lets
	// a want reach a provider that files music by MusicBrainz id exactly.
	MBID string `json:"mbid,omitempty"`
	// Fans is the catalog's own popularity figure, when it has one.
	Fans int `json:"fans,omitempty"`
}

// Album is one release: an album, EP, single or compilation.
type Album struct {
	Ref        string `json:"ref"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	ArtistRef  string `json:"artist_ref,omitempty"`
	Year       *int   `json:"year"`
	Type       string `json:"type"` // album, ep, single, compilation, live
	ArtURL     string `json:"art_url,omitempty"`
	TrackCount int    `json:"track_count,omitempty"`
	MBID       string `json:"mbid,omitempty"`
}

// Track is one song.
type Track struct {
	Title     string `json:"title"`
	Artist    string `json:"artist"`
	Album     string `json:"album,omitempty"`
	AlbumRef  string `json:"album_ref,omitempty"`
	ArtURL    string `json:"art_url,omitempty"`
	DurationS int    `json:"duration_s,omitempty"`
	Disc      int    `json:"disc,omitempty"`
	Position  int    `json:"position,omitempty"`
	MBID      string `json:"mbid,omitempty"`
}

// ArtistPage is everything shown on an artist's page. A catalog fills what it
// has; Service fills gaps from other enabled catalogs.
type ArtistPage struct {
	Artist    Artist   `json:"artist"`
	Bio       string   `json:"bio,omitempty"`
	TopTracks []Track  `json:"top_tracks"`
	Albums    []Album  `json:"albums"`
	Related   []Artist `json:"related"`
}

// AlbumPage is an album with its songs.
type AlbumPage struct {
	Album  Album   `json:"album"`
	Tracks []Track `json:"tracks"`
}

// Catalog is one outside music database.
type Catalog interface {
	// Name is the stable id used in refs and settings.
	Name() string
	// DisplayName is what an admin sees in Settings.
	DisplayName() string
	// Description says, for that admin, what it adds and what it sends where.
	Description() string
	// Configured reports what is missing, or "" when it is ready to use.
	Configured() string
	// Healthy returns nil when the service answers.
	Healthy(ctx context.Context) error

	SearchArtists(ctx context.Context, q string, limit int) ([]Artist, error)
	// Artist and Album take the id part of a ref this catalog minted.
	Artist(ctx context.Context, id string) (ArtistPage, error)
	Album(ctx context.Context, id string) (AlbumPage, error)
}

// MakeRef builds `catalog:<name>:<kind>:<id>`.
func MakeRef(name string, kind Kind, id string) string {
	return fmt.Sprintf("catalog:%s:%s:%s", name, kind, id)
}

// Ref is a parsed catalog ref.
type Ref struct {
	Catalog string
	Kind    Kind
	ID      string
}

// ParseRef splits a ref. The id may contain colons.
func ParseRef(ref string) (Ref, error) {
	parts := strings.SplitN(strings.TrimSpace(ref), ":", 4)
	if len(parts) != 4 || parts[0] != "catalog" || parts[1] == "" || parts[3] == "" {
		return Ref{}, fmt.Errorf("malformed catalog ref %q", ref)
	}
	switch k := Kind(parts[2]); k {
	case KindArtist, KindAlbum, KindTrack:
		return Ref{Catalog: parts[1], Kind: k, ID: parts[3]}, nil
	}
	return Ref{}, fmt.Errorf("malformed catalog ref %q: unknown kind", ref)
}
