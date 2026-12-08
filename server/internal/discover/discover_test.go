package discover

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/catalog"
)

type fakeSource struct {
	similar map[string][]string
	popular map[string][]string
	calls   atomic.Int32
	fail    error
}

func (f *fakeSource) Similar(_ context.Context, name string) ([]catalog.Artist, error) {
	f.calls.Add(1)
	if f.fail != nil {
		return nil, f.fail
	}
	names, ok := f.similar[name]
	if !ok {
		return nil, catalog.ErrNotFound
	}
	var out []catalog.Artist
	for _, n := range names {
		out = append(out, catalog.Artist{Ref: "catalog:t:artist:" + n, Name: n})
	}
	return out, nil
}

func (f *fakeSource) Popular(_ context.Context, name string) ([]catalog.Track, error) {
	titles, ok := f.popular[name]
	if !ok {
		return nil, catalog.ErrNotFound
	}
	var out []catalog.Track
	for _, t := range titles {
		out = append(out, catalog.Track{Title: t}) // artist left out on purpose
	}
	return out, nil
}

func TestForLooksUpInTheBackgroundAndInterleavesSongs(t *testing.T) {
	src := &fakeSource{
		similar: map[string][]string{"Radiohead": {"Radiohead", "Portishead", "Björk", "Nobody Popular"}},
		popular: map[string][]string{
			"Portishead": {"Glory Box", "Roads", "Sour Times", "Wandering Star", "Mysterons"},
			"Björk":      {"Hyperballad", "Jóga"},
		},
	}
	f := New(src, nil)

	if _, settled := f.For("Radiohead"); settled {
		t.Fatal("settled before any lookup")
	}
	f.Wait()
	res, settled := f.For("radiohead") // the name is not case sensitive
	if !settled {
		t.Fatal("not settled after the lookup")
	}
	if len(res.Artists) != 3 || res.Artists[0].Name != "Portishead" {
		t.Errorf("artists = %+v, want the seed left out", res.Artists)
	}
	var got []string
	for _, s := range res.Songs {
		got = append(got, s.Artist+": "+s.Title)
	}
	want := []string{"Portishead: Glory Box", "Björk: Hyperballad", "Portishead: Roads", "Björk: Jóga", "Portishead: Sour Times", "Portishead: Wandering Star"}
	if len(got) != len(want) {
		t.Fatalf("songs = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("songs = %v, want %v", got, want)
		}
	}
	if src.calls.Load() != 1 {
		t.Errorf("looked up %d times, want once", src.calls.Load())
	}
}

func TestNotFoundIsCachedAndFailuresAreRetried(t *testing.T) {
	src := &fakeSource{similar: map[string][]string{}}
	f := New(src, nil)
	now := time.Now()
	f.now = func() time.Time { return now }

	f.For("Unknown Band")
	f.Wait()
	if res, settled := f.For("Unknown Band"); !settled || len(res.Artists) != 0 {
		t.Errorf("unknown artist = %+v, %v; want settled and empty", res, settled)
	}

	src.fail = errors.New("catalog down")
	f.For("Radiohead")
	f.Wait()
	if _, settled := f.For("Radiohead"); !settled {
		t.Error("a failure should settle for an hour, not be retried on every request")
	}
	now = now.Add(2 * time.Hour)
	src.fail = nil
	if _, settled := f.For("Radiohead"); settled {
		t.Error("a failure an hour old should be looked up again")
	}
	f.Wait()
}
