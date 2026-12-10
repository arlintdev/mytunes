package httpapi

import (
	"testing"

	"github.com/austinarlint/mytunes/server/internal/catalog"
)

func TestStationKeepsOutOtherCopiesOfASong(t *testing.T) {
	st := &station{played: map[int64]bool{}, songs: map[string]bool{}, keys: map[int64]string{
		1: catalog.SongKey("Evan Honer", "Jersey Giant w/ Julia DiGrazia"),
		2: catalog.SongKey("Evan Honer, Julia DiGrazia", "Jersey Giant"),
		3: catalog.SongKey("Evan Honer", "Delusional"),
	}}
	st.hand(1)
	if st.fresh(2) {
		t.Error("another copy of the song playing may be queued")
	}
	if !st.fresh(3) {
		t.Error("a different song by the same artist is kept out")
	}
	st.hand(3)
	// Going round again keeps the most recent out, with its copies.
	st.forgetAllButLast()
	if !st.fresh(1) || !st.fresh(2) || st.fresh(3) {
		t.Errorf("after going round: 1 %v, 2 %v, 3 %v; want 1 and 2 back, 3 out", st.fresh(1), st.fresh(2), st.fresh(3))
	}
}

func TestStationSubtitleNamesEachArtistOnce(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"Evan Honer", "Evan Honer, Julia DiGrazia", true},
		{"Evan Honer", "evan honer", true},
		{"Evan Honer", "Tyler Childers", false},
	} {
		if got := catalog.SameName(firstCredit(c.a), firstCredit(c.b)); got != c.same {
			t.Errorf("%q and %q: same = %v, want %v", c.a, c.b, got, c.same)
		}
	}
	if got := joinArtistNames([]string{"A", "B", "C"}, false); got != "A, B and C" {
		t.Errorf("joinArtistNames = %q", got)
	}
}
