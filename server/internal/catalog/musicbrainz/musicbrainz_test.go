package musicbrainz

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestArtistAndAlbum(t *testing.T) {
	var agents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agents = append(agents, r.UserAgent())
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/artist" && r.URL.Query().Get("query") != "":
			if r.URL.Query().Get("query") != `AC\/DC` {
				t.Errorf("query not escaped: %q", r.URL.Query().Get("query"))
			}
			_, _ = w.Write([]byte(`{"artists":[{"id":"m1","name":"AC/DC","score":100},{"id":"m2","name":"AC/DC Tribute","score":40}]}`))
		case r.URL.Path == "/artist/m1":
			_, _ = w.Write([]byte(`{"id":"m1","name":"AC/DC","disambiguation":"Australian hard rock band"}`))
		case r.URL.Path == "/release-group" && r.URL.Query().Get("artist") == "m1":
			_, _ = w.Write([]byte(`{"release-group-count":4,"release-groups":[
				{"id":"g1","title":"Back in Black","primary-type":"Album","first-release-date":"1980-07-25"},
				{"id":"g2","title":"Live","primary-type":"Album","secondary-types":["Live"],"first-release-date":"1992"},
				{"id":"g3","title":"Interview Disc","primary-type":"Other","secondary-types":["Interview"]},
				{"id":"g4","title":"Shot in the Dark","primary-type":"Single","first-release-date":"2020-10-07"}]}`))
		case r.URL.Path == "/release-group/g1":
			_, _ = w.Write([]byte(`{"id":"g1","title":"Back in Black","primary-type":"Album","first-release-date":"1980-07-25",
				"artist-credit":[{"name":"AC/DC","joinphrase":"","artist":{"id":"m1","name":"AC/DC"}}]}`))
		case r.URL.Path == "/release" && r.URL.Query().Get("release-group") == "g1":
			_, _ = w.Write([]byte(`{"releases":[
				{"id":"r1","status":"Official","date":"1980-07-25","media":[{"format":"12\" Vinyl","position":1,"tracks":[{"position":1,"title":"Hells Bells (vinyl)","length":312000}]}]},
				{"id":"r2","status":"Bootleg","date":"1979","media":[{"format":"CD","position":1,"tracks":[{"position":1,"title":"Bootleg","length":1000}]}]},
				{"id":"r3","status":"Official","date":"1987","media":[{"format":"CD","position":1,"tracks":[
					{"position":1,"title":"Hells Bells","length":312000,"recording":{"id":"rec1"}},
					{"position":2,"title":"Shoot to Thrill","length":317000,"recording":{"id":"rec2"}}]}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(Options{BaseURL: srv.URL, ArtURL: "https://caa.test"})
	c.client.Interval = 0
	ctx := context.Background()

	found, err := c.SearchArtists(ctx, "AC/DC", 5)
	if err != nil || len(found) != 1 || found[0].MBID != "m1" {
		t.Fatalf("search (unsure matches dropped) = %+v %v", found, err)
	}
	p, err := c.Artist(ctx, "m1")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Albums) != 3 || p.Albums[0].Title != "Shot in the Dark" || p.Albums[2].Title != "Back in Black" {
		t.Errorf("albums = %+v", p.Albums)
	}
	if p.Albums[1].Type != "live" || p.Albums[2].ArtURL != "https://caa.test/release-group/g1/front-250" || p.Albums[2].MBID != "g1" {
		t.Errorf("album fields = %+v", p.Albums)
	}

	al, err := c.Album(ctx, "g1")
	if err != nil {
		t.Fatal(err)
	}
	if al.Album.Artist != "AC/DC" || al.Album.ArtistRef != "catalog:musicbrainz:artist:m1" || *al.Album.Year != 1980 {
		t.Errorf("album = %+v", al.Album)
	}
	if len(al.Tracks) != 2 || al.Tracks[0].Title != "Hells Bells" || al.Tracks[1].DurationS != 317 || al.Tracks[0].MBID != "rec1" {
		t.Errorf("tracks (official CD over vinyl and bootleg) = %+v", al.Tracks)
	}
	for _, ua := range agents {
		if !strings.HasPrefix(ua, "myTunes/") || !strings.Contains(ua, "github.com/arlintdev/mytunes") {
			t.Errorf("User-Agent = %q", ua)
			break
		}
	}
}
