// Package recommend builds the home screen, mixes and suggestions from what is
// already in the library and how it has been played (docs/API.md §19).
//
// There is no outside metadata service here: no genres, no audio features, no
// one else's listening. What myTunes knows is this household's library, its
// play history, its favourites and its playlists, and that turns out to be
// enough for the parts of a streaming service's home screen that matter on a
// personal server — what you played recently, what you used to play, what
// goes with what, and what you have never got round to.
//
// The one thing that does reach outside is "You might like": albums and songs
// by artists you play that are not in the library yet. Those come from the
// configured acquisition provider's search, fetched in the background,
// cached for a day, and never waited on by a request.
//
// Cost does not grow with the size of the library. Every store query reads a
// bounded number of the newest rows through an index or loads rows by id; the
// per-user result is cached until the user plays something new, a scan
// changes the albums, a favourite changes, or the day turns over.
package recommend

import (
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
)

// MixKind says what a mix is made from. Clients may style kinds differently;
// they must not depend on the list being closed.
type MixKind string

const (
	// MixDaily is one of up to six daily mixes, each built around an artist
	// you play and the artists that go with it. They change once a day.
	MixDaily MixKind = "daily"
	// MixOnRepeat is what you have played most in the last 30 days.
	MixOnRepeat MixKind = "on_repeat"
	// MixForgotten is songs you played a lot or favourited, and have not
	// played for two months.
	MixForgotten MixKind = "forgotten"
	// MixFresh is songs from albums added in the last 30 days that you have
	// not played yet.
	MixFresh MixKind = "fresh"
	// MixDiscover is songs in the library you have never played, weighted
	// towards artists you like. It changes once a week.
	MixDiscover MixKind = "discover"
	// MixArtistRadio is an artist and the artists that go with it.
	MixArtistRadio MixKind = "artist_radio"
	// MixTrackRadio is artist radio that starts with one song.
	MixTrackRadio MixKind = "track_radio"
	// MixSimilar is "Similar to <artist>": popular songs by artists like one
	// you play, from the catalogs and the library (docs/API.md §21). It is
	// opened with GET /discover/mixes/{id}, not GET /mixes/{id}, because
	// most of its songs are not in the library.
	MixSimilar MixKind = "similar"
)

// Mix describes a mix without its tracks.
type Mix struct {
	// ID is what GET /mixes/{id} takes: "daily-1", "on-repeat", "artist-12"...
	ID       string  `json:"id"`
	Kind     MixKind `json:"kind"`
	Title    string  `json:"title"`
	Subtitle string  `json:"subtitle"`
	// ArtURLs are up to four album covers from the mix, for a collage.
	ArtURLs    []string `json:"art_urls"`
	TrackCount int      `json:"track_count"`
}

// MixDetail is a mix and its tracks, in play order.
type MixDetail struct {
	Mix    Mix           `json:"mix"`
	Tracks []model.Track `json:"tracks"`
}

// RecAlbum is an album recommended from the library, with why.
type RecAlbum struct {
	model.Album
	// Reason is a short line a person can read: "You played this 14 times",
	// "Never played", "Has 3 of your favourites".
	Reason string `json:"reason"`
}

// Suggestion is something not in the library that the user might want: a
// provider search result, with the artist it was found through. Adding it to
// Wanted is POST /wanted {"ref": ...}.
type Suggestion struct {
	provider.Result
	// Because is the library artist that led here.
	Because string `json:"because"`
}

// SuggestionsStatus says whether suggestions can be offered and are ready.
type SuggestionsStatus string

const (
	// SuggestionsReady means every lookup has finished, so the list is as
	// complete as it is going to be until the cache expires.
	SuggestionsReady SuggestionsStatus = "ready"
	// SuggestionsPending means lookups are still running in the background.
	// The client may ask again in a few seconds.
	SuggestionsPending SuggestionsStatus = "pending"
	// SuggestionsUnavailable means nothing will be suggested: a child
	// account, or no provider on this server can search.
	SuggestionsUnavailable SuggestionsStatus = "unavailable"
)

// RelatedArtists is "Fans also like" for one artist.
type RelatedArtists struct {
	Artist model.Artist   `json:"artist"`
	Items  []model.Artist `json:"items"`
}

// Home is the GET /home response. Every list is present (never null), and a
// client hides a row whose list is empty.
type Home struct {
	GeneratedAt time.Time `json:"generated_at"`
	// FavoritesCount is for the Liked Songs tile.
	FavoritesCount int `json:"favorites_count"`
	// RecentlyPlayed is the newest distinct albums played, up to 8: the tile
	// grid at the top.
	RecentlyPlayed []model.Album `json:"recently_played"`
	// JumpBackIn is the next albums back in play history, up to 12.
	JumpBackIn []model.Album `json:"jump_back_in"`
	// Mixes is "Made for you".
	Mixes []Mix `json:"mixes"`
	// TopArtists is who you play most, recently weighted, up to 10.
	TopArtists []model.Artist `json:"top_artists"`
	// FansAlsoLike is the artists that go with one of your top artists, or
	// null when there is not enough history to say.
	FansAlsoLike *RelatedArtists `json:"fans_also_like"`
	// Rediscover is the first page of GET /recommendations/rediscover.
	Rediscover []RecAlbum `json:"rediscover"`
	// RecentlyAdded is the newest albums in the library, up to 12.
	RecentlyAdded []model.Album `json:"recently_added"`
	// Suggestions is the first page of GET /recommendations/suggestions.
	Suggestions       []Suggestion      `json:"suggestions"`
	SuggestionsStatus SuggestionsStatus `json:"suggestions_status"`
	// Wanted is the user's open Wanted items, newest first, up to 10, and
	// WantedOpen how many there are in all.
	Wanted     []model.Request `json:"wanted"`
	WantedOpen int             `json:"wanted_open"`
}
