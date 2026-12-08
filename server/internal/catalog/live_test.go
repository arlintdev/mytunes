package catalog_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/catalog"
	"github.com/austinarlint/mytunes/server/internal/catalog/deezer"
	"github.com/austinarlint/mytunes/server/internal/catalog/lastfm"
	"github.com/austinarlint/mytunes/server/internal/catalog/musicbrainz"
)

// TestLive asks the real services, so it runs only when asked:
//
//	MYTUNES_LIVE_CATALOG=1 go test ./internal/catalog -run Live -v
//
// It is how the response shapes the plugins decode were checked against the
// services themselves rather than against fixtures written from memory.
func TestLive(t *testing.T) {
	if os.Getenv("MYTUNES_LIVE_CATALOG") == "" {
		t.Skip("set MYTUNES_LIVE_CATALOG=1 to query MusicBrainz, Deezer and Last.fm")
	}
	cats := []catalog.Catalog{musicbrainz.New(musicbrainz.Options{}), deezer.New(deezer.Options{})}
	if k := os.Getenv("MYTUNES_LASTFM_API_KEY"); k != "" {
		cats = append(cats, lastfm.New(lastfm.Options{APIKey: k}))
	}
	for _, c := range cats {
		t.Run(c.Name(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			found, err := c.SearchArtists(ctx, "Radiohead", 5)
			if err != nil || len(found) == 0 {
				t.Fatalf("search: %v %v", found, err)
			}
			t.Logf("search: %+v", found[0])
			r, _ := catalog.ParseRef(found[0].Ref)
			page, err := c.Artist(ctx, r.ID)
			if err != nil {
				t.Fatalf("artist: %v", err)
			}
			t.Logf("artist: %s image=%q bio=%d chars top=%d albums=%d related=%d",
				page.Artist.Name, page.Artist.ImageURL, len(page.Bio), len(page.TopTracks), len(page.Albums), len(page.Related))
			if len(page.Albums) == 0 {
				t.Fatal("no albums")
			}
			for i, a := range page.Albums {
				if i < 4 {
					y := 0
					if a.Year != nil {
						y = *a.Year
					}
					t.Logf("  %s %q %d %s", a.Type, a.Title, y, a.ArtURL)
				}
			}
			var pick catalog.Album
			for _, a := range page.Albums {
				if catalog.Normalize(a.Title) == "ok computer" {
					pick = a
					break
				}
			}
			if pick.Ref == "" {
				pick = page.Albums[0]
			}
			ar, _ := catalog.ParseRef(pick.Ref)
			al, err := c.Album(ctx, ar.ID)
			if err != nil {
				t.Fatalf("album: %v", err)
			}
			t.Logf("album: %q by %q, %d tracks, art %q, artist ref %q", al.Album.Title, al.Album.Artist, len(al.Tracks), al.Album.ArtURL, al.Album.ArtistRef)
			if len(al.Tracks) > 0 {
				t.Logf("  first: %+v", al.Tracks[0])
			}
		})
	}
}
