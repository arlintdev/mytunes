package recommend

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/store"
)

func TestBuildGraphLinksSessionsAndPlaylists(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	plays := []store.Play{
		// User 1: one sitting of artists 1 and 2, then, two hours later, 3.
		{UserID: 1, ArtistID: 1, PlayedAt: t0},
		{UserID: 1, ArtistID: 2, PlayedAt: t0.Add(4 * time.Minute)},
		{UserID: 1, ArtistID: 1, PlayedAt: t0.Add(8 * time.Minute)},
		{UserID: 1, ArtistID: 3, PlayedAt: t0.Add(2 * time.Hour)},
		// User 2 plays 3 straight after user 1's last play: a different
		// person is a different sitting, however close in time.
		{UserID: 2, ArtistID: 4, PlayedAt: t0.Add(2*time.Hour + time.Minute)},
	}
	// A playlist holding 3 and 5.
	playlists := [][2]int64{{9, 3}, {9, 5}}

	g := buildGraph(plays, playlists, t0)
	if got := g.related[1]; !slices.Equal(got, []int64{2}) {
		t.Errorf("related[1] = %v, want [2]", got)
	}
	if got := g.related[3]; !slices.Equal(got, []int64{5}) {
		t.Errorf("related[3] = %v, want [5] (the playlist), not 1 or 4 (other sittings)", got)
	}
	if got := g.related[4]; len(got) != 0 {
		t.Errorf("related[4] = %v, want nothing: user 2's play is not user 1's sitting", got)
	}
}

// The most played artist in the house must not be everyone's nearest
// neighbour just because it is everywhere.
func TestBuildGraphNormalisesPopularArtists(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var plays []store.Play
	at := t0
	session := func(artists ...int64) {
		for _, a := range artists {
			plays = append(plays, store.Play{UserID: 1, ArtistID: a, PlayedAt: at})
			at = at.Add(time.Minute)
		}
		at = at.Add(3 * time.Hour)
	}
	// Artist 1 is in every session; 2 and 3 are always together.
	for i := int64(0); i < 6; i++ {
		session(1, 10+i)
	}
	session(1, 2, 3)
	session(2, 3)
	session(2, 3)

	g := buildGraph(plays, nil, at)
	if got := g.related[2]; len(got) == 0 || got[0] != 3 {
		t.Errorf("related[2] = %v, want 3 first, not the ubiquitous 1", got)
	}
}

func TestSameArtist(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"Radiohead", "radiohead", true},
		{"The Beatles", "Beatles", true},
		{"Radiohead - Topic", "Radiohead", true},
		{"Sigur Rós", "sigur rós", true},
		{"Radioheadz", "Radiohead", false},
		{"Portishead", "Radiohead", false},
		{"", "Radiohead", false},
	} {
		if got := sameArtist(tc.a, tc.b); got != tc.want {
			t.Errorf("sameArtist(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestWeightedSampleIsDistinctAndBounded(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	ids := []int64{1, 2, 3, 4, 5}
	w := []float64{1, 1, 1, 1, 100}
	hits := 0
	for range 200 {
		got := weightedSample(rng, ids, w, 2)
		if len(got) != 2 || got[0] == got[1] {
			t.Fatalf("weightedSample = %v, want 2 distinct", got)
		}
		if slices.Contains(got, 5) {
			hits++
		}
	}
	if hits < 190 {
		t.Errorf("the heavy item was picked %d/200 times, want nearly always", hits)
	}
	if got := weightedSample(rng, ids[:1], w[:1], 5); len(got) != 1 {
		t.Errorf("asking for more than there is = %v", got)
	}
}

func TestSpreadAlbumsAlternates(t *testing.T) {
	refs := []store.TrackRef{{ID: 1, AlbumID: 10}, {ID: 2, AlbumID: 10}, {ID: 3, AlbumID: 20}, {ID: 4, AlbumID: 20}}
	got := spreadAlbums(refs, []int64{1, 2, 3, 4}, rand.New(rand.NewPCG(3, 4)))
	if len(got) != 4 {
		t.Fatalf("spreadAlbums = %v", got)
	}
	album := map[int64]int64{1: 10, 2: 10, 3: 20, 4: 20}
	for i := 1; i < len(got); i++ {
		if album[got[i]] == album[got[i-1]] {
			t.Errorf("spreadAlbums = %v: two songs in a row from one album", got)
		}
	}
}

func TestPageOf(t *testing.T) {
	s := []int{1, 2, 3, 4, 5}
	if got := pageOf(s, store.Page{Limit: 2, Offset: 1}); !slices.Equal(got, []int{2, 3}) {
		t.Errorf("page = %v", got)
	}
	if got := pageOf(s, store.Page{Limit: 2, Offset: 9}); got != nil {
		t.Errorf("past the end = %v", got)
	}
	if got := pageOf(s, store.Page{}); len(got) != 5 {
		t.Errorf("default page = %v", got)
	}
}

func TestJoinNames(t *testing.T) {
	for n, want := range map[int]string{
		1: "A", 2: "A and B", 3: "A, B and C", 5: "A, B, C and more",
	} {
		if got := joinNames([]string{"A", "B", "C", "D", "E"}[:n]); got != want {
			t.Errorf("joinNames(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestTrackWeightFollowsSkipsPicksAndPlays(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	p := &profile{
		trackPlays: map[int64]int{2: 15},
		trackLast:  map[int64]time.Time{2: now.Add(-72 * time.Hour), 7: now.Add(-time.Hour)},
		favTracks:  map[int64]bool{5: true},
		trackSkips: map[int64]int{3: 1, 4: 4, 5: 6},
		trackPicks: map[int64]int{6: 5},
	}
	w := func(id int64) float64 { return p.trackWeight(id, now) }
	neutral := w(1)
	if neutral != 1 {
		t.Errorf("a song nothing is known about weighs %v, want 1", neutral)
	}
	if w(2) <= 4*neutral {
		t.Errorf("played 15 times: %v, want well above %v", w(2), neutral)
	}
	if w(6) <= 3*neutral {
		t.Errorf("picked 5 times: %v, want well above %v", w(6), neutral)
	}
	if !(w(3) < neutral && w(4) < w(3)) {
		t.Errorf("skipped once %v, four times %v: want each skip to lower it", w(3), w(4))
	}
	if w(5) >= neutral {
		t.Errorf("a favourite skipped six times weighs %v, want below an unknown song", w(5))
	}
	if w(7) >= neutral {
		t.Errorf("played an hour ago: %v, want held back", w(7))
	}

	// In a mix, a song skipped again and again rarely comes up.
	ids := []int64{1, 4}
	got := 0
	for i := range 2000 {
		rng := seededRand(int64(i), 1)
		if weightedSample(rng, ids, []float64{w(1), w(4)}, 1)[0] == 4 {
			got++
		}
	}
	if got > 300 {
		t.Errorf("a song skipped four times was picked first %d times in 2000 against an unknown one", got)
	}
}

func TestYourOwnSongsWeighMoreThanTheLibrary(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	p := &profile{
		trackPlays: map[int64]int{}, trackLast: map[int64]time.Time{},
		favTracks:  map[int64]bool{1: true},
		own:        map[int64]bool{1: true, 2: true},
		trackSkips: map[int64]int{}, trackPicks: map[int64]int{},
	}
	liked, listed, library := p.trackWeight(1, now), p.trackWeight(2, now), p.trackWeight(3, now)
	if !(liked > listed && listed > library) {
		t.Errorf("liked %v, in a playlist or requested %v, only in the library %v: want them in that order", liked, listed, library)
	}
}
