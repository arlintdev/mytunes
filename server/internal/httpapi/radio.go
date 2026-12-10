package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/catalog"
	"github.com/austinarlint/mytunes/server/internal/model"
)

// Radio (docs/API.md §22): started on a song or an artist, a station keeps
// the app's queue a set number of songs ahead for as long as it plays. Each
// time the app asks, the station hands out songs by the artist it started on
// and artists like them. Library songs fill the queue straight away; in the
// background the station also wants a few recommended songs the library
// lacks, and each one joins the queue on the next ask after it has
// downloaded.
//
// Stations live in memory. One that is not asked for a while is forgotten,
// and a restart forgets them all; an app that gets a 404 starts a new one on
// the song it is playing.

const (
	// radioAhead is how many songs a station keeps queued after the one
	// playing.
	radioAhead = 10
	// radioRelated is how many library artists the household plays
	// alongside the seed a station starts with, and radioWiden how many it
	// may grow to once it has played through them.
	radioRelated = 6
	radioWiden   = 16
	// radioInFlight is how many downloads a station has going at once.
	radioInFlight = 2
	// A station starts radioFirstDownloads downloads, then one more for
	// every radioSongsPerDownload songs it hands out, up to
	// radioDownloadsMax.
	radioFirstDownloads   = 2
	radioSongsPerDownload = 2
	radioDownloadsMax     = 100
	// radioRemember is how many of the songs it has handed out a station
	// keeps out of the queue when it starts going round again.
	radioRemember = 30
	// radioIdle is how long a station lives without being asked, and
	// radioPerUser how many one account can have.
	radioIdle    = 12 * time.Hour
	radioPerUser = 8
	// radioWantTimeout bounds one background search for a song to want.
	radioWantTimeout = 2 * time.Minute
)

// radioStation is what an app sees of a station.
type radioStation struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Subtitle string   `json:"subtitle"`
	ArtURLs  []string `json:"art_urls"`
	// SeedTrackID and SeedArtistID are what it was started on: the track,
	// when it was a song, and that song's artist.
	SeedTrackID  *int64 `json:"seed_track_id"`
	SeedArtistID int64  `json:"seed_artist_id"`
	// Downloads says whether the station adds songs that are not in the
	// library yet, and Downloading how many it is getting now.
	Downloads   bool `json:"downloads"`
	Downloading int  `json:"downloading"`
}

type radioOut struct {
	Station radioStation  `json:"station"`
	Tracks  []model.Track `json:"tracks"`
}

type radioDownload struct {
	requestID     int64
	artist, title string
}

type station struct {
	mu sync.Mutex

	id     string
	userID int64
	seed   model.Artist
	// seedTrack is 0 for a station started on an artist.
	seedTrack int64
	title     string
	downloads bool
	last      time.Time

	// artists are the library artists it picks from, the seed first, and
	// widened says it has grown them past the seed's related artists.
	artists []int64
	widened bool
	// pool is picked songs not yet handed out.
	pool []int64
	// handed is every song handed out, newest last, and played the same as
	// a set.
	handed []int64
	played map[int64]bool
	// songs are the catalog.SongKey of each song handed out that is still
	// kept out, so another copy of it isn't, and keys every song's key the
	// station has seen.
	songs map[string]bool
	keys  map[int64]string

	// sources are the artist names whose popular songs it may want, the
	// seed first; next is the one it is on and tried what it has looked at.
	sources []string
	next    int
	tried   map[string]bool

	pending  []radioDownload
	starting int
	started  int
}

// radioStations holds every station on this server.
type radioStations struct {
	mu sync.Mutex
	m  map[string]*station
	wg sync.WaitGroup
}

func newRadioStations() *radioStations {
	return &radioStations{m: map[string]*station{}}
}

// add keeps st, forgetting idle stations and this account's oldest beyond
// radioPerUser.
func (rs *radioStations) add(st *station, now time.Time) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	var mine []*station
	for id, o := range rs.m {
		o.mu.Lock()
		idle, owner, last := now.Sub(o.last) > radioIdle, o.userID, o.last
		o.mu.Unlock()
		if idle {
			delete(rs.m, id)
			continue
		}
		if owner == st.userID {
			mine = append(mine, &station{id: id, last: last})
		}
	}
	if len(mine) >= radioPerUser {
		sort.Slice(mine, func(i, j int) bool { return mine[i].last.Before(mine[j].last) })
		for _, o := range mine[:len(mine)-radioPerUser+1] {
			delete(rs.m, o.id)
		}
	}
	rs.m[st.id] = st
}

func (rs *radioStations) get(id string, userID int64) *station {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	st := rs.m[id]
	if st == nil || st.userID != userID {
		return nil
	}
	return st
}

func (rs *radioStations) remove(id string, userID int64) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if st := rs.m[id]; st != nil && st.userID == userID {
		delete(rs.m, id)
	}
}

// Wait waits for the background work this server has started: radio
// stations' searches for songs to want, and similar-music lookups.
func (s *Server) Wait() {
	s.radio.wg.Wait()
	if s.similar != nil {
		s.similar.Wait()
	}
}

// --- handlers ------------------------------------------------------------------

func (s *Server) handleStartRadio(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)
	var body struct {
		TrackID  int64 `json:"track_id"`
		ArtistID int64 `json:"artist_id"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	ctx := r.Context()
	st := &station{userID: user.ID, played: map[int64]bool{}, songs: map[string]bool{}, keys: map[int64]string{},
		tried: map[string]bool{}, last: time.Now()}
	switch {
	case body.TrackID > 0:
		tracks, err := s.Store.TracksByIDs(ctx, user.ID, []int64{body.TrackID})
		if err != nil {
			return apierr.Internal(err, "loading the song failed")
		}
		if len(tracks) == 0 {
			return apierr.NotFound("track %d does not exist", body.TrackID)
		}
		artistID, err := s.Store.TrackArtistID(ctx, user.ID, body.TrackID)
		if err != nil {
			return storeError(err, "track %d", body.TrackID)
		}
		a, _, err := s.Store.GetArtist(ctx, user.ID, artistID)
		if err != nil {
			return storeError(err, "artist %d", artistID)
		}
		st.seed, st.seedTrack = *a, body.TrackID
		st.title = tracks[0].Title + " Radio"
		st.keys[body.TrackID] = catalog.SongKey(tracks[0].Artist, tracks[0].Title)
		st.hand(body.TrackID)
	case body.ArtistID > 0:
		a, _, err := s.Store.GetArtist(ctx, user.ID, body.ArtistID)
		if err != nil {
			return storeError(err, "artist %d", body.ArtistID)
		}
		st.seed = *a
		st.title = a.Name + " Radio"
	default:
		return apierr.BadRequest("track_id or artist_id is required")
	}

	st.artists = []int64{st.seed.ID}
	related, err := s.recs.Related(ctx, user, st.seed.ID, radioRelated)
	if err != nil {
		s.log.WarnContext(ctx, "related artists failed", "artist", st.seed.ID, "err", err)
	}
	for _, a := range related {
		st.artists = append(st.artists, a.ID)
	}
	st.sources = []string{st.seed.Name}
	st.downloads = s.similarAvailable(user) && len(s.wantSources()) > 0
	id, err := newStationID()
	if err != nil {
		return apierr.Internal(err, "starting the radio failed")
	}
	st.id = id

	out, err := s.radioNext(ctx, user, st, 0)
	if err != nil {
		return err
	}
	s.radio.add(st, time.Now())
	return writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleRadioNext(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)
	var body struct {
		Ahead int `json:"ahead"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.Ahead < 0 {
		return apierr.BadRequest("ahead must not be negative")
	}
	st := s.radio.get(r.PathValue("id"), user.ID)
	if st == nil {
		return apierr.NotFound("this radio station has ended; start it again from the song that's playing")
	}
	out, err := s.radioNext(r.Context(), user, st, body.Ahead)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleStopRadio(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)
	s.radio.remove(r.PathValue("id"), user.ID)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func newStationID() (string, error) {
	b := make([]byte, 9)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// --- picking songs -------------------------------------------------------------

// radioNext hands out the songs that bring the app's queue, which has ahead
// songs after the one playing, back to radioAhead, and starts any downloads
// the station is due.
func (s *Server) radioNext(ctx context.Context, user model.User, st *station, ahead int) (radioOut, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.last = time.Now()

	var ids []int64
	// Songs that have finished downloading go first, whatever the count:
	// they are what the station went looking for.
	ids = append(ids, s.radioDownloaded(ctx, user, st)...)
	for _, id := range ids {
		st.hand(id)
	}
	for need := radioAhead - ahead - len(ids); need > 0; need-- {
		id, ok, err := s.radioPick(ctx, user, st)
		if err != nil {
			return radioOut{}, apierr.Internal(err, "picking songs for the radio failed")
		}
		if !ok {
			break
		}
		ids = append(ids, id)
		st.hand(id)
	}
	tracks, err := s.Store.TracksByIDs(ctx, user.ID, ids)
	if err != nil {
		return radioOut{}, apierr.Internal(err, "loading the radio's songs failed")
	}
	decorateTracks(tracks)

	if st.downloads {
		s.radioWantMore(user, st)
	}
	return radioOut{Station: s.radioDescribe(ctx, user, st), Tracks: tracks}, nil
}

func (st *station) hand(id int64) {
	st.handed = append(st.handed, id)
	st.played[id] = true
	if k := st.keys[id]; k != "" {
		st.songs[k] = true
	}
}

// fresh says whether a song may be handed out: neither it nor another copy
// of it is among the songs kept out.
func (st *station) fresh(id int64) bool {
	return !st.played[id] && !st.songs[st.keys[id]]
}

// radioPick takes the next library song from the pool, filling it when it
// runs dry. ok is false only when the station has nothing at all to play.
func (s *Server) radioPick(ctx context.Context, user model.User, st *station) (int64, bool, error) {
	for attempt := 0; ; attempt++ {
		for len(st.pool) > 0 {
			id := st.pool[0]
			st.pool = st.pool[1:]
			if st.fresh(id) {
				return id, true, nil
			}
		}
		switch attempt {
		case 0:
			// A fresh pick from the artists it has.
		case 1:
			// Played through them: take in more artists.
			s.radioWiden(ctx, user, st)
		case 2:
			// Still nothing new: go round again, keeping the most
			// recent songs out.
			st.forget()
		case 3:
			// A very small library: anything but the song just handed
			// out.
			st.forgetAllButLast()
		default:
			return 0, false, nil
		}
		fresh, err := s.radioFill(ctx, user, st)
		if err != nil {
			return 0, false, err
		}
		st.pool = fresh
	}
}

// radioFill picks songs from the station's library artists, with library
// copies of the catalog's popular songs by artists like the seed mixed in.
func (s *Server) radioFill(ctx context.Context, user model.User, st *station) ([]int64, error) {
	ids, err := s.recs.RadioTracks(ctx, user, st.artists)
	if err != nil {
		return nil, err
	}
	if s.similar != nil && s.Catalogs != nil && s.Catalogs.Any() {
		found, _ := s.similar.For(st.seed.Name)
		var mine []int64
		for _, t := range found.Songs {
			if id, _, err := s.Store.FindSong(ctx, t.Artist, t.Title); err == nil && !st.played[id] && !s.recs.Disliked(ctx, user, id) {
				mine = append(mine, id)
			}
		}
		// Worked in every third place, so they come up early on.
		var out []int64
		for i, id := range ids {
			if i%3 == 1 && len(mine) > 0 {
				out = append(out, mine[0])
				mine = mine[1:]
			}
			out = append(out, id)
		}
		ids = append(out, mine...)
	}
	// Only songs this account can see.
	visible, err := s.Store.TracksByIDs(ctx, user.ID, ids)
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	out := make([]int64, 0, len(visible))
	for _, t := range visible {
		st.keys[t.ID] = catalog.SongKey(t.Artist, t.Title)
		if !seen[t.ID] && st.fresh(t.ID) {
			seen[t.ID] = true
			out = append(out, t.ID)
		}
	}
	return out, nil
}

// radioWiden adds artists: those the household plays alongside the ones it
// has, and those the catalogs say are like the seed that the library has.
func (s *Server) radioWiden(ctx context.Context, user model.User, st *station) {
	if st.widened {
		return
	}
	st.widened = true
	have := map[int64]bool{}
	for _, a := range st.artists {
		have[a] = true
	}
	add := func(id int64) {
		if !have[id] && len(st.artists) < radioWiden {
			have[id] = true
			st.artists = append(st.artists, id)
		}
	}
	if s.similar != nil {
		found, _ := s.similar.For(st.seed.Name)
		for _, a := range found.Artists {
			if id, err := s.Store.FindArtistID(ctx, a.Name); err == nil {
				if _, _, err := s.Store.GetArtist(ctx, user.ID, id); err == nil {
					add(id)
				}
			}
		}
	}
	for _, a := range append([]int64(nil), st.artists[1:]...) {
		related, err := s.recs.Related(ctx, user, a, 3)
		if err != nil {
			continue
		}
		for _, r := range related {
			add(r.ID)
		}
	}
}

// forget lets songs handed out long ago come round again.
func (st *station) forget() {
	keep := st.handed
	if len(keep) > radioRemember {
		keep = keep[len(keep)-radioRemember:]
	}
	if len(keep) == len(st.handed) {
		// Fewer songs than it remembers: keep only the last few out, so a
		// small library still plays.
		keep = keep[len(keep)-min(len(keep), 3):]
	}
	st.keepOut(keep)
}

// keepOut makes ids the only songs kept out of the queue.
func (st *station) keepOut(ids []int64) {
	st.played = map[int64]bool{}
	st.songs = map[string]bool{}
	for _, id := range ids {
		st.played[id] = true
		if k := st.keys[id]; k != "" {
			st.songs[k] = true
		}
	}
}

func (st *station) forgetAllButLast() {
	st.keepOut(st.handed[max(0, len(st.handed)-1):])
}

// --- downloads -----------------------------------------------------------------

// radioDownloaded returns the songs the station wanted that are now in the
// library, and stops waiting for ones that failed.
func (s *Server) radioDownloaded(ctx context.Context, user model.User, st *station) []int64 {
	var done []int64
	keep := st.pending[:0]
	for _, p := range st.pending {
		req, err := s.Store.GetRequest(ctx, p.requestID)
		if err != nil {
			continue
		}
		switch req.Status {
		case model.StateAvailable:
			if id := s.radioTrackFor(ctx, user, p, req); id > 0 {
				st.keys[id] = catalog.SongKey(p.artist, p.title)
				done = append(done, id)
			}
		case model.StateFailed, model.StateCancelled:
		default:
			keep = append(keep, p)
		}
	}
	st.pending = keep
	return done
}

// radioTrackFor finds the library song a finished download became: by its
// artist and title, or else in the album it was put in, by title or as that
// album's only song.
func (s *Server) radioTrackFor(ctx context.Context, user model.User, p radioDownload, req *model.Request) int64 {
	if id, _, err := s.Store.FindSong(ctx, p.artist, p.title); err == nil {
		if t, err := s.Store.TracksByIDs(ctx, user.ID, []int64{id}); err == nil && len(t) == 1 {
			return id
		}
	}
	if req.AlbumID == nil {
		return 0
	}
	tracks, err := s.Store.AlbumTracks(ctx, user.ID, *req.AlbumID)
	if err != nil || len(tracks) == 0 {
		return 0
	}
	best, bestScore := int64(0), 0
	for _, t := range tracks {
		if sc := catalog.TitleScore(p.title, t.Title); sc > bestScore {
			best, bestScore = t.ID, sc
		}
	}
	if best == 0 && len(tracks) == 1 {
		best = tracks[0].ID
	}
	return best
}

// radioWantMore starts the downloads the station is due, in the background:
// finding a song through a provider can take seconds.
func (s *Server) radioWantMore(user model.User, st *station) {
	due := min(radioFirstDownloads+(len(st.handed)/radioSongsPerDownload), radioDownloadsMax) - st.started
	room := radioInFlight - len(st.pending) - st.starting
	n := min(due, room)
	if n <= 0 {
		return
	}
	songs := s.radioCandidates(user, st, n)
	for _, t := range songs {
		st.starting++
		st.started++
		s.radio.wg.Add(1)
		go func(t catalog.Track) {
			defer s.radio.wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), radioWantTimeout)
			defer cancel()
			res := &wantResult{Added: []model.Request{}, Skipped: []skipped{}}
			s.wantTrack(ctx, user, s.wantSources(), t, res)
			st.mu.Lock()
			defer st.mu.Unlock()
			st.starting--
			for _, req := range res.Added {
				st.pending = append(st.pending, radioDownload{requestID: req.ID, artist: t.Artist, title: t.Title})
			}
			if len(res.Added) == 0 {
				// Nothing found to download: let the next ask try another.
				st.started--
			}
		}(t)
	}
}

// radioCandidates picks up to n popular songs by artists like the seed that
// the library doesn't have and nobody has wanted, moving on to the next
// similar artist's similar artists once one's are used up.
func (s *Server) radioCandidates(user model.User, st *station, n int) []catalog.Track {
	if s.similar == nil {
		return nil
	}
	ctx := context.Background()
	var d *decorator
	var out []catalog.Track
	for len(out) < n && st.next < len(st.sources) {
		found, settled := s.similar.For(st.sources[st.next])
		if !settled {
			// Still looking this one up; the next ask tries again.
			break
		}
		if st.next == 0 && len(st.sources) == 1 {
			for _, a := range found.Artists {
				if !catalog.SameName(a.Name, st.seed.Name) {
					st.sources = append(st.sources, a.Name)
				}
			}
		}
		for _, t := range found.Songs {
			if len(out) >= n {
				break
			}
			k := songKey(t.Artist, t.Title)
			if st.tried[k] {
				continue
			}
			st.tried[k] = true
			if d == nil {
				d = s.decorator(ctx, user)
			}
			if dt := d.track(t); dt.LibraryTrackID != nil || dt.Wanted != nil {
				continue
			}
			out = append(out, t)
		}
		if len(out) < n {
			st.next++
		}
	}
	return out
}

// radioDescribe is the station as an app sees it.
func (s *Server) radioDescribe(ctx context.Context, user model.User, st *station) radioStation {
	out := radioStation{
		ID:           st.id,
		Title:        st.title,
		SeedArtistID: st.seed.ID,
		Downloads:    st.downloads,
		Downloading:  len(st.pending) + st.starting,
		ArtURLs:      []string{},
	}
	if st.seedTrack > 0 {
		id := st.seedTrack
		out.SeedTrackID = &id
	}
	// Each name once: a library can hold "Evan Honer" twice, once per
	// spelling of an album artist.
	names := []string{st.seed.Name}
	more := st.downloads
	if artists, err := s.Store.ArtistsByIDs(ctx, user.ID, st.artists[1:]); err == nil {
		for _, a := range artists {
			if slices.ContainsFunc(names, func(n string) bool { return catalog.SameName(firstCredit(n), firstCredit(a.Name)) }) {
				continue
			}
			if len(names) == 4 {
				more = true
				break
			}
			names = append(names, a.Name)
		}
	}
	out.Subtitle = joinArtistNames(names, more)
	seen := map[int64]bool{}
	recent := st.handed[max(0, len(st.handed)-20):]
	if loaded, err := s.Store.TracksByIDs(ctx, user.ID, recent); err == nil {
		for _, t := range loaded {
			if !seen[t.AlbumID] && len(out.ArtURLs) < 4 {
				seen[t.AlbumID] = true
				out.ArtURLs = append(out.ArtURLs, albumArtURL(t.AlbumID))
			}
		}
	}
	return out
}

// firstCredit is the first artist of "A, B" or "A feat. B".
func firstCredit(name string) string {
	return strings.SplitN(catalog.SongKey(name, ""), "\x00", 2)[0]
}

// joinArtistNames is "A, B and C", or "A, B, C and more".
func joinArtistNames(names []string, more bool) string {
	switch {
	case more:
		return strings.Join(names, ", ") + " and more"
	case len(names) == 1:
		return names[0]
	default:
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
}
