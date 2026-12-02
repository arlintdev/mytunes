// Package lidarr implements provider.Provider on top of a Lidarr v1 API.
//
// Everything Lidarr-shaped stops here. The package exports a constructor and a
// type satisfying provider.Provider; its refs are opaque
// `provider:lidarr:<kind>:<musicbrainz id>` strings, and its request handles are
// opaque decimal strings. No caller can tell a Lidarr deployment from any other
// acquisition backend.
package lidarr

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
)

// Name is the registry key and the ref namespace for this provider.
const Name = "lidarr"

// Options configures the provider.
type Options struct {
	BaseURL string
	APIKey  string
	// RootFolder is where Lidarr should store new artists. When empty the
	// provider asks Lidarr for its first configured root folder.
	RootFolder string
	// QualityProfileID and MetadataProfileID are used when adding an artist
	// Lidarr does not track yet.
	QualityProfileID  int
	MetadataProfileID int
	Timeout           time.Duration
}

// Provider is the Lidarr-backed acquisition provider.
type Provider struct {
	c    *client
	opts Options

	mu             sync.Mutex
	cachedRootPath string
}

var _ provider.Provider = (*Provider)(nil)

// New builds a Lidarr provider. It performs no I/O.
func New(opts Options) (*Provider, error) {
	if opts.BaseURL == "" {
		return nil, errors.New("lidarr: base URL is required")
	}
	if opts.APIKey == "" {
		return nil, errors.New("lidarr: API key is required")
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 20 * time.Second
	}
	if opts.QualityProfileID <= 0 {
		opts.QualityProfileID = 1
	}
	if opts.MetadataProfileID <= 0 {
		opts.MetadataProfileID = 1
	}
	return &Provider{
		c:              newClient(opts.BaseURL, opts.APIKey, opts.Timeout),
		opts:           opts,
		cachedRootPath: opts.RootFolder,
	}, nil
}

// Name implements provider.Provider.
func (p *Provider) Name() string { return Name }

// DisplayName implements provider.DisplayNamer: what a client puts on screen
// for this source. It is the only provider string a client ever renders.
// DisplayName says what a search here finds, not where it comes from. Set
// MYTUNES_PROVIDER_LIDARR_DISPLAY_NAME to call it something else.
func (p *Provider) DisplayName() string { return "Albums" }

// Healthy implements provider.Provider.
func (p *Provider) Healthy(ctx context.Context) error {
	var st systemStatus
	if err := p.c.do(ctx, "GET", "/api/v1/system/status", nil, nil, &st); err != nil {
		return err
	}
	return nil
}

// Search implements provider.Provider.
func (p *Provider) Search(ctx context.Context, q string, kind provider.Kind, limit int) ([]provider.Result, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 25
	}

	var out []provider.Result

	if kind == provider.KindAlbum || kind == provider.KindAll {
		var albums []lidarrAlbum
		if err := p.c.do(ctx, "GET", "/api/v1/album/lookup", url.Values{"term": {q}}, nil, &albums); err != nil {
			return nil, err
		}
		for _, a := range albums {
			if a.ForeignAlbumID == "" {
				continue
			}
			out = append(out, p.albumResult(a))
			if len(out) >= limit {
				return out, nil
			}
		}
	}

	if kind == provider.KindArtist || kind == provider.KindAll {
		var artists []lidarrArtist
		if err := p.c.do(ctx, "GET", "/api/v1/artist/lookup", url.Values{"term": {q}}, nil, &artists); err != nil {
			return nil, err
		}
		for _, a := range artists {
			if a.ForeignArtistID == "" {
				continue
			}
			out = append(out, provider.Result{
				Ref:    provider.MakeRef(Name, provider.KindArtist, a.ForeignArtistID),
				Type:   provider.KindArtist,
				Title:  a.ArtistName,
				Artist: a.ArtistName,
				MBID:   a.ForeignArtistID,
				ArtURL: imageURL(a.Images, p.c.base),
			})
			if len(out) >= limit {
				return out, nil
			}
		}
	}

	return out, nil
}

func (p *Provider) albumResult(a lidarrAlbum) provider.Result {
	artistName := ""
	images := a.Images
	if a.Artist != nil {
		artistName = a.Artist.ArtistName
		if len(images) == 0 {
			images = a.Artist.Images
		}
	}
	return provider.Result{
		Ref:    provider.MakeRef(Name, provider.KindAlbum, a.ForeignAlbumID),
		Type:   provider.KindAlbum,
		Title:  a.Title,
		Artist: artistName,
		Year:   yearFromReleaseDate(a.ReleaseDate),
		MBID:   a.ForeignAlbumID,
		ArtURL: imageURL(images, p.c.base),
	}
}

// Request implements provider.Provider.
//
// For an album ref: make sure Lidarr tracks the artist, monitor the album, then
// kick off a search. The returned handle is the Lidarr album id. For an artist
// ref: add the artist monitoring everything and search; the handle is
// "artist:<id>".
func (p *Provider) Request(ctx context.Context, ref string) (string, error) {
	parsed, err := provider.ParseRef(ref)
	if err != nil {
		return "", err
	}
	if parsed.Provider != Name {
		return "", fmt.Errorf("ref %q is not a lidarr ref: %w", ref, provider.ErrNotFound)
	}

	switch parsed.Kind {
	case provider.KindAlbum:
		return p.requestAlbum(ctx, parsed.ID)
	case provider.KindArtist:
		id, err := p.requestArtist(ctx, parsed.ID)
		if err != nil {
			return "", err
		}
		return "artist:" + strconv.FormatInt(id, 10), nil
	default:
		return "", fmt.Errorf("cannot request kind %q: %w", parsed.Kind, provider.ErrUnsupported)
	}
}

func (p *Provider) requestAlbum(ctx context.Context, mbid string) (string, error) {
	// Resolve the MusicBrainz id to Lidarr's own album record. `lidarr:<id>`
	// is Lidarr's lookup syntax for an exact foreign id.
	var found []lidarrAlbum
	if err := p.c.do(ctx, "GET", "/api/v1/album/lookup", url.Values{"term": {"lidarr:" + mbid}}, nil, &found); err != nil {
		return "", err
	}
	var album *lidarrAlbum
	for i := range found {
		if strings.EqualFold(found[i].ForeignAlbumID, mbid) {
			album = &found[i]
			break
		}
	}
	if album == nil {
		return "", fmt.Errorf("album %s: %w", mbid, provider.ErrNotFound)
	}

	// Lidarr can only monitor an album whose artist it already tracks. An album
	// Lidarr has never seen comes back with id 0.
	if album.ID == 0 {
		if album.Artist == nil || album.Artist.ForeignArtistID == "" {
			return "", fmt.Errorf("album %s has no artist to add: %w", mbid, provider.ErrUnavailable)
		}
		if _, err := p.ensureArtist(ctx, album.Artist.ForeignArtistID, "none"); err != nil {
			return "", err
		}
		// Re-resolve now that the artist (and its albums) exist locally.
		found = nil
		if err := p.c.do(ctx, "GET", "/api/v1/album/lookup", url.Values{"term": {"lidarr:" + mbid}}, nil, &found); err != nil {
			return "", err
		}
		album = nil
		for i := range found {
			if strings.EqualFold(found[i].ForeignAlbumID, mbid) && found[i].ID != 0 {
				album = &found[i]
				break
			}
		}
		if album == nil {
			return "", fmt.Errorf("album %s was not adopted by lidarr: %w", mbid, provider.ErrUnavailable)
		}
	}

	if err := p.c.do(ctx, "PUT", "/api/v1/album/monitor", nil,
		monitorRequest{AlbumIDs: []int64{album.ID}, Monitored: true}, nil); err != nil {
		return "", err
	}

	var cmd commandResponse
	if err := p.c.do(ctx, "POST", "/api/v1/command", nil,
		commandRequest{Name: "AlbumSearch", AlbumIDs: []int64{album.ID}}, &cmd); err != nil {
		return "", err
	}

	return strconv.FormatInt(album.ID, 10), nil
}

func (p *Provider) requestArtist(ctx context.Context, mbid string) (int64, error) {
	id, err := p.ensureArtist(ctx, mbid, "all")
	if err != nil {
		return 0, err
	}
	var cmd commandResponse
	if err := p.c.do(ctx, "POST", "/api/v1/command", nil,
		commandRequest{Name: "MissingAlbumSearch", ArtistID: id}, &cmd); err != nil {
		return 0, err
	}
	return id, nil
}

// ensureArtist returns the Lidarr artist id for a MusicBrainz artist id, adding
// the artist if Lidarr does not track it yet.
func (p *Provider) ensureArtist(ctx context.Context, mbid, monitor string) (int64, error) {
	var existing []lidarrArtist
	if err := p.c.do(ctx, "GET", "/api/v1/artist", nil, nil, &existing); err != nil {
		return 0, err
	}
	for _, a := range existing {
		if strings.EqualFold(a.ForeignArtistID, mbid) {
			return a.ID, nil
		}
	}

	var looked []lidarrArtist
	if err := p.c.do(ctx, "GET", "/api/v1/artist/lookup", url.Values{"term": {"lidarr:" + mbid}}, nil, &looked); err != nil {
		return 0, err
	}
	var want *lidarrArtist
	for i := range looked {
		if strings.EqualFold(looked[i].ForeignArtistID, mbid) {
			want = &looked[i]
			break
		}
	}
	if want == nil {
		return 0, fmt.Errorf("artist %s: %w", mbid, provider.ErrNotFound)
	}

	root, err := p.rootFolder(ctx)
	if err != nil {
		return 0, err
	}

	add := lidarrArtist{
		ArtistName:      want.ArtistName,
		ForeignArtistID: want.ForeignArtistID,
		Monitored:       true,
		QualityProfile:  p.opts.QualityProfileID,
		MetadataProfile: p.opts.MetadataProfileID,
		RootFolderPath:  root,
		AddOptions:      &addOptions{Monitor: monitor, SearchForMissingAlbums: false},
	}
	var created lidarrArtist
	if err := p.c.do(ctx, "POST", "/api/v1/artist", nil, add, &created); err != nil {
		return 0, err
	}
	if created.ID == 0 {
		return 0, fmt.Errorf("lidarr accepted artist %s but returned no id: %w", mbid, provider.ErrUnavailable)
	}
	return created.ID, nil
}

func (p *Provider) rootFolder(ctx context.Context) (string, error) {
	p.mu.Lock()
	cached := p.cachedRootPath
	p.mu.Unlock()
	if cached != "" {
		return cached, nil
	}

	var folders []rootFolder
	if err := p.c.do(ctx, "GET", "/api/v1/rootfolder", nil, nil, &folders); err != nil {
		return "", err
	}
	if len(folders) == 0 {
		return "", fmt.Errorf("lidarr has no root folder configured: %w", provider.ErrUnavailable)
	}
	p.mu.Lock()
	p.cachedRootPath = folders[0].Path
	p.mu.Unlock()
	return folders[0].Path, nil
}

// Status implements provider.Provider.
func (p *Provider) Status(ctx context.Context, handle string) (provider.Status, error) {
	if handle == "" {
		return provider.Status{State: model.StatePending}, nil
	}
	if rest, ok := strings.CutPrefix(handle, "artist:"); ok {
		return p.artistStatus(ctx, rest)
	}

	albumID, err := strconv.ParseInt(handle, 10, 64)
	if err != nil {
		return provider.Status{}, fmt.Errorf("bad lidarr handle %q: %w", handle, provider.ErrNotFound)
	}

	var album lidarrAlbum
	if err := p.c.do(ctx, "GET", "/api/v1/album/"+strconv.FormatInt(albumID, 10), nil, nil, &album); err != nil {
		return provider.Status{}, err
	}

	recs, err := p.queueFor(ctx, albumID)
	if err != nil {
		return provider.Status{}, err
	}
	if st, ok := statusFromQueue(recs); ok {
		return st, nil
	}
	return completionStatus(album), nil
}

func (p *Provider) artistStatus(ctx context.Context, idStr string) (provider.Status, error) {
	artistID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return provider.Status{}, fmt.Errorf("bad lidarr handle %q: %w", idStr, provider.ErrNotFound)
	}

	var albums []lidarrAlbum
	if err := p.c.do(ctx, "GET", "/api/v1/album", url.Values{"artistId": {idStr}}, nil, &albums); err != nil {
		return provider.Status{}, err
	}

	var monitored, complete int
	for _, a := range albums {
		if !a.Monitored {
			continue
		}
		monitored++
		if a.Statistics != nil && a.Statistics.TotalTrackCount > 0 &&
			a.Statistics.TrackFileCount >= a.Statistics.TotalTrackCount {
			complete++
		}
	}

	recs, err := p.queueForArtist(ctx, artistID)
	if err != nil {
		return provider.Status{}, err
	}
	if st, ok := statusFromQueue(recs); ok {
		if monitored > 0 {
			st.Detail = fmt.Sprintf("%s (%d of %d albums complete)", st.Detail, complete, monitored)
		}
		return st, nil
	}

	switch {
	case monitored == 0:
		return provider.Status{State: model.StateSearching, Detail: "no monitored albums yet"}, nil
	case complete >= monitored:
		return provider.Status{State: model.StateAvailable,
			Detail: fmt.Sprintf("%d albums complete", complete)}, nil
	default:
		return provider.Status{State: model.StateSearching,
			Detail: fmt.Sprintf("%d of %d albums complete", complete, monitored)}, nil
	}
}

func (p *Provider) queueFor(ctx context.Context, albumID int64) ([]queueRecord, error) {
	var page queuePage
	q := url.Values{
		"albumIds":      {strconv.FormatInt(albumID, 10)},
		"includeAlbum":  {"false"},
		"includeArtist": {"false"},
		"pageSize":      {"50"},
	}
	if err := p.c.do(ctx, "GET", "/api/v1/queue", q, nil, &page); err != nil {
		return nil, err
	}
	out := page.Records[:0:0]
	for _, r := range page.Records {
		if r.AlbumID == 0 || r.AlbumID == albumID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (p *Provider) queueForArtist(ctx context.Context, artistID int64) ([]queueRecord, error) {
	var page queuePage
	q := url.Values{
		"artistIds": {strconv.FormatInt(artistID, 10)},
		"pageSize":  {"50"},
	}
	if err := p.c.do(ctx, "GET", "/api/v1/queue", q, nil, &page); err != nil {
		return nil, err
	}
	return page.Records, nil
}

// statusFromQueue maps Lidarr's download queue onto the contract states. The
// second return value is false when the queue says nothing useful.
func statusFromQueue(recs []queueRecord) (provider.Status, bool) {
	if len(recs) == 0 {
		return provider.Status{}, false
	}

	var totalSize, totalLeft float64
	importing := false
	var failure string
	for _, r := range recs {
		totalSize += r.Size
		totalLeft += r.SizeLeft
		switch strings.ToLower(r.TrackedDownloadState) {
		case "importpending", "importing", "importblocked":
			importing = true
		}
		if strings.EqualFold(r.Status, "completed") && r.SizeLeft == 0 {
			importing = true
		}
		if strings.EqualFold(r.TrackedDownloadStatus, "error") || strings.EqualFold(r.Status, "failed") {
			if r.ErrorMessage != "" {
				failure = r.ErrorMessage
			} else {
				failure = "download failed"
			}
		}
	}

	if failure != "" {
		return provider.Status{State: model.StateFailed, Err: failure}, true
	}
	if importing {
		return provider.Status{State: model.StateImporting, Detail: "importing into the library"}, true
	}

	prog := 0.0
	if totalSize > 0 {
		prog = (totalSize - totalLeft) / totalSize
	}
	prog = min(max(prog, 0), 1)
	detail := fmt.Sprintf("%.0f%% of %s", prog*100, humanBytes(totalSize))
	return provider.Status{State: model.StateDownloading, Progress: &prog, Detail: detail}, true
}

// completionStatus decides, with nothing in the queue, whether the album is
// done or still being looked for.
func completionStatus(a lidarrAlbum) provider.Status {
	if a.Statistics != nil && a.Statistics.TotalTrackCount > 0 {
		s := a.Statistics
		if s.TrackFileCount >= s.TotalTrackCount {
			return provider.Status{
				State:  model.StateAvailable,
				Detail: fmt.Sprintf("%d of %d tracks", s.TrackFileCount, s.TotalTrackCount),
			}
		}
		if s.TrackFileCount > 0 {
			return provider.Status{
				State:  model.StateImporting,
				Detail: fmt.Sprintf("%d of %d tracks", s.TrackFileCount, s.TotalTrackCount),
			}
		}
	}
	if !a.Monitored {
		return provider.Status{State: model.StateCancelled, Detail: "no longer monitored"}
	}
	return provider.Status{State: model.StateSearching, Detail: "looking for a release"}
}

// Cancel implements provider.Provider: stop monitoring and clear anything in
// flight. Lidarr not knowing the handle is not an error.
func (p *Provider) Cancel(ctx context.Context, handle string) error {
	if handle == "" {
		return nil
	}
	if strings.HasPrefix(handle, "artist:") {
		// Leave the artist in place (other requests may depend on it); just
		// stop the in-flight downloads.
		idStr := strings.TrimPrefix(handle, "artist:")
		artistID, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil {
			return nil
		}
		recs, err := p.queueForArtist(ctx, artistID)
		if err != nil && !errors.Is(err, provider.ErrNotFound) {
			return err
		}
		return p.removeFromQueue(ctx, recs)
	}

	albumID, err := strconv.ParseInt(handle, 10, 64)
	if err != nil {
		return nil
	}
	if err := p.c.do(ctx, "PUT", "/api/v1/album/monitor", nil,
		monitorRequest{AlbumIDs: []int64{albumID}, Monitored: false}, nil); err != nil {
		if !errors.Is(err, provider.ErrNotFound) {
			return err
		}
	}
	recs, err := p.queueFor(ctx, albumID)
	if err != nil && !errors.Is(err, provider.ErrNotFound) {
		return err
	}
	return p.removeFromQueue(ctx, recs)
}

func (p *Provider) removeFromQueue(ctx context.Context, recs []queueRecord) error {
	for _, r := range recs {
		q := url.Values{"removeFromClient": {"true"}, "blocklist": {"false"}}
		err := p.c.do(ctx, "DELETE", "/api/v1/queue/"+strconv.FormatInt(r.ID, 10), q, nil, nil)
		if err != nil && !errors.Is(err, provider.ErrNotFound) {
			return err
		}
	}
	return nil
}

func humanBytes(n float64) string {
	const unit = 1024.0
	if n < unit {
		return fmt.Sprintf("%.0f B", n)
	}
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	v := n / unit
	for _, u := range units {
		if v < unit {
			return fmt.Sprintf("%.1f %s", v, u)
		}
		v /= unit
	}
	return fmt.Sprintf("%.1f PiB", v*unit)
}
