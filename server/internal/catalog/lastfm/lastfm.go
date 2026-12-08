// Package lastfm is the Last.fm catalog: popular songs and similar artists
// from what Last.fm's listeners actually play, artist biographies, and each
// artist's best-known albums. It needs an API key (free from
// https://www.last.fm/api/account/create), set as MYTUNES_LASTFM_API_KEY.
//
// Last.fm identifies artists and albums by name, so its refs carry names.
package lastfm

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/catalog"
)

// Name is the catalog's id in refs and settings.
const Name = "lastfm"

// Options configures the catalog.
type Options struct {
	APIKey  string
	BaseURL string // default https://ws.audioscrobbler.com/2.0/; for tests
}

// Catalog talks to Last.fm.
type Catalog struct {
	key, base string
	client    *catalog.Client
}

// New returns the catalog. Last.fm asks for no more than five requests a
// second.
func New(opts Options) *Catalog {
	c := &Catalog{key: strings.TrimSpace(opts.APIKey), base: opts.BaseURL, client: catalog.NewClient(220 * time.Millisecond)}
	if c.base == "" {
		c.base = "https://ws.audioscrobbler.com/2.0/"
	}
	return c
}

func (c *Catalog) Name() string        { return Name }
func (c *Catalog) DisplayName() string { return "Last.fm" }
func (c *Catalog) Description() string {
	return "Popular songs and similar artists based on what Last.fm's listeners play, artist biographies, and best-known albums. Needs a free Last.fm API key. Artist names you search for are sent to last.fm."
}

// Fills says what this catalog can add to another catalog's artist page.
func (c *Catalog) Fills() catalog.Parts {
	return catalog.Parts{TopTracks: true, Related: true, Bio: true, Albums: true}
}

func (c *Catalog) Configured() string {
	if c.key == "" {
		return "set MYTUNES_LASTFM_API_KEY on the server (a free key from last.fm/api)"
	}
	return ""
}

func (c *Catalog) Healthy(ctx context.Context) error {
	var out json.RawMessage
	return c.call(ctx, url.Values{"method": {"artist.search"}, "artist": {"a"}, "limit": {"1"}}, &out)
}

// call runs one API method. Last.fm reports failure as {"error": n, "message"}.
func (c *Catalog) call(ctx context.Context, v url.Values, out any) error {
	if c.key == "" {
		return catalog.ErrNotConfigured
	}
	v.Set("api_key", c.key)
	v.Set("format", "json")
	var raw json.RawMessage
	if err := c.client.GetJSON(ctx, c.base+"?"+v.Encode(), &raw); err != nil {
		return err
	}
	var e struct {
		Error   int    `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &e)
	switch e.Error {
	case 0:
	case 6:
		return catalog.ErrNotFound
	case 10, 26:
		return fmt.Errorf("%w: %s", catalog.ErrNotConfigured, e.Message)
	default:
		return fmt.Errorf("%w: %s", catalog.ErrUnavailable, e.Message)
	}
	return json.Unmarshal(raw, out)
}

type image struct {
	URL  string `json:"#text"`
	Size string `json:"size"`
}

// bestImage picks the largest image that is not Last.fm's grey star, which it
// returns for every artist since it stopped serving artist photos.
func bestImage(imgs []image) string {
	best := ""
	for _, i := range imgs {
		if i.URL == "" || strings.Contains(i.URL, "2a96cbd8b46e442fc41c2b86b821562f") {
			continue
		}
		best = i.URL
		if i.Size == "extralarge" || i.Size == "mega" {
			break
		}
	}
	return best
}

type lfArtist struct {
	Name   string  `json:"name"`
	MBID   string  `json:"mbid"`
	Images []image `json:"image"`
}

func artist(a lfArtist) catalog.Artist {
	return catalog.Artist{
		Ref:      catalog.MakeRef(Name, catalog.KindArtist, a.Name),
		Name:     a.Name,
		MBID:     a.MBID,
		ImageURL: bestImage(a.Images),
	}
}

func albumRef(artist, title string) string {
	return catalog.MakeRef(Name, catalog.KindAlbum, url.Values{"artist": {artist}, "album": {title}}.Encode())
}

// SearchArtists finds artists by name.
func (c *Catalog) SearchArtists(ctx context.Context, q string, limit int) ([]catalog.Artist, error) {
	if strings.TrimSpace(q) == "" {
		return []catalog.Artist{}, nil
	}
	var out struct {
		Results struct {
			Matches struct {
				Artist []lfArtist `json:"artist"`
			} `json:"artistmatches"`
		} `json:"results"`
	}
	if err := c.call(ctx, url.Values{"method": {"artist.search"}, "artist": {q}, "limit": {strconv.Itoa(limit)}}, &out); err != nil {
		return nil, err
	}
	res := []catalog.Artist{}
	for _, a := range out.Results.Matches.Artist {
		res = append(res, artist(a))
	}
	return res, nil
}

var tags = regexp.MustCompile(`<[^>]*>`)

// cleanBio strips Last.fm's HTML and its "Read more on Last.fm" link.
func cleanBio(s string) string {
	if i := strings.Index(s, "<a href"); i >= 0 {
		s = s[:i]
	}
	s = html.UnescapeString(tags.ReplaceAllString(s, ""))
	return strings.TrimSpace(s)
}

// Artist loads the artist's bio, similar artists, popular songs and albums.
func (c *Catalog) Artist(ctx context.Context, id string) (catalog.ArtistPage, error) {
	var info struct {
		Artist struct {
			lfArtist
			Bio struct {
				Summary string `json:"summary"`
			} `json:"bio"`
			Similar struct {
				Artist []lfArtist `json:"artist"`
			} `json:"similar"`
		} `json:"artist"`
	}
	if err := c.call(ctx, url.Values{"method": {"artist.getinfo"}, "artist": {id}, "autocorrect": {"1"}}, &info); err != nil {
		return catalog.ArtistPage{}, err
	}
	a := artist(info.Artist.lfArtist)
	page := catalog.ArtistPage{Artist: a, Bio: cleanBio(info.Artist.Bio.Summary), TopTracks: []catalog.Track{}, Albums: []catalog.Album{}, Related: []catalog.Artist{}}
	for _, s := range info.Artist.Similar.Artist {
		page.Related = append(page.Related, artist(s))
	}

	var top struct {
		TopTracks struct {
			Track []struct {
				Name     string `json:"name"`
				Duration string `json:"duration"`
				MBID     string `json:"mbid"`
			} `json:"track"`
		} `json:"toptracks"`
	}
	if err := c.call(ctx, url.Values{"method": {"artist.gettoptracks"}, "artist": {a.Name}, "limit": {"10"}}, &top); err == nil {
		for _, t := range top.TopTracks.Track {
			d, _ := strconv.Atoi(t.Duration)
			page.TopTracks = append(page.TopTracks, catalog.Track{Title: t.Name, Artist: a.Name, DurationS: d, MBID: t.MBID})
		}
	}

	var albums struct {
		TopAlbums struct {
			Album []struct {
				Name   string  `json:"name"`
				MBID   string  `json:"mbid"`
				Images []image `json:"image"`
			} `json:"album"`
		} `json:"topalbums"`
	}
	if err := c.call(ctx, url.Values{"method": {"artist.gettopalbums"}, "artist": {a.Name}, "limit": {"30"}}, &albums); err == nil {
		for _, al := range albums.TopAlbums.Album {
			if al.Name == "" || al.Name == "(null)" {
				continue
			}
			page.Albums = append(page.Albums, catalog.Album{
				Ref: albumRef(a.Name, al.Name), Title: al.Name, Artist: a.Name, ArtistRef: a.Ref,
				Type: "album", ArtURL: bestImage(al.Images), MBID: al.MBID,
			})
		}
	}
	return page, nil
}

// Album loads an album and its songs. id is the url-encoded artist and title.
func (c *Catalog) Album(ctx context.Context, id string) (catalog.AlbumPage, error) {
	v, err := url.ParseQuery(id)
	if err != nil || v.Get("artist") == "" || v.Get("album") == "" {
		return catalog.AlbumPage{}, catalog.ErrNotFound
	}
	var out struct {
		Album struct {
			Name   string  `json:"name"`
			Artist string  `json:"artist"`
			MBID   string  `json:"mbid"`
			Images []image `json:"image"`
			Tracks struct {
				Track json.RawMessage `json:"track"`
			} `json:"tracks"`
			Wiki struct {
				Published string `json:"published"`
			} `json:"wiki"`
		} `json:"album"`
	}
	if err := c.call(ctx, url.Values{"method": {"album.getinfo"}, "artist": {v.Get("artist")}, "album": {v.Get("album")}, "autocorrect": {"1"}}, &out); err != nil {
		return catalog.AlbumPage{}, err
	}
	al := out.Album
	page := catalog.AlbumPage{
		Album: catalog.Album{
			Ref: albumRef(al.Artist, al.Name), Title: al.Name, Artist: al.Artist,
			ArtistRef: catalog.MakeRef(Name, catalog.KindArtist, al.Artist),
			Type:      "album", ArtURL: bestImage(al.Images), MBID: al.MBID, Year: yearOf(al.Wiki.Published),
		},
		Tracks: []catalog.Track{},
	}
	type lfTrack struct {
		Name     string `json:"name"`
		Duration *int   `json:"duration"`
		Attr     struct {
			Rank int `json:"rank"`
		} `json:"@attr"`
	}
	// One track comes back as an object, several as a list.
	var list []lfTrack
	if err := json.Unmarshal(al.Tracks.Track, &list); err != nil {
		var one lfTrack
		if json.Unmarshal(al.Tracks.Track, &one) == nil && one.Name != "" {
			list = []lfTrack{one}
		}
	}
	for i, t := range list {
		d := 0
		if t.Duration != nil {
			d = *t.Duration
		}
		pos := t.Attr.Rank
		if pos == 0 {
			pos = i + 1
		}
		page.Tracks = append(page.Tracks, catalog.Track{
			Title: t.Name, Artist: al.Artist, Album: al.Name, AlbumRef: page.Album.Ref,
			ArtURL: page.Album.ArtURL, DurationS: d, Position: pos,
		})
	}
	page.Album.TrackCount = len(page.Tracks)
	return page, nil
}

// yearOf reads the year out of Last.fm's "10 Oct 2007, 00:00".
func yearOf(s string) *int {
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' }) {
		if len(f) == 4 {
			if y, err := strconv.Atoi(f); err == nil && y > 1000 {
				return &y
			}
		}
	}
	return nil
}
