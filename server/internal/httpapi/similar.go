package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/catalog"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/recommend"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// Music like what you play (docs/API.md §21): for each of a person's top
// artists, similar artists and a mix of their popular songs, found through
// the catalogs (internal/discover) and mixed with what this household's own
// listening says goes together (recommend.Engine.Related). What the library
// has plays; the rest can be wanted.

const (
	// similarSeeds is how many of a person's top artists get a row.
	similarSeeds = 3
	// similarArtistsMax is the most artists in one row.
	similarArtistsMax = 16
	// similarSongsMax is the most songs in "Songs you might like".
	similarSongsMax = 20
	// similarMixMax and similarMixMin bound a mix's length; a shorter one
	// is not offered.
	similarMixMax = 50
	similarMixMin = 5
	// libraryArtists is how many library artists the household plays
	// alongside the seed are mixed into its row, and libraryTracks how many
	// of each one's songs go into its mix.
	libraryArtists = 4
	libraryTracks  = 2

	similarPrefix = "similar-"
)

type similarRow struct {
	// Because is the library artist the row is built around.
	Because model.Artist `json:"because"`
	// Artists are like Because: from the catalogs, and from the library.
	Artists []catalogArtistOut `json:"artists"`
	// Mix is "Similar to <artist>", or null while there are too few songs.
	Mix *recommend.Mix `json:"mix"`
}

// homeOut is GET /home with the rows of §21 added. They are separate keys so
// an app from before §21 ignores them.
type homeOut struct {
	*recommend.Home
	Similar       []similarRow                `json:"similar"`
	SimilarSongs  []catalogTrackOut           `json:"similar_songs"`
	SimilarStatus recommend.SuggestionsStatus `json:"similar_status"`
}

type similarMixOut struct {
	Mix     *recommend.Mix              `json:"mix"`
	Tracks  []catalogTrackOut           `json:"tracks"`
	Status  recommend.SuggestionsStatus `json:"status"`
	CanWant bool                        `json:"can_want"`
}

// similarAvailable says whether this person gets §21 at all.
func (s *Server) similarAvailable(user model.User) bool {
	return s.similar != nil && s.Catalogs != nil && s.Catalogs.Any() && user.Role != model.RoleChild
}

// similarHome builds the §21 rows of the home screen.
func (s *Server) similarHome(ctx context.Context, user model.User, top []model.Artist) homeOut {
	out := homeOut{Similar: []similarRow{}, SimilarSongs: []catalogTrackOut{}, SimilarStatus: recommend.SuggestionsUnavailable}
	if !s.similarAvailable(user) {
		return out
	}
	out.SimilarStatus = recommend.SuggestionsReady
	d := s.decorator(ctx, user)
	var songLists [][]catalogTrackOut
	for _, seed := range top[:min(similarSeeds, len(top))] {
		row, songs, settled := s.similarFor(ctx, user, d, seed)
		if !settled {
			out.SimilarStatus = recommend.SuggestionsPending
		}
		if len(row.Artists) > 0 || row.Mix != nil {
			out.Similar = append(out.Similar, row)
		}
		songLists = append(songLists, songs)
	}

	// Songs you might like: in turns from each row, each song once.
	seen := map[string]bool{}
	for i := 0; len(out.SimilarSongs) < similarSongsMax; i++ {
		took := false
		for _, l := range songLists {
			if i >= len(l) {
				continue
			}
			took = true
			if k := songKey(l[i].Artist, l[i].Title); !seen[k] {
				seen[k] = true
				out.SimilarSongs = append(out.SimilarSongs, l[i])
			}
		}
		if !took {
			break
		}
	}
	return out
}

// similarFor builds one artist's row and returns the catalog's songs for
// "Songs you might like". settled is false while the catalog lookup runs.
func (s *Server) similarFor(ctx context.Context, user model.User, d *decorator, seed model.Artist) (similarRow, []catalogTrackOut, bool) {
	row, tracks, songs, settled := s.similarParts(ctx, user, d, seed)
	if len(tracks) >= similarMixMin {
		row.Mix = similarMix(seed, row.Artists, tracks)
	}
	return row, songs, settled
}

// similarParts is a row's artists, its mix's tracks, and the catalog songs
// alone.
func (s *Server) similarParts(ctx context.Context, user model.User, d *decorator, seed model.Artist) (similarRow, []catalogTrackOut, []catalogTrackOut, bool) {
	seed.ArtURL = artistArtURL(seed.ID)
	row := similarRow{Because: seed, Artists: []catalogArtistOut{}}
	found, settled := s.similar.For(seed.Name)

	// The household's own "goes with": artists played in the same sittings.
	household, err := s.recs.Related(ctx, user, seed.ID, libraryArtists)
	if err != nil {
		s.log.WarnContext(ctx, "related artists failed", "artist", seed.ID, "err", err)
		household = nil
	}

	// Artists: the catalog's and the household's, in turns.
	seen := map[string]bool{strings.ToLower(seed.Name): true}
	addArtist := func(a catalogArtistOut) {
		k := strings.ToLower(catalog.Normalize(a.Name))
		if seen[k] || len(row.Artists) >= similarArtistsMax {
			return
		}
		seen[k] = true
		row.Artists = append(row.Artists, a)
	}
	for i := 0; i < max(len(found.Artists), len(household)); i++ {
		if i < len(found.Artists) {
			addArtist(d.artist(found.Artists[i]))
		}
		if i < len(household) {
			id := household[i].ID
			addArtist(catalogArtistOut{
				Artist:          catalog.Artist{Name: household[i].Name, ImageURL: artistArtURL(id)},
				LibraryArtistID: &id,
			})
		}
	}

	// Songs: the catalog's popular songs by similar artists, decorated.
	songs := make([]catalogTrackOut, 0, len(found.Songs))
	for _, t := range found.Songs {
		songs = append(songs, d.track(t))
	}

	// The mix: those, with a few songs the library has by the household's
	// artists worked in every fourth place.
	var mine []catalogTrackOut
	for _, a := range household {
		id := a.ID
		got, _, err := s.Store.ListTracks(ctx, user.ID, store.TrackFilter{ArtistID: &id}, store.Page{Limit: libraryTracks})
		if err != nil {
			continue
		}
		for _, t := range got {
			mine = append(mine, libraryTrackOut(t))
		}
	}
	tracks := []catalogTrackOut{}
	inMix := map[string]bool{}
	addTrack := func(t catalogTrackOut) {
		k := songKey(t.Artist, t.Title)
		if inMix[k] || len(tracks) >= similarMixMax {
			return
		}
		inMix[k] = true
		tracks = append(tracks, t)
	}
	for i, t := range songs {
		if i%3 == 2 && len(mine) > 0 {
			addTrack(mine[0])
			mine = mine[1:]
		}
		addTrack(t)
	}
	for _, t := range mine {
		addTrack(t)
	}
	return row, tracks, songs, settled
}

// libraryTrackOut is a library song in the catalog track shape, so a mix is
// one list whatever each song's source.
func libraryTrackOut(t model.Track) catalogTrackOut {
	id, album := t.ID, t.AlbumID
	return catalogTrackOut{
		Track: catalog.Track{
			Title:     t.Title,
			Artist:    t.Artist,
			Album:     t.Album,
			ArtURL:    albumArtURL(t.AlbumID),
			DurationS: t.DurationS,
		},
		LibraryTrackID: &id,
		LibraryAlbumID: &album,
	}
}

func similarMix(seed model.Artist, artists []catalogArtistOut, tracks []catalogTrackOut) *recommend.Mix {
	var names []string
	for _, a := range artists[:min(3, len(artists))] {
		names = append(names, a.Name)
	}
	subtitle := strings.Join(names, ", ")
	if len(artists) > 3 {
		subtitle += " and more"
	}
	m := &recommend.Mix{
		ID:         similarPrefix + strconv.FormatInt(seed.ID, 10),
		Kind:       recommend.MixSimilar,
		Title:      "Similar to " + seed.Name,
		Subtitle:   subtitle,
		ArtURLs:    []string{},
		TrackCount: len(tracks),
	}
	seen := map[string]bool{}
	for _, t := range tracks {
		if t.ArtURL != "" && !seen[t.ArtURL] && len(m.ArtURLs) < 4 {
			seen[t.ArtURL] = true
			m.ArtURLs = append(m.ArtURLs, t.ArtURL)
		}
	}
	return m
}

func songKey(artist, title string) string {
	return catalog.Normalize(artist) + "\x00" + catalog.Normalize(title)
}

// similarMixFor loads the mix with this id, for the page and for Want all.
func (s *Server) similarMixFor(ctx context.Context, user model.User, id string) (similarMixOut, error) {
	n, ok := strings.CutPrefix(id, similarPrefix)
	artistID, err := strconv.ParseInt(n, 10, 64)
	if !ok || err != nil {
		return similarMixOut{}, apierr.NotFound("mix %q does not exist", id)
	}
	seed, _, err := s.Store.GetArtist(ctx, user.ID, artistID)
	if err != nil {
		return similarMixOut{}, storeError(err, "artist %d", artistID)
	}
	d := s.decorator(ctx, user)
	row, tracks, _, settled := s.similarParts(ctx, user, d, *seed)
	out := similarMixOut{Tracks: tracks, Status: recommend.SuggestionsReady, CanWant: len(s.wantSources()) > 0}
	if !settled {
		out.Status = recommend.SuggestionsPending
	}
	if len(tracks) >= similarMixMin {
		out.Mix = similarMix(*seed, row.Artists, tracks)
	} else if settled {
		return similarMixOut{}, apierr.NotFound("there isn't enough music like %s for a mix yet", seed.Name)
	}
	return out, nil
}

func (s *Server) handleSimilarMix(w http.ResponseWriter, r *http.Request) error {
	user, err := s.catalogFor(r)
	if err != nil {
		return err
	}
	if s.similar == nil {
		return apierr.NotFound("finding similar music is not available")
	}
	out, err := s.similarMixFor(r.Context(), user, r.PathValue("id"))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, out)
}

// wantMix wants every song in a mix the library doesn't have.
func (s *Server) wantMix(ctx context.Context, user model.User, sources []wantSource, id string, res *wantResult) (string, error) {
	if s.similar == nil {
		return "", apierr.NotFound("mix %q does not exist", id)
	}
	m, err := s.similarMixFor(ctx, user, id)
	if err != nil {
		return "", err
	}
	if m.Mix == nil {
		return "", apierr.NotFound("the mix isn't ready yet; try again in a minute")
	}
	var want []catalog.Track
	for _, t := range m.Tracks {
		if t.LibraryTrackID != nil {
			continue
		}
		if t.Wanted != nil {
			res.skip(t.Title, "already_wanted")
			continue
		}
		want = append(want, t.Track)
	}
	s.wantSongs(ctx, user, sources, want, res)
	return m.Mix.Title, nil
}

// describeMixWant is the message for Want all.
func describeMixWant(res *wantResult, title string) string {
	if len(res.Added) == 0 {
		missing := 0
		for _, sk := range res.Skipped {
			if sk.Reason == "not_found" || sk.Reason == "failed" {
				missing++
			}
		}
		if missing == 0 {
			return fmt.Sprintf("Everything in %s is already in your library or on your Wanted list.", title)
		}
		return fmt.Sprintf("Couldn't find the songs in %s to download.", title)
	}
	return describeWant(res, title, title)
}
