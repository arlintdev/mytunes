// Package musicbrainz is the MusicBrainz catalog: the open music database,
// with album covers from the Cover Art Archive.
//
// It has the most complete discographies of any catalog here, and its ids are
// the ones Lidarr files music under, so an album wanted from it reaches Lidarr
// exactly rather than by a search. It has no artist photos, popular songs or
// similar artists; another enabled catalog fills those in.
//
// MusicBrainz asks for at most one request a second and a User-Agent naming
// the application, and both are kept.
package musicbrainz

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/catalog"
)

// Name is the catalog's id in refs and settings.
const Name = "musicbrainz"

// Options configures the catalog. Both URLs are for tests.
type Options struct {
	BaseURL string // default https://musicbrainz.org/ws/2
	ArtURL  string // default https://coverartarchive.org
}

// Catalog talks to MusicBrainz.
type Catalog struct {
	base, art string
	client    *catalog.Client
}

// New returns the catalog.
func New(opts Options) *Catalog {
	c := &Catalog{base: opts.BaseURL, art: opts.ArtURL, client: catalog.NewClient(1100 * time.Millisecond)}
	if c.base == "" {
		c.base = "https://musicbrainz.org/ws/2"
	}
	if c.art == "" {
		c.art = "https://coverartarchive.org"
	}
	c.base = strings.TrimRight(c.base, "/")
	c.art = strings.TrimRight(c.art, "/")
	return c
}

func (c *Catalog) Name() string        { return Name }
func (c *Catalog) DisplayName() string { return "MusicBrainz" }
func (c *Catalog) Description() string {
	return "Complete discographies (albums, EPs and singles with their songs) from the open MusicBrainz database, with covers from the Cover Art Archive. Albums wanted from it reach Lidarr by exact id. Artist names you search for are sent to musicbrainz.org."
}

// Fills says what this catalog can add to another catalog's artist page.
func (c *Catalog) Fills() catalog.Parts { return catalog.Parts{Albums: true} }

func (c *Catalog) Configured() string { return "" }

func (c *Catalog) Healthy(ctx context.Context) error {
	var out struct{}
	return c.client.GetJSON(ctx, c.base+"/artist?limit=1&fmt=json&query=a", &out)
}

type mbArtist struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Disambiguation string `json:"disambiguation"`
	Score          int    `json:"score"`
}

func (c *Catalog) artist(a mbArtist) catalog.Artist {
	return catalog.Artist{
		Ref:            catalog.MakeRef(Name, catalog.KindArtist, a.ID),
		Name:           a.Name,
		Disambiguation: a.Disambiguation,
		MBID:           a.ID,
	}
}

// SearchArtists finds artists by name. MusicBrainz scores fuzzy matches; ones
// it is unsure of are left out.
func (c *Catalog) SearchArtists(ctx context.Context, q string, limit int) ([]catalog.Artist, error) {
	if strings.TrimSpace(q) == "" {
		return []catalog.Artist{}, nil
	}
	var out struct {
		Artists []mbArtist `json:"artists"`
	}
	u := fmt.Sprintf("%s/artist?fmt=json&limit=%d&query=%s", c.base, limit, url.QueryEscape(escapeLucene(q)))
	if err := c.client.GetJSON(ctx, u, &out); err != nil {
		return nil, err
	}
	res := []catalog.Artist{}
	for _, a := range out.Artists {
		if a.Score < 60 && len(res) > 0 {
			continue
		}
		res = append(res, c.artist(a))
	}
	return res, nil
}

type releaseGroup struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	PrimaryType    string   `json:"primary-type"`
	SecondaryTypes []string `json:"secondary-types"`
	FirstRelease   string   `json:"first-release-date"`
	ArtistCredit   []credit `json:"artist-credit"`
}

type credit struct {
	Name       string   `json:"name"`
	JoinPhrase string   `json:"joinphrase"`
	Artist     mbArtist `json:"artist"`
}

func creditName(cs []credit) string {
	var b strings.Builder
	for _, c := range cs {
		b.WriteString(c.Name)
		b.WriteString(c.JoinPhrase)
	}
	return b.String()
}

// kindOf maps MusicBrainz's release-group types to the catalog's, and drops
// what does not belong on an artist page (interviews, audiobooks, DJ mixes).
func kindOf(rg releaseGroup) (string, bool) {
	for _, s := range rg.SecondaryTypes {
		switch strings.ToLower(s) {
		case "interview", "audiobook", "spokenword", "audio drama", "dj-mix", "mixtape/street", "demo", "field recording":
			return "", false
		case "live":
			return "live", true
		case "compilation", "remix":
			return "compilation", true
		}
	}
	switch strings.ToLower(rg.PrimaryType) {
	case "album":
		return "album", true
	case "ep":
		return "ep", true
	case "single":
		return "single", true
	}
	return "", false
}

func (c *Catalog) album(rg releaseGroup, artist string, artistRef string) catalog.Album {
	kind, _ := kindOf(rg)
	return catalog.Album{
		Ref:       catalog.MakeRef(Name, catalog.KindAlbum, rg.ID),
		Title:     rg.Title,
		Artist:    artist,
		ArtistRef: artistRef,
		Year:      year(rg.FirstRelease),
		Type:      kind,
		ArtURL:    c.art + "/release-group/" + rg.ID + "/front-250",
		MBID:      rg.ID,
	}
}

// Artist loads an artist and their discography, newest first.
func (c *Catalog) Artist(ctx context.Context, id string) (catalog.ArtistPage, error) {
	var a mbArtist
	if err := c.client.GetJSON(ctx, fmt.Sprintf("%s/artist/%s?fmt=json", c.base, url.PathEscape(id)), &a); err != nil {
		return catalog.ArtistPage{}, err
	}
	page := catalog.ArtistPage{Artist: c.artist(a), TopTracks: []catalog.Track{}, Albums: []catalog.Album{}, Related: []catalog.Artist{}}

	var groups []releaseGroup
	for offset := 0; offset < 300; offset += 100 {
		var out struct {
			Groups []releaseGroup `json:"release-groups"`
			Count  int            `json:"release-group-count"`
		}
		u := fmt.Sprintf("%s/release-group?fmt=json&limit=100&offset=%d&artist=%s", c.base, offset, url.QueryEscape(id))
		if err := c.client.GetJSON(ctx, u, &out); err != nil {
			if offset == 0 {
				return catalog.ArtistPage{}, err
			}
			break
		}
		groups = append(groups, out.Groups...)
		if offset+100 >= out.Count {
			break
		}
	}
	for _, rg := range groups {
		if _, ok := kindOf(rg); !ok {
			continue
		}
		page.Albums = append(page.Albums, c.album(rg, a.Name, page.Artist.Ref))
	}
	sort.SliceStable(page.Albums, func(i, j int) bool { return later(page.Albums[i].Year, page.Albums[j].Year) })
	return page, nil
}

type mbRelease struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Date   string `json:"date"`
	Media  []struct {
		Format   string `json:"format"`
		Position int    `json:"position"`
		Tracks   []struct {
			Position  int    `json:"position"`
			Title     string `json:"title"`
			Length    int    `json:"length"`
			Recording struct {
				ID string `json:"id"`
			} `json:"recording"`
			ArtistCredit []credit `json:"artist-credit"`
		} `json:"tracks"`
	} `json:"media"`
}

// Album loads a release group and the songs of its most typical release: the
// earliest official one, digital or CD before vinyl and cassette.
func (c *Catalog) Album(ctx context.Context, id string) (catalog.AlbumPage, error) {
	var rg releaseGroup
	if err := c.client.GetJSON(ctx, fmt.Sprintf("%s/release-group/%s?fmt=json&inc=artist-credits", c.base, url.PathEscape(id)), &rg); err != nil {
		return catalog.AlbumPage{}, err
	}
	artist := creditName(rg.ArtistCredit)
	artistRef := ""
	if len(rg.ArtistCredit) > 0 && rg.ArtistCredit[0].Artist.ID != "" {
		artistRef = catalog.MakeRef(Name, catalog.KindArtist, rg.ArtistCredit[0].Artist.ID)
	}
	page := catalog.AlbumPage{Album: c.album(rg, artist, artistRef), Tracks: []catalog.Track{}}
	page.Album.ArtURL = c.art + "/release-group/" + rg.ID + "/front-500"

	var out struct {
		Releases []mbRelease `json:"releases"`
	}
	u := fmt.Sprintf("%s/release?fmt=json&limit=50&inc=recordings+artist-credits&release-group=%s", c.base, url.QueryEscape(id))
	if err := c.client.GetJSON(ctx, u, &out); err != nil {
		return page, nil // the album without its songs is still worth showing
	}
	best := pickRelease(out.Releases)
	if best == nil {
		return page, nil
	}
	for _, m := range best.Media {
		for _, t := range m.Tracks {
			name := creditName(t.ArtistCredit)
			if name == "" {
				name = artist
			}
			page.Tracks = append(page.Tracks, catalog.Track{
				Title: t.Title, Artist: name, Album: rg.Title, AlbumRef: page.Album.Ref,
				DurationS: t.Length / 1000, Disc: m.Position, Position: t.Position, MBID: t.Recording.ID,
			})
		}
	}
	page.Album.TrackCount = len(page.Tracks)
	return page, nil
}

func pickRelease(rs []mbRelease) *mbRelease {
	rank := func(r mbRelease) (int, string) {
		score := 0
		if !strings.EqualFold(r.Status, "official") {
			score += 10
		}
		for _, m := range r.Media {
			f := strings.ToLower(m.Format)
			if f != "digital media" && !strings.Contains(f, "cd") {
				score += 3
				break
			}
		}
		date := r.Date
		if date == "" {
			date = "9999"
		}
		return score, date
	}
	var best *mbRelease
	for i := range rs {
		r := &rs[i]
		n := 0
		for _, m := range r.Media {
			n += len(m.Tracks)
		}
		if n == 0 {
			continue
		}
		if best == nil {
			best = r
			continue
		}
		s1, d1 := rank(*r)
		s2, d2 := rank(*best)
		if s1 < s2 || (s1 == s2 && d1 < d2) {
			best = r
		}
	}
	return best
}

// escapeLucene quotes a free-text query for MusicBrainz's search syntax.
func escapeLucene(q string) string {
	var b strings.Builder
	for _, r := range q {
		if strings.ContainsRune(`+-&|!(){}[]^"~*?:\/`, r) {
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func year(date string) *int {
	if len(date) < 4 {
		return nil
	}
	y, err := strconv.Atoi(date[:4])
	if err != nil || y < 1000 {
		return nil
	}
	return &y
}

func later(a, b *int) bool {
	switch {
	case a == nil:
		return false
	case b == nil:
		return true
	}
	return *a > *b
}
