package recommend

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// Window sizes. These are what bound the work: however long the history and
// however large the library, a profile reads at most this many rows.
const (
	// playWindow is how many of a user's newest plays a profile reads.
	playWindow = 10000
	// ownArtistMax is the most an artist's playlist and requested songs add
	// to its score, the worth of four likes.
	ownArtistMax = 2.0
	// favWindow is how many of a user's newest favourites a profile reads.
	favWindow = 2000
	// graphPlays and graphPlaylistRows bound the household "goes with" graph.
	graphPlays        = 20000
	graphPlaylistRows = 20000

	recentGrid   = 8
	jumpBackIn   = 12
	topArtistMax = 10
	maxDaily     = 6
	mixLength    = 50
	minMix       = 5
	rediscoverN  = 60
	homePage     = 12
	sampleProbes = 80

	// signalWindow is how far back skips and picks count, and signalRows
	// how many of them a profile reads.
	signalWindow = 90 * 24 * time.Hour
	signalRows   = 5000

	profileTTL = 15 * time.Minute
	graphTTL   = 6 * time.Hour
)

// ErrNotFound is returned for a mix id that does not exist for this user.
var ErrNotFound = errors.New("recommend: not found")

// Engine computes recommendations and caches them. One per server.
type Engine struct {
	store    *store.Store
	registry *provider.Registry
	log      *slog.Logger
	now      func() time.Time

	mu       sync.Mutex
	profiles map[int64]*profile

	graphMu sync.Mutex
	graph   *graph

	sugg *suggester
}

// New builds an engine. registry may be nil, which is a server that suggests
// nothing from outside the library.
func New(st *store.Store, registry *provider.Registry, log *slog.Logger) *Engine {
	if log == nil {
		log = slog.Default()
	}
	return &Engine{
		store:    st,
		registry: registry,
		log:      log,
		now:      time.Now,
		profiles: map[int64]*profile{},
		sugg:     newSuggester(log),
	}
}

// SetClock replaces the clock, for tests.
func (e *Engine) SetClock(now func() time.Time) { e.now = now }

// profile is everything about one user that takes reading history to know.
// Ids only: rows are loaded per request, so a share revoked in the meantime,
// or a renamed album, is reflected at once.
type profile struct {
	key string
	at  time.Time

	recentAlbums []int64 // newest first, distinct
	topArtists   []int64 // by recency-weighted score
	trackPlays   map[int64]int
	trackLast    map[int64]time.Time
	favTracks    map[int64]bool
	// own are the user's own songs (store.MySongs): liked, in one of their
	// playlists, or asked for and arrived. The library is everyone's; these
	// are what "your" means.
	own          map[int64]bool
	playedAlbums map[int64]bool
	// trackSkips and trackPicks count the songs a user skipped and chose in
	// the last signalWindow.
	trackSkips map[int64]int
	trackPicks map[int64]int

	rediscover []recRef
	mixes      []builtMix
}

type recRef struct {
	albumID int64
	reason  string
}

type builtMix struct {
	mix    Mix
	tracks []int64
}

// profileFor returns a cached profile, rebuilding it when the user's
// history, favourites or the library has changed, or the day has turned.
func (e *Engine) profileFor(ctx context.Context, user model.User) (*profile, error) {
	latest, err := e.store.LatestPlayID(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	lib, err := e.store.LibraryMark(ctx)
	if err != nil {
		return nil, err
	}
	favs, err := e.store.MySongsMark(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	signal, err := e.store.LatestSignalID(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	now := e.now()
	key := fmt.Sprintf("%d|%s|%s|%d|%s|%s", latest, lib, favs, signal, now.Format("2006-01-02"), user.Role)

	e.mu.Lock()
	p := e.profiles[user.ID]
	e.mu.Unlock()
	if p != nil && p.key == key && now.Sub(p.at) < profileTTL {
		return p, nil
	}

	p, err = e.buildProfile(ctx, user, now)
	if err != nil {
		return nil, err
	}
	p.key = key
	e.mu.Lock()
	e.profiles[user.ID] = p
	e.mu.Unlock()
	return p, nil
}

func (e *Engine) buildProfile(ctx context.Context, user model.User, now time.Time) (*profile, error) {
	plays, err := e.store.RecentPlays(ctx, user.ID, playWindow)
	if err != nil {
		return nil, fmt.Errorf("reading play history: %w", err)
	}
	favs, err := e.store.RecentFavorites(ctx, user.ID, favWindow)
	if err != nil {
		return nil, fmt.Errorf("reading favourites: %w", err)
	}

	p := &profile{
		at:           now,
		trackPlays:   map[int64]int{},
		trackLast:    map[int64]time.Time{},
		favTracks:    map[int64]bool{},
		own:          map[int64]bool{},
		playedAlbums: map[int64]bool{},
		trackSkips:   map[int64]int{},
		trackPicks:   map[int64]int{},
	}
	signals, err := e.store.RecentSignals(ctx, user.ID, now.Add(-signalWindow), signalRows)
	if err != nil {
		return nil, fmt.Errorf("reading skips and picks: %w", err)
	}
	for _, sg := range signals {
		switch sg.Kind {
		case store.SignalSkip:
			p.trackSkips[sg.TrackID]++
		case store.SignalPick:
			p.trackPicks[sg.TrackID]++
		}
	}

	albumPlays := map[int64]int{}
	albumLast := map[int64]time.Time{}
	artistScore := map[int64]float64{}
	seenAlbum := map[int64]bool{}
	for _, pl := range plays {
		if !seenAlbum[pl.AlbumID] {
			seenAlbum[pl.AlbumID] = true
			p.recentAlbums = append(p.recentAlbums, pl.AlbumID)
		}
		p.playedAlbums[pl.AlbumID] = true
		p.trackPlays[pl.TrackID]++
		if pl.PlayedAt.After(p.trackLast[pl.TrackID]) {
			p.trackLast[pl.TrackID] = pl.PlayedAt
		}
		albumPlays[pl.AlbumID]++
		if pl.PlayedAt.After(albumLast[pl.AlbumID]) {
			albumLast[pl.AlbumID] = pl.PlayedAt
		}
		// A play counts fully today and half as much a month ago, so "top
		// artists" follows what you are into now without forgetting the rest.
		age := now.Sub(pl.PlayedAt).Hours() / 24
		artistScore[pl.ArtistID] += math.Pow(0.5, math.Max(age, 0)/30)
	}
	favAlbums := map[int64]int{}
	for _, f := range favs {
		p.favTracks[f.TrackID] = true
		favAlbums[f.AlbumID]++
		artistScore[f.ArtistID] += 0.5
	}
	// Songs in your playlists and songs you asked for count towards your
	// artists too, a little less than a like, and no more than a few likes'
	// worth per artist, so one requested box set doesn't make its artist
	// your favourite.
	mine, err := e.store.MySongs(ctx, user.ID)
	if err != nil {
		return nil, fmt.Errorf("reading your songs: %w", err)
	}
	ownScore := map[int64]float64{}
	for _, m := range mine {
		p.own[m.TrackID] = true
		if !m.Liked && ownScore[m.ArtistID] < ownArtistMax {
			ownScore[m.ArtistID] += 0.25
			artistScore[m.ArtistID] += 0.25
		}
	}
	p.topArtists = rankKeys(artistScore)

	// Cold start: no plays and no songs of your own yet. Seed from a spread of the
	// library instead, so the first home screen still has mixes on it.
	rng := seededRand(user.ID, dayNumber(now))
	if len(p.topArtists) == 0 {
		ids, err := e.store.SampleAlbumIDs(ctx, randomPoints(rng, 24))
		if err != nil {
			return nil, err
		}
		albums, err := e.store.AlbumsByIDs(ctx, user.ID, ids)
		if err != nil {
			return nil, err
		}
		seen := map[int64]bool{}
		for _, al := range albums {
			if !seen[al.ArtistID] {
				seen[al.ArtistID] = true
				p.topArtists = append(p.topArtists, al.ArtistID)
			}
		}
	}

	if err := e.buildRediscover(ctx, user, p, albumPlays, albumLast, favAlbums, now, rng); err != nil {
		return nil, err
	}
	if err := e.buildMixes(ctx, user, p, now); err != nil {
		return nil, err
	}
	return p, nil
}

// buildRediscover ranks albums in the library worth coming back to.
//
// Three sources, interleaved so no one kind fills the row: albums played a lot
// but not for a month or more; albums holding favourites that have not been
// played lately; and albums never played at all, from artists you like first
// and then from anywhere in the library.
func (e *Engine) buildRediscover(ctx context.Context, user model.User, p *profile,
	albumPlays map[int64]int, albumLast map[int64]time.Time, favAlbums map[int64]int,
	now time.Time, rng *rand.Rand) error {

	exclude := map[int64]bool{}
	for i, id := range p.recentAlbums {
		if i >= recentGrid+jumpBackIn {
			break
		}
		exclude[id] = true
	}

	type scored struct {
		id     int64
		score  float64
		reason string
	}
	var loved, favd []scored
	for id, n := range albumPlays {
		days := now.Sub(albumLast[id]).Hours() / 24
		if n >= 3 && days >= 30 && !exclude[id] {
			loved = append(loved, scored{id, float64(n) * math.Log1p(days),
				fmt.Sprintf("You played this %d times, last in %s", n, albumLast[id].Format("January 2006"))})
		}
	}
	for id, n := range favAlbums {
		last, played := albumLast[id]
		if exclude[id] || (played && now.Sub(last) < 60*24*time.Hour) {
			continue
		}
		reason := fmt.Sprintf("Has %d of your favourites", n)
		if n == 1 {
			reason = "Has one of your favourites"
		}
		favd = append(favd, scored{id, float64(n), reason})
	}
	byScore := func(s []scored) {
		sort.Slice(s, func(i, j int) bool {
			if s[i].score != s[j].score {
				return s[i].score > s[j].score
			}
			return s[i].id < s[j].id
		})
	}
	byScore(loved)
	byScore(favd)

	// Never played, by artists you like. A small number of index probes per
	// artist rather than a scan of their whole catalogue.
	var unplayedFav []scored
	for i, artistID := range p.topArtists {
		if i >= topArtistMax {
			break
		}
		refs, err := e.store.ArtistTracks(ctx, user.ID, artistID, 200)
		if err != nil {
			return err
		}
		seen := map[int64]bool{}
		for _, r := range refs {
			if seen[r.AlbumID] || p.playedAlbums[r.AlbumID] || exclude[r.AlbumID] {
				continue
			}
			seen[r.AlbumID] = true
			unplayedFav = append(unplayedFav, scored{r.AlbumID, 0, "Never played, by an artist you like"})
		}
	}
	rng.Shuffle(len(unplayedFav), func(i, j int) { unplayedFav[i], unplayedFav[j] = unplayedFav[j], unplayedFav[i] })

	// Never played, from anywhere: sampled across the id range.
	sampled, err := e.store.SampleAlbumIDs(ctx, randomPoints(rng, sampleProbes))
	if err != nil {
		return err
	}
	var unplayed []scored
	for _, id := range sampled {
		if !p.playedAlbums[id] && !exclude[id] {
			unplayed = append(unplayed, scored{id, 0, "Never played"})
		}
	}

	seen := map[int64]bool{}
	add := func(s scored) {
		if !seen[s.id] && len(p.rediscover) < rediscoverN {
			seen[s.id] = true
			p.rediscover = append(p.rediscover, recRef{s.id, s.reason})
		}
	}
	lists := [][]scored{loved, favd, unplayedFav}
	for i := 0; ; i++ {
		more := false
		for _, l := range lists {
			if i < len(l) {
				more = true
				add(l[i])
			}
		}
		if !more {
			break
		}
	}
	for _, s := range unplayed {
		add(s)
	}

	// The candidates were chosen by id; a child sees only what was shared, so
	// keep the ones this viewer can see. Done here, once, rather than leaving
	// a short first page to every request.
	ids := make([]int64, len(p.rediscover))
	for i, r := range p.rediscover {
		ids[i] = r.albumID
	}
	visible, err := e.store.AlbumsByIDs(ctx, user.ID, ids)
	if err != nil {
		return err
	}
	ok := map[int64]bool{}
	for _, al := range visible {
		ok[al.ID] = true
	}
	kept := p.rediscover[:0]
	for _, r := range p.rediscover {
		if ok[r.albumID] {
			kept = append(kept, r)
		}
	}
	p.rediscover = kept
	return nil
}

// --- the household graph: which artists go together -----------------------

type graph struct {
	at      time.Time
	related map[int64][]int64
}

// relatedGraph returns the cached graph, rebuilding it when it is stale.
func (e *Engine) relatedGraph(ctx context.Context) (*graph, error) {
	e.graphMu.Lock()
	defer e.graphMu.Unlock()
	if e.graph != nil && e.now().Sub(e.graph.at) < graphTTL {
		return e.graph, nil
	}
	plays, err := e.store.RecentPlaysAll(ctx, graphPlays)
	if err != nil {
		return nil, err
	}
	lists, err := e.store.PlaylistArtists(ctx, graphPlaylistRows)
	if err != nil {
		return nil, err
	}
	e.graph = buildGraph(plays, lists, e.now())
	return e.graph, nil
}

// buildGraph links artists that are listened to together.
//
// Two artists are related when they turn up in the same listening session
// (plays by one person with no gap over 30 minutes) or the same playlist. Each
// session or playlist spreads one unit of weight over its pairs, so one long
// party shuffle does not outweigh a hundred deliberate albums-in-a-row, and
// the total is normalised by how connected each artist is, so the most
// played artist in the house is not "related" to everyone.
func buildGraph(plays []store.Play, playlists [][2]int64, now time.Time) *graph {
	weights := map[[2]int64]float64{}
	degree := map[int64]float64{}
	addGroup := func(artists []int64) {
		if len(artists) < 2 {
			return
		}
		if len(artists) > 40 {
			artists = artists[:40]
		}
		w := 1 / float64(len(artists)-1)
		for i := 0; i < len(artists); i++ {
			for j := i + 1; j < len(artists); j++ {
				a, b := artists[i], artists[j]
				if a > b {
					a, b = b, a
				}
				weights[[2]int64{a, b}] += w
				degree[a] += w
				degree[b] += w
			}
		}
	}

	// plays arrive ordered by user, then time.
	var group []int64
	inGroup := map[int64]bool{}
	var lastUser int64 = -1
	var lastAt time.Time
	flush := func() {
		addGroup(group)
		group = group[:0]
		clear(inGroup)
	}
	for _, pl := range plays {
		if pl.UserID != lastUser || pl.PlayedAt.Sub(lastAt) > 30*time.Minute {
			flush()
		}
		lastUser, lastAt = pl.UserID, pl.PlayedAt
		if !inGroup[pl.ArtistID] {
			inGroup[pl.ArtistID] = true
			group = append(group, pl.ArtistID)
		}
	}
	flush()

	byList := map[int64][]int64{}
	for _, pa := range playlists {
		byList[pa[0]] = append(byList[pa[0]], pa[1])
	}
	for _, artists := range byList {
		addGroup(artists)
	}

	type edge struct {
		to int64
		w  float64
	}
	adj := map[int64][]edge{}
	for pair, w := range weights {
		norm := w / math.Sqrt(degree[pair[0]]*degree[pair[1]])
		adj[pair[0]] = append(adj[pair[0]], edge{pair[1], norm})
		adj[pair[1]] = append(adj[pair[1]], edge{pair[0], norm})
	}
	g := &graph{at: now, related: map[int64][]int64{}}
	for a, edges := range adj {
		sort.Slice(edges, func(i, j int) bool {
			if edges[i].w != edges[j].w {
				return edges[i].w > edges[j].w
			}
			return edges[i].to < edges[j].to
		})
		if len(edges) > 20 {
			edges = edges[:20]
		}
		ids := make([]int64, len(edges))
		for i, e := range edges {
			ids[i] = e.to
		}
		g.related[a] = ids
	}
	return g
}

// Related returns the artists that go with one, that the viewer can see.
func (e *Engine) Related(ctx context.Context, user model.User, artistID int64, limit int) ([]model.Artist, error) {
	g, err := e.relatedGraph(ctx)
	if err != nil {
		return nil, err
	}
	ids := g.related[artistID]
	artists, err := e.store.ArtistsByIDs(ctx, user.ID, ids)
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(artists) > limit {
		artists = artists[:limit]
	}
	return artists, nil
}

// --- mixes -------------------------------------------------------------------

func (e *Engine) buildMixes(ctx context.Context, user model.User, p *profile, now time.Time) error {
	g, err := e.relatedGraph(ctx)
	if err != nil {
		return err
	}
	day := dayNumber(now)

	// Daily mixes: each built around one of your top artists and the artists
	// that go with it. A seed that already appeared in an earlier mix is
	// skipped, so six mixes are six different corners of the library.
	used := map[int64]bool{}
	n := 0
	for i, seed := range p.topArtists {
		// A seed with too few songs is skipped, so look a little past six,
		// but not through every artist ever played.
		if n >= maxDaily || i >= 5*maxDaily {
			break
		}
		if used[seed] {
			continue
		}
		members := []int64{seed}
		for _, r := range g.related[seed] {
			if len(members) >= 5 {
				break
			}
			if !used[r] {
				members = append(members, r)
			}
		}
		rng := seededRand(user.ID, day*31+int64(n))
		tracks, err := e.radioTracks(ctx, user, p, members, rng)
		if err != nil {
			return err
		}
		if len(tracks) < minMix {
			continue
		}
		for _, m := range members {
			used[m] = true
		}
		n++
		names, err := e.artistNames(ctx, user, members)
		if err != nil {
			return err
		}
		mix, err := e.describe(ctx, user, Mix{
			ID:       fmt.Sprintf("daily-%d", n),
			Kind:     MixDaily,
			Title:    fmt.Sprintf("Daily Mix %d", n),
			Subtitle: joinNames(names),
		}, tracks)
		if err != nil {
			return err
		}
		p.mixes = append(p.mixes, builtMix{mix, tracks})
	}

	add := func(id string, kind MixKind, title, subtitle string, tracks []int64) error {
		if len(tracks) < minMix {
			return nil
		}
		if len(tracks) > mixLength {
			tracks = tracks[:mixLength]
		}
		mix, err := e.describe(ctx, user, Mix{ID: id, Kind: kind, Title: title, Subtitle: subtitle}, tracks)
		if err != nil {
			return err
		}
		p.mixes = append(p.mixes, builtMix{mix, tracks})
		return nil
	}

	// On Repeat: most played in the last 30 days, at least twice.
	var repeat []int64
	for id, last := range p.trackLast {
		if now.Sub(last) <= 30*24*time.Hour && p.trackPlays[id] >= 2 {
			repeat = append(repeat, id)
		}
	}
	sort.Slice(repeat, func(i, j int) bool {
		a, b := repeat[i], repeat[j]
		if p.trackPlays[a] != p.trackPlays[b] {
			return p.trackPlays[a] > p.trackPlays[b]
		}
		return p.trackLast[a].After(p.trackLast[b])
	})
	if err := add("on-repeat", MixOnRepeat, "On Repeat", "Songs you can't stop playing", repeat); err != nil {
		return err
	}

	// Forgotten favourites: played a lot, or one of your own songs (liked, in
	// a playlist of yours, or asked for), and not heard for two months.
	var forgotten []int64
	for id, n := range p.trackPlays {
		if n >= 3 && now.Sub(p.trackLast[id]) > 60*24*time.Hour {
			forgotten = append(forgotten, id)
		}
	}
	for id := range p.own {
		last, played := p.trackLast[id]
		if (!played || now.Sub(last) > 60*24*time.Hour) && p.trackPlays[id] < 3 {
			forgotten = append(forgotten, id)
		}
	}
	sort.Slice(forgotten, func(i, j int) bool { return forgotten[i] < forgotten[j] })
	shuffle(seededRand(user.ID, day*31+20), forgotten)
	if err := add("forgotten", MixForgotten, "Forgotten Favourites", "Songs you loved and haven't heard in a while", forgotten); err != nil {
		return err
	}

	// Fresh: unplayed songs from albums added in the last 30 days.
	recent, err := e.store.RecentAlbumIDs(ctx, now.Add(-30*24*time.Hour), 25)
	if err != nil {
		return err
	}
	refs, err := e.store.AlbumTrackRefs(ctx, user.ID, recent)
	if err != nil {
		return err
	}
	var fresh []int64
	for _, r := range refs {
		if p.trackPlays[r.ID] == 0 {
			fresh = append(fresh, r.ID)
		}
	}
	fresh = spreadAlbums(refs, fresh, seededRand(user.ID, day*31+21))
	if err := add("fresh", MixFresh, "Fresh Additions", "New in the library and not played yet", fresh); err != nil {
		return err
	}

	// Discover: never played, half from artists you like and the ones that go
	// with them, half from anywhere. Weekly, like the service it is named
	// after, so there is time to get through it.
	week := day / 7
	wrng := seededRand(user.ID, week*7919)
	var pool []int64
	liked := map[int64]bool{}
	for i, a := range p.topArtists {
		if i >= topArtistMax {
			break
		}
		liked[a] = true
		for _, r := range g.related[a] {
			liked[r] = true
		}
	}
	likedIDs := make([]int64, 0, len(liked))
	for a := range liked {
		likedIDs = append(likedIDs, a)
	}
	sort.Slice(likedIDs, func(i, j int) bool { return likedIDs[i] < likedIDs[j] })
	shuffle(wrng, likedIDs)
	if len(likedIDs) > 12 {
		likedIDs = likedIDs[:12]
	}
	for _, a := range likedIDs {
		refs, err := e.store.ArtistTracks(ctx, user.ID, a, 200)
		if err != nil {
			return err
		}
		var unplayed []int64
		for _, r := range refs {
			if p.trackPlays[r.ID] == 0 {
				unplayed = append(unplayed, r.ID)
			}
		}
		shuffle(wrng, unplayed)
		pool = append(pool, take(unplayed, 3)...)
	}
	sampled, err := e.store.SampleAlbumIDs(ctx, randomPoints(wrng, 40))
	if err != nil {
		return err
	}
	srefs, err := e.store.AlbumTrackRefs(ctx, user.ID, sampled)
	if err != nil {
		return err
	}
	byAlbum := map[int64][]int64{}
	for _, r := range srefs {
		if p.trackPlays[r.ID] == 0 {
			byAlbum[r.AlbumID] = append(byAlbum[r.AlbumID], r.ID)
		}
	}
	for _, al := range sampled {
		ts := byAlbum[al]
		shuffle(wrng, ts)
		pool = append(pool, take(ts, 1)...)
	}
	pool = dedupe(pool)
	shuffle(wrng, pool)
	return add("discover", MixDiscover, "Library Discovery", "Songs in the library you've never played", pool)
}

// radioTracks picks a mix's songs from a set of artists: the first artist is
// the seed and gets the largest share. Favourites and songs you play are
// more likely to be picked; songs you have played to death in the last day
// are less likely, so a mix is not the same ten songs every time.
func (e *Engine) radioTracks(ctx context.Context, user model.User, p *profile, artists []int64, rng *rand.Rand) ([]int64, error) {
	var out []int64
	seedSongs := map[int64]bool{}
	for i, a := range artists {
		refs, err := e.store.ArtistTracks(ctx, user.ID, a, 300)
		if err != nil {
			return nil, err
		}
		want := 8
		if i == 0 {
			want = 18
		}
		ids := make([]int64, len(refs))
		weights := make([]float64, len(refs))
		for j, r := range refs {
			ids[j] = r.ID
			w := 1.0
			if p != nil {
				w = p.trackWeight(r.ID, e.now())
			}
			weights[j] = w
		}
		picked := weightedSample(rng, ids, weights, want)
		if i == 0 {
			for _, id := range picked {
				seedSongs[id] = true
			}
		}
		out = append(out, picked...)
	}
	out = dedupe(out)
	// Shuffle, then pull one of the seed artist's songs to the front so a mix
	// opens on the artist it is named after.
	shuffle(rng, out)
	for i, id := range out {
		if seedSongs[id] {
			out[0], out[i] = out[i], out[0]
			break
		}
	}
	if len(out) > mixLength {
		out = out[:mixLength]
	}
	return out, nil
}

// trackWeight is how likely a song is to be picked for a mix or the radio,
// against 1 for a song nothing is known about. Favourites, songs played a lot
// and songs the user chooses to play come up more; each recent skip halves
// it, so a song skipped again and again all but stops coming up; and a song
// played in the last day is held back so a mix isn't the same songs as
// yesterday's.
func (p *profile) trackWeight(id int64, now time.Time) float64 {
	w := 1.0
	if p.favTracks[id] {
		w += 3
	} else if p.own[id] {
		w += 2
	}
	w += math.Min(float64(p.trackPlays[id]), 20) * 0.3
	w += math.Min(float64(p.trackPicks[id]), 10) * 0.6
	if n := p.trackSkips[id]; n > 0 {
		w *= math.Pow(0.5, math.Min(float64(n), 6))
	}
	if last, ok := p.trackLast[id]; ok && now.Sub(last) < 24*time.Hour {
		w *= 0.3
	}
	return w
}

// Disliked says whether a user has skipped a song at least twice lately, not
// chosen it since, and not made it theirs (a like, a playlist, a request), so the radio leaves it out of the songs it adds on top
// of its weighted picks.
func (e *Engine) Disliked(ctx context.Context, user model.User, trackID int64) bool {
	p, err := e.profileFor(ctx, user)
	if err != nil || p == nil {
		return false
	}
	return p.trackSkips[trackID] >= 2 && p.trackPicks[trackID] == 0 && !p.own[trackID]
}

// RadioTracks picks songs for a radio station from a set of library artists,
// the first being the one it was started on, weighted the way a radio mix is.
// Each call picks afresh, so a station can ask again when it runs low.
func (e *Engine) RadioTracks(ctx context.Context, user model.User, artists []int64) ([]int64, error) {
	if len(artists) == 0 {
		return nil, nil
	}
	p, err := e.profileFor(ctx, user)
	if err != nil {
		return nil, err
	}
	rng := rand.New(rand.NewPCG(uint64(e.now().UnixNano()), uint64(artists[0])^rand.Uint64()))
	return e.radioTracks(ctx, user, p, artists, rng)
}

// describe fills in a mix's track count and cover collage.
func (e *Engine) describe(ctx context.Context, user model.User, m Mix, tracks []int64) (Mix, error) {
	m.TrackCount = len(tracks)
	head := tracks
	if len(head) > 40 {
		head = head[:40]
	}
	loaded, err := e.store.TracksByIDs(ctx, user.ID, head)
	if err != nil {
		return m, err
	}
	seen := map[int64]bool{}
	m.ArtURLs = []string{}
	for _, t := range loaded {
		if len(m.ArtURLs) >= 4 {
			break
		}
		if !seen[t.AlbumID] {
			seen[t.AlbumID] = true
			m.ArtURLs = append(m.ArtURLs, albumArtURL(t.AlbumID))
		}
	}
	return m, nil
}

func (e *Engine) artistNames(ctx context.Context, user model.User, ids []int64) ([]string, error) {
	artists, err := e.store.ArtistsByIDs(ctx, user.ID, ids)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(artists))
	for i, a := range artists {
		names[i] = a.Name
	}
	return names, nil
}

// Mix returns a mix and its tracks. Daily mixes and the other home mixes
// come from the cached profile, so the mix you open is the one you saw;
// artist and track radio are built on demand.
func (e *Engine) Mix(ctx context.Context, user model.User, id string) (*MixDetail, error) {
	switch {
	case strings.HasPrefix(id, "artist-"):
		artistID, err := strconv.ParseInt(strings.TrimPrefix(id, "artist-"), 10, 64)
		if err != nil || artistID <= 0 {
			return nil, ErrNotFound
		}
		return e.artistRadio(ctx, user, artistID, 0)
	case strings.HasPrefix(id, "track-"):
		trackID, err := strconv.ParseInt(strings.TrimPrefix(id, "track-"), 10, 64)
		if err != nil || trackID <= 0 {
			return nil, ErrNotFound
		}
		artistID, err := e.store.TrackArtistID(ctx, user.ID, trackID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		return e.artistRadio(ctx, user, artistID, trackID)
	}
	p, err := e.profileFor(ctx, user)
	if err != nil {
		return nil, err
	}
	for _, m := range p.mixes {
		if m.mix.ID == id {
			tracks, err := e.store.TracksByIDs(ctx, user.ID, m.tracks)
			if err != nil {
				return nil, err
			}
			mix := m.mix
			mix.TrackCount = len(tracks)
			return &MixDetail{Mix: mix, Tracks: tracks}, nil
		}
	}
	return nil, ErrNotFound
}

func (e *Engine) artistRadio(ctx context.Context, user model.User, artistID, startTrack int64) (*MixDetail, error) {
	artists, err := e.store.ArtistsByIDs(ctx, user.ID, []int64{artistID})
	if err != nil {
		return nil, err
	}
	if len(artists) == 0 {
		return nil, ErrNotFound
	}
	p, err := e.profileFor(ctx, user)
	if err != nil {
		return nil, err
	}
	related, err := e.Related(ctx, user, artistID, 6)
	if err != nil {
		return nil, err
	}
	members := []int64{artistID}
	names := []string{artists[0].Name}
	for _, a := range related {
		members = append(members, a.ID)
		names = append(names, a.Name)
	}
	// Different every time it is started, like a radio station.
	rng := rand.New(rand.NewPCG(uint64(e.now().UnixNano()), uint64(artistID)))
	ids, err := e.radioTracks(ctx, user, p, members, rng)
	if err != nil {
		return nil, err
	}
	mix := Mix{
		ID:       fmt.Sprintf("artist-%d", artistID),
		Kind:     MixArtistRadio,
		Title:    artists[0].Name + " Radio",
		Subtitle: joinNames(names),
	}
	if startTrack > 0 {
		out := []int64{startTrack}
		for _, id := range ids {
			if id != startTrack {
				out = append(out, id)
			}
		}
		ids = out
		mix.ID = fmt.Sprintf("track-%d", startTrack)
		mix.Kind = MixTrackRadio
	}
	tracks, err := e.store.TracksByIDs(ctx, user.ID, ids)
	if err != nil {
		return nil, err
	}
	if startTrack > 0 && len(tracks) > 0 && tracks[0].ID == startTrack {
		mix.Title = tracks[0].Title + " Radio"
	}
	mix, err = e.describe(ctx, user, mix, ids)
	if err != nil {
		return nil, err
	}
	mix.TrackCount = len(tracks)
	return &MixDetail{Mix: mix, Tracks: tracks}, nil
}

// --- home ----------------------------------------------------------------------

// Home builds the home screen for a user.
func (e *Engine) Home(ctx context.Context, user model.User) (*Home, error) {
	p, err := e.profileFor(ctx, user)
	if err != nil {
		return nil, err
	}
	h := &Home{
		GeneratedAt:       e.now().UTC(),
		RecentlyPlayed:    []model.Album{},
		JumpBackIn:        []model.Album{},
		Mixes:             []Mix{},
		TopArtists:        []model.Artist{},
		Rediscover:        []RecAlbum{},
		RecentlyAdded:     []model.Album{},
		Suggestions:       []Suggestion{},
		SuggestionsStatus: SuggestionsUnavailable,
		Wanted:            []model.Request{},
	}

	if h.FavoritesCount, err = e.store.FavoriteCount(ctx, user.ID); err != nil {
		return nil, err
	}

	recent, err := e.store.AlbumsByIDs(ctx, user.ID, take(p.recentAlbums, recentGrid+jumpBackIn))
	if err != nil {
		return nil, err
	}
	if len(recent) > recentGrid {
		h.RecentlyPlayed, h.JumpBackIn = recent[:recentGrid], recent[recentGrid:]
	} else {
		h.RecentlyPlayed = recent
	}

	for _, m := range p.mixes {
		h.Mixes = append(h.Mixes, m.mix)
	}

	// Top artists only from real listening: a cold-start sample is not
	// anyone's "top".
	if len(p.trackPlays) > 0 || len(p.own) > 0 {
		if h.TopArtists, err = e.store.ArtistsByIDs(ctx, user.ID, take(p.topArtists, topArtistMax)); err != nil {
			return nil, err
		}
	}

	// "Fans also like" rotates daily through your top three artists.
	if len(h.TopArtists) > 0 {
		pick := h.TopArtists[int(dayNumber(e.now()))%min(3, len(h.TopArtists))]
		rel, err := e.Related(ctx, user, pick.ID, topArtistMax)
		if err != nil {
			return nil, err
		}
		if len(rel) >= 3 {
			h.FansAlsoLike = &RelatedArtists{Artist: pick, Items: rel}
		}
	}

	if h.Rediscover, _, err = e.rediscoverPage(ctx, user, p, store.Page{Limit: homePage}); err != nil {
		return nil, err
	}

	added, err := e.store.RecentAlbumIDs(ctx, time.Time{}, homePage)
	if err != nil {
		return nil, err
	}
	if h.RecentlyAdded, err = e.store.AlbumsByIDs(ctx, user.ID, added); err != nil {
		return nil, err
	}

	if user.Role != model.RoleChild {
		open := []model.RequestState{model.StatePending, model.StateSearching, model.StateDownloading, model.StateImporting}
		wanted, total, err := e.store.ListRequests(ctx, store.RequestFilter{UserID: &user.ID, Statuses: open}, store.Page{Limit: 10})
		if err != nil {
			return nil, err
		}
		h.Wanted, h.WantedOpen = wanted, total

		sugg, _, status, err := e.Suggestions(ctx, user, store.Page{Limit: homePage})
		if err != nil {
			return nil, err
		}
		h.Suggestions, h.SuggestionsStatus = sugg, status
	}
	return h, nil
}

// Rediscover returns a page of library albums worth coming back to.
func (e *Engine) Rediscover(ctx context.Context, user model.User, pg store.Page) ([]RecAlbum, int, error) {
	p, err := e.profileFor(ctx, user)
	if err != nil {
		return nil, 0, err
	}
	return e.rediscoverPage(ctx, user, p, pg)
}

func (e *Engine) rediscoverPage(ctx context.Context, user model.User, p *profile, pg store.Page) ([]RecAlbum, int, error) {
	total := len(p.rediscover)
	window := pageOf(p.rediscover, pg)
	ids := make([]int64, len(window))
	reasons := map[int64]string{}
	for i, r := range window {
		ids[i] = r.albumID
		reasons[r.albumID] = r.reason
	}
	albums, err := e.store.AlbumsByIDs(ctx, user.ID, ids)
	if err != nil {
		return nil, 0, err
	}
	out := make([]RecAlbum, len(albums))
	for i, al := range albums {
		out[i] = RecAlbum{Album: al, Reason: reasons[al.ID]}
	}
	return out, total, nil
}

// --- helpers ---------------------------------------------------------------

func albumArtURL(id int64) string { return fmt.Sprintf("/api/v1/albums/%d/art", id) }

func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	case 3:
		return names[0] + ", " + names[1] + " and " + names[2]
	default:
		return names[0] + ", " + names[1] + ", " + names[2] + " and more"
	}
}

func rankKeys(score map[int64]float64) []int64 {
	keys := make([]int64, 0, len(score))
	for k := range score {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if score[keys[i]] != score[keys[j]] {
			return score[keys[i]] > score[keys[j]]
		}
		return keys[i] < keys[j]
	})
	return keys
}

func dayNumber(t time.Time) int64 {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400
}

// seededRand is deterministic for a user and a period, so the home screen
// and the mix it links to agree, and a mix stays the same all day.
func seededRand(user, period int64) *rand.Rand {
	h := fnv.New64a()
	fmt.Fprintf(h, "%d/%d", user, period)
	return rand.New(rand.NewPCG(h.Sum64(), uint64(period)))
}

func randomPoints(rng *rand.Rand, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = rng.Float64()
	}
	return out
}

func shuffle(rng *rand.Rand, s []int64) {
	rng.Shuffle(len(s), func(i, j int) { s[i], s[j] = s[j], s[i] })
}

func take(s []int64, n int) []int64 {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func dedupe(s []int64) []int64 {
	seen := make(map[int64]bool, len(s))
	out := s[:0]
	for _, v := range s {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// weightedSample picks up to n distinct ids, each draw proportional to its
// weight (Efraimidis–Spirakis: key = u^(1/w), keep the n largest).
func weightedSample(rng *rand.Rand, ids []int64, weights []float64, n int) []int64 {
	type kv struct {
		id  int64
		key float64
	}
	keyed := make([]kv, len(ids))
	for i, id := range ids {
		keyed[i] = kv{id, math.Pow(rng.Float64(), 1/weights[i])}
	}
	sort.Slice(keyed, func(i, j int) bool { return keyed[i].key > keyed[j].key })
	if len(keyed) > n {
		keyed = keyed[:n]
	}
	out := make([]int64, len(keyed))
	for i, k := range keyed {
		out[i] = k.id
	}
	return out
}

// spreadAlbums orders ids so consecutive songs come from different albums
// where it can: round-robin over albums in a shuffled album order.
func spreadAlbums(refs []store.TrackRef, ids []int64, rng *rand.Rand) []int64 {
	keep := map[int64]bool{}
	for _, id := range ids {
		keep[id] = true
	}
	byAlbum := map[int64][]int64{}
	var order []int64
	for _, r := range refs {
		if !keep[r.ID] {
			continue
		}
		if _, ok := byAlbum[r.AlbumID]; !ok {
			order = append(order, r.AlbumID)
		}
		byAlbum[r.AlbumID] = append(byAlbum[r.AlbumID], r.ID)
	}
	shuffle(rng, order)
	for _, al := range order {
		shuffle(rng, byAlbum[al])
	}
	var out []int64
	for i := 0; ; i++ {
		more := false
		for _, al := range order {
			if i < len(byAlbum[al]) {
				more = true
				out = append(out, byAlbum[al][i])
			}
		}
		if !more {
			return out
		}
	}
}

func pageOf[T any](s []T, pg store.Page) []T {
	limit := pg.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	off := max(pg.Offset, 0)
	if off >= len(s) {
		return nil
	}
	end := min(off+limit, len(s))
	return s[off:end]
}
