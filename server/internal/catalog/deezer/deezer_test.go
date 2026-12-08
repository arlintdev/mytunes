package deezer

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/catalog"
)

func server(t *testing.T, routes map[string]string) *Catalog {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := routes[r.URL.Path]
		if !ok {
			body = `{"error":{"type":"DataException","message":"no data","code":800}}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c := New(Options{BaseURL: srv.URL})
	c.client.Interval = 0
	return c
}

func TestArtistPage(t *testing.T) {
	c := server(t, map[string]string{
		"/search/artist": `{"data":[{"id":399,"name":"Radiohead","picture_xl":"https://cdn/rh.jpg","nb_fan":4000000}]}`,
		"/artist/399":    `{"id":399,"name":"Radiohead","picture_xl":"https://cdn/rh.jpg","nb_fan":4000000}`,
		"/artist/399/top": `{"data":[{"title":"Creep","duration":238,"artist":{"name":"Radiohead"},
			"album":{"id":7,"title":"Pablo Honey","cover_medium":"https://cdn/ph.jpg"}}]}`,
		"/artist/399/albums": `{"data":[
			{"id":2,"title":"In Rainbows","release_date":"2007-10-10","record_type":"album","cover_medium":"https://cdn/ir.jpg"},
			{"id":3,"title":"In Rainbows","release_date":"2007-12-31","record_type":"album"},
			{"id":4,"title":"Burn the Witch","release_date":"2016-05-03","record_type":"single"},
			{"id":5,"title":"TKOL RMX","release_date":"2011-09-19","record_type":"compile"}]}`,
		"/artist/399/related": `{"data":[{"id":1,"name":"Portishead","picture_xl":"https://cdn/images/artist//1000x1000.jpg"}]}`,
		"/album/2": `{"id":2,"title":"In Rainbows","release_date":"2007-10-10","record_type":"album","cover_xl":"https://cdn/ir-xl.jpg",
			"artist":{"id":399,"name":"Radiohead"},"tracks":{"data":[{"title":"15 Step","duration":237},{"title":"Bodysnatchers","duration":242}]}}`,
	})
	ctx := context.Background()

	found, err := c.SearchArtists(ctx, "radiohead", 5)
	if err != nil || len(found) != 1 || found[0].Ref != "catalog:deezer:artist:399" || found[0].Fans != 4000000 {
		t.Fatalf("search = %+v %v", found, err)
	}
	p, err := c.Artist(ctx, "399")
	if err != nil {
		t.Fatal(err)
	}
	if p.Artist.ImageURL != "https://cdn/rh.jpg" || len(p.TopTracks) != 1 || p.TopTracks[0].AlbumRef != "catalog:deezer:album:7" {
		t.Errorf("page = %+v", p)
	}
	if len(p.Albums) != 3 || p.Albums[0].Title != "Burn the Witch" || p.Albums[0].Type != "single" {
		t.Errorf("albums (newest first, one edition each) = %+v", p.Albums)
	}
	types := map[string]string{}
	for _, a := range p.Albums {
		types[a.Title] = a.Type
	}
	if types["TKOL RMX"] != "compilation" {
		t.Errorf("types = %v", types)
	}
	if len(p.Related) != 1 || p.Related[0].ImageURL != "" {
		t.Errorf("the placeholder photo was kept: %+v", p.Related)
	}

	al, err := c.Album(ctx, "2")
	if err != nil || len(al.Tracks) != 2 || al.Tracks[1].Position != 2 || al.Album.ArtURL != "https://cdn/ir-xl.jpg" || al.Album.ArtistRef != "catalog:deezer:artist:399" {
		t.Errorf("album = %+v %v", al, err)
	}
	if _, err := c.Album(ctx, "99"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("missing album = %v", err)
	}
	if _, err := c.Artist(ctx, "not-a-number"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("bad id = %v", err)
	}
}

func TestQuotaIsUnavailable(t *testing.T) {
	c := server(t, map[string]string{
		"/search/artist": `{"error":{"type":"Exception","message":"Quota limit exceeded","code":4}}`,
	})
	if _, err := c.SearchArtists(context.Background(), "x", 5); !errors.Is(err, catalog.ErrUnavailable) {
		t.Errorf("quota = %v", err)
	}
}
