package lastfm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/catalog"
)

func TestNeedsAKey(t *testing.T) {
	c := New(Options{})
	if c.Configured() == "" {
		t.Error("no key, but reported ready")
	}
	if _, err := c.SearchArtists(context.Background(), "x", 1); !errors.Is(err, catalog.ErrNotConfigured) {
		t.Errorf("search without a key = %v", err)
	}
}

func TestArtistAndAlbum(t *testing.T) {
	star := "https://lastfm.freetls.fastly.net/i/u/300x300/2a96cbd8b46e442fc41c2b86b821562f.png"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("api_key") != "k" || q.Get("format") != "json" {
			t.Errorf("query = %v", q)
		}
		w.Header().Set("Content-Type", "application/json")
		switch q.Get("method") + "|" + q.Get("artist") + "|" + q.Get("album") {
		case "artist.getinfo|Radiohead|":
			_, _ = w.Write([]byte(`{"artist":{"name":"Radiohead","mbid":"m1","image":[{"#text":"` + star + `","size":"extralarge"}],
				"bio":{"summary":"Radiohead are an English rock band &amp; more. <a href=\"https://www.last.fm/music/Radiohead\">Read more on Last.fm</a>"},
				"similar":{"artist":[{"name":"Thom Yorke"}]}}}`))
		case "artist.gettoptracks|Radiohead|":
			_, _ = w.Write([]byte(`{"toptracks":{"track":[{"name":"Creep","duration":"239","mbid":"t1"}]}}`))
		case "artist.gettopalbums|Radiohead|":
			_, _ = w.Write([]byte(`{"topalbums":{"album":[{"name":"OK Computer","image":[{"#text":"https://img/okc.png","size":"extralarge"}]},{"name":"(null)"}]}}`))
		case "album.getinfo|Radiohead|Pablo Honey":
			_, _ = w.Write([]byte(`{"album":{"name":"Pablo Honey","artist":"Radiohead","image":[],
				"tracks":{"track":{"name":"Creep","duration":239,"@attr":{"rank":2}}},"wiki":{"published":"22 Feb 1993, 00:00"}}}`))
		default:
			_, _ = w.Write([]byte(`{"error":6,"message":"not found"}`))
		}
	}))
	defer srv.Close()
	c := New(Options{APIKey: "k", BaseURL: srv.URL})
	c.client.Interval = 0
	ctx := context.Background()

	p, err := c.Artist(ctx, "Radiohead")
	if err != nil {
		t.Fatal(err)
	}
	if p.Artist.ImageURL != "" {
		t.Errorf("kept the grey star: %q", p.Artist.ImageURL)
	}
	if p.Bio != "Radiohead are an English rock band & more." {
		t.Errorf("bio = %q", p.Bio)
	}
	if len(p.TopTracks) != 1 || p.TopTracks[0].DurationS != 239 || len(p.Related) != 1 || len(p.Albums) != 1 {
		t.Errorf("page = %+v", p)
	}

	r, _ := catalog.ParseRef(p.Albums[0].Ref)
	if v, _ := url.ParseQuery(r.ID); v.Get("artist") != "Radiohead" || v.Get("album") != "OK Computer" {
		t.Errorf("album ref = %q", p.Albums[0].Ref)
	}

	al, err := c.Album(ctx, url.Values{"artist": {"Radiohead"}, "album": {"Pablo Honey"}}.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if len(al.Tracks) != 1 || al.Tracks[0].Position != 2 || al.Album.Year == nil || *al.Album.Year != 1993 {
		t.Errorf("album (one track as an object) = %+v", al)
	}
	if _, err := c.Artist(ctx, "Nobody"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("unknown artist = %v", err)
	}
}
