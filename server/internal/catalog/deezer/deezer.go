// Package deezer is the Deezer catalog, from Deezer's public API: artist
// photos, popular songs, albums and singles, and related artists. It needs no
// account or key.
package deezer

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/catalog"
)

// Name is the catalog's id in refs and settings.
const Name = "deezer"

// Options configures the catalog. BaseURL is for tests.
type Options struct {
	BaseURL string // default https://api.deezer.com
}

// Catalog talks to Deezer.
type Catalog struct {
	base   string
	client *catalog.Client
}

// New returns the catalog. Deezer allows 50 requests in 5 seconds.
func New(opts Options) *Catalog {
	c := &Catalog{base: strings.TrimRight(opts.BaseURL, "/"), client: catalog.NewClient(120 * time.Millisecond)}
	if c.base == "" {
		c.base = "https://api.deezer.com"
	}
	return c
}

func (c *Catalog) Name() string        { return Name }
func (c *Catalog) DisplayName() string { return "Deezer" }
func (c *Catalog) Description() string {
	return "Artist photos, popular songs, albums and singles, and related artists, from Deezer's public catalog. No account needed. Artist names you search for are sent to deezer.com."
}

// Fills says what this catalog can add to another catalog's artist page.
func (c *Catalog) Fills() catalog.Parts {
	return catalog.Parts{Image: true, TopTracks: true, Related: true, Albums: true}
}

func (c *Catalog) Configured() string { return "" }

func (c *Catalog) Healthy(ctx context.Context) error {
	var out struct {
		apiError
	}
	if err := c.get(ctx, "/search/artist?limit=1&q=a", &out); err != nil {
		return err
	}
	return out.err()
}

// apiError is how Deezer reports failure: HTTP 200 with an error object.
type apiError struct {
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Code    int    `json:"code"`
	} `json:"error"`
}

func (e apiError) err() error {
	if e.Error == nil {
		return nil
	}
	if e.Error.Code == 800 || e.Error.Type == "DataException" {
		return catalog.ErrNotFound
	}
	return fmt.Errorf("%w: %s", catalog.ErrUnavailable, e.Error.Message)
}

type errorer interface{ err() error }

func (c *Catalog) get(ctx context.Context, path string, out errorer) error {
	if err := c.client.GetJSON(ctx, c.base+path, out); err != nil {
		return err
	}
	return out.err()
}

type dzArtist struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	PictureM string `json:"picture_medium"`
	PictureX string `json:"picture_xl"`
	Fans     int    `json:"nb_fan"`
}

func (c *Catalog) artist(a dzArtist) catalog.Artist {
	img := a.PictureX
	if img == "" {
		img = a.PictureM
	}
	if isPlaceholder(img) {
		img = ""
	}
	return catalog.Artist{
		Ref:      catalog.MakeRef(Name, catalog.KindArtist, strconv.FormatInt(a.ID, 10)),
		Name:     a.Name,
		ImageURL: img,
		Fans:     a.Fans,
	}
}

// isPlaceholder spots Deezer's grey silhouette, which it returns for artists
// with no photo. Showing it is worse than showing nothing.
func isPlaceholder(u string) bool {
	return u == "" || strings.Contains(u, "/artist//") || strings.Contains(u, "/images/artist/d41d8cd98f00b204e9800998ecf8427e")
}

// SearchArtists finds artists by name, most followed first.
func (c *Catalog) SearchArtists(ctx context.Context, q string, limit int) ([]catalog.Artist, error) {
	if strings.TrimSpace(q) == "" {
		return []catalog.Artist{}, nil
	}
	var out struct {
		apiError
		Data []dzArtist `json:"data"`
	}
	if err := c.get(ctx, fmt.Sprintf("/search/artist?limit=%d&q=%s", limit, url.QueryEscape(q)), &out); err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			return []catalog.Artist{}, nil
		}
		return nil, err
	}
	res := make([]catalog.Artist, 0, len(out.Data))
	for _, a := range out.Data {
		res = append(res, c.artist(a))
	}
	return res, nil
}

type dzAlbum struct {
	ID          int64    `json:"id"`
	Title       string   `json:"title"`
	CoverM      string   `json:"cover_medium"`
	CoverX      string   `json:"cover_xl"`
	ReleaseDate string   `json:"release_date"`
	RecordType  string   `json:"record_type"`
	NbTracks    int      `json:"nb_tracks"`
	Artist      dzArtist `json:"artist"`
}

type dzTrack struct {
	Title    string   `json:"title"`
	Duration int      `json:"duration"`
	Position int      `json:"track_position"`
	Disc     int      `json:"disk_number"`
	Artist   dzArtist `json:"artist"`
	Album    dzAlbum  `json:"album"`
}

func albumType(rt string) string {
	switch strings.ToLower(rt) {
	case "single":
		return "single"
	case "ep":
		return "ep"
	case "compile":
		return "compilation"
	}
	return "album"
}

func (c *Catalog) album(a dzAlbum, artist catalog.Artist) catalog.Album {
	return catalog.Album{
		Ref:        catalog.MakeRef(Name, catalog.KindAlbum, strconv.FormatInt(a.ID, 10)),
		Title:      a.Title,
		Artist:     artist.Name,
		ArtistRef:  artist.Ref,
		Year:       year(a.ReleaseDate),
		Type:       albumType(a.RecordType),
		ArtURL:     a.CoverM,
		TrackCount: a.NbTracks,
	}
}

// Artist loads an artist's photo, popular songs, releases and related artists.
func (c *Catalog) Artist(ctx context.Context, id string) (catalog.ArtistPage, error) {
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return catalog.ArtistPage{}, catalog.ErrNotFound
	}
	var a struct {
		apiError
		dzArtist
	}
	if err := c.get(ctx, "/artist/"+id, &a); err != nil {
		return catalog.ArtistPage{}, err
	}
	artist := c.artist(a.dzArtist)
	page := catalog.ArtistPage{Artist: artist, TopTracks: []catalog.Track{}, Albums: []catalog.Album{}, Related: []catalog.Artist{}}

	var top struct {
		apiError
		Data []dzTrack `json:"data"`
	}
	if err := c.get(ctx, "/artist/"+id+"/top?limit=10", &top); err == nil {
		for _, t := range top.Data {
			page.TopTracks = append(page.TopTracks, catalog.Track{
				Title: t.Title, Artist: nameOr(t.Artist.Name, artist.Name), Album: t.Album.Title,
				AlbumRef: catalog.MakeRef(Name, catalog.KindAlbum, strconv.FormatInt(t.Album.ID, 10)),
				ArtURL:   t.Album.CoverM, DurationS: t.Duration,
			})
		}
	}

	var albums struct {
		apiError
		Data []dzAlbum `json:"data"`
	}
	if err := c.get(ctx, "/artist/"+id+"/albums?limit=200", &albums); err == nil {
		seen := map[string]bool{}
		for _, al := range albums.Data {
			// Deezer lists the same release once per edition (explicit and
			// clean, deluxe re-releases). The first, newest, is kept.
			key := albumType(al.RecordType) + "|" + catalog.Normalize(al.Title)
			if seen[key] {
				continue
			}
			seen[key] = true
			page.Albums = append(page.Albums, c.album(al, artist))
		}
		sort.SliceStable(page.Albums, func(i, j int) bool { return later(page.Albums[i].Year, page.Albums[j].Year) })
	}

	var rel struct {
		apiError
		Data []dzArtist `json:"data"`
	}
	if err := c.get(ctx, "/artist/"+id+"/related?limit=12", &rel); err == nil {
		for _, r := range rel.Data {
			page.Related = append(page.Related, c.artist(r))
		}
	}
	return page, nil
}

// Album loads an album and its songs.
func (c *Catalog) Album(ctx context.Context, id string) (catalog.AlbumPage, error) {
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return catalog.AlbumPage{}, catalog.ErrNotFound
	}
	var a struct {
		apiError
		dzAlbum
		Tracks struct {
			Data []dzTrack `json:"data"`
		} `json:"tracks"`
	}
	if err := c.get(ctx, "/album/"+id, &a); err != nil {
		return catalog.AlbumPage{}, err
	}
	artist := c.artist(a.Artist)
	al := c.album(a.dzAlbum, artist)
	if a.CoverX != "" {
		al.ArtURL = a.CoverX
	}
	page := catalog.AlbumPage{Album: al, Tracks: []catalog.Track{}}
	for i, t := range a.Tracks.Data {
		pos := t.Position
		if pos == 0 {
			pos = i + 1
		}
		page.Tracks = append(page.Tracks, catalog.Track{
			Title: t.Title, Artist: nameOr(t.Artist.Name, artist.Name), Album: a.Title, AlbumRef: al.Ref,
			ArtURL: a.CoverM, DurationS: t.Duration, Disc: t.Disc, Position: pos,
		})
	}
	page.Album.TrackCount = len(page.Tracks)
	return page, nil
}

func nameOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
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
