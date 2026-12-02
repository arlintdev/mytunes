// Package youtube implements provider.Provider on top of YouTube, via the
// mytunes-ytdl sidecar.
//
// Why a sidecar. yt-dlp needs Python, ffmpeg and a JavaScript runtime (YouTube
// gates playback behind a player challenge that has to be executed). The
// myTunes image is FROM scratch: a 20 MB static binary, non-root, read-only
// rootfs, all capabilities dropped. Pulling that stack into it would trade the
// whole hardening posture for one provider. So the tools live in their own
// small container with a minimal HTTP API on an internal network, no Traefik
// route, and the only read-write mount of the music library — and this package
// is a plain HTTP client. Nothing here execs anything, and the provider has no
// binary dependencies, which is what keeps "a provider is one new package plus
// one registry line" true.
//
// What the provider does with the contract:
//
//   - Search is `ytsearchN:` through the sidecar. YouTube has no album or
//     artist catalogue to search, so every hit is provider.KindVideo: the
//     channel becomes the artist, the title is cleaned of "(Official Video)"
//     noise, and the ref is `provider:youtube:video:<id>`.
//   - Request downloads the audio into the library, keeping YouTube's native
//     codec (normally Opus) rather than transcoding, and tags it. A video is
//     filed as its own single-track album, which is what lets the existing
//     library scanner reconcile the request — see PlaceVideo.
//   - Status maps the sidecar's job states onto the contract's, reporting real
//     progress while downloading. It never claims `available`: the library
//     scanner decides that, as it does for every other provider.
//   - Cancel kills the job and the sidecar removes the partial files.
package youtube

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
)

// Name is the registry key and the ref namespace for this provider.
const Name = "youtube"

// Options configures the provider.
type Options struct {
	// BaseURL is the sidecar, e.g. http://mytunes-ytdl:8098.
	BaseURL string
	// Token, when set, is sent as a bearer token. The sidecar can write to the
	// music library, so on a shared bridge network it is worth requiring one.
	Token string
	// Timeout bounds one sidecar call. Search runs yt-dlp, which takes about a
	// second, so this is generous rather than tight.
	Timeout time.Duration
	// HTTPClient is for tests; nil means a client with Timeout.
	HTTPClient *http.Client
}

// Provider is the YouTube-backed acquisition provider.
type Provider struct {
	c *client
}

var _ provider.Provider = (*Provider)(nil)

// New builds a YouTube provider. It performs no I/O.
func New(opts Options) (*Provider, error) {
	if strings.TrimSpace(opts.BaseURL) == "" {
		return nil, errors.New("youtube: the mytunes-ytdl sidecar URL is required")
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 60 * time.Second
	}
	return &Provider{c: newClient(opts.BaseURL, opts.Token, opts.Timeout, opts.HTTPClient)}, nil
}

// Name implements provider.Provider.
func (p *Provider) Name() string { return Name }

// DisplayName implements provider.DisplayNamer: what a client puts on screen
// for this source. It is the only provider string a client ever renders.
// DisplayName says what a search here finds, not where it comes from. Set
// MYTUNES_PROVIDER_YOUTUBE_DISPLAY_NAME to call it something else.
func (p *Provider) DisplayName() string { return "Songs" }

// Healthy implements provider.Provider: the sidecar is up and has yt-dlp,
// ffmpeg and a JS runtime.
func (p *Provider) Healthy(ctx context.Context) error {
	_, err := p.c.health(ctx)
	return err
}

// videoID is YouTube's id shape: exactly 11 characters of base64url.
var videoID = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

// Search implements provider.Provider.
//
// Every result is KindVideo. A query that is itself a video id is resolved
// directly instead of searched — that is how the API layer puts a human-readable
// artist and title on a request it is creating (httpapi.describeRef hands the
// ref's id back as the query), and it costs one metadata fetch instead of a
// search that would not reliably contain the video.
func (p *Provider) Search(ctx context.Context, q string, kind provider.Kind, limit int) ([]provider.Result, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 25
	}
	if kind == provider.KindArtist {
		// YouTube channels are not artists in any sense worth requesting: you
		// cannot "download a channel" into a music library. Returning nothing
		// is honest, and not an error — an artist search simply has no hits
		// here, which is different from the operation being unsupported.
		return nil, nil
	}

	if videoID.MatchString(q) {
		if v, err := p.c.resolve(ctx, q); err == nil {
			return []provider.Result{p.result(v)}, nil
		} else if !errors.Is(err, provider.ErrNotFound) {
			return nil, err
		}
		// Not a video id after all (an 11-character query can be ordinary
		// words); fall through to a search.
	}

	vids, err := p.c.search(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	out := make([]provider.Result, 0, len(vids))
	for _, v := range vids {
		if v.ID == "" {
			continue
		}
		out = append(out, p.result(v))
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// result maps one video onto the provider-neutral Result. Nothing
// YouTube-shaped escapes: the id is inside the opaque ref, and the client sees
// only an artist, a title and a year.
func (p *Provider) result(v video) provider.Result {
	place := Place(metaOf(v))
	return provider.Result{
		Ref:    provider.MakeRef(Name, provider.KindVideo, v.ID),
		Type:   provider.KindVideo,
		Title:  place.Title,
		Artist: place.Artist,
		Year:   yearFromUploadDate(v.Uploaded),
		ArtURL: thumbnailURL(v.ID),
	}
}

func metaOf(v video) Meta {
	return Meta{Title: v.Title, Channel: v.Channel, Track: v.Track, Artist: v.Artist}
}

// thumbnailURL is YouTube's stable thumbnail path for a video id. It is served
// to the app as an absolute art_url, which §5 already allows for provider
// artwork, so no image is proxied through myTunes.
func thumbnailURL(id string) string {
	if !videoID.MatchString(id) {
		return ""
	}
	return "https://i.ytimg.com/vi/" + id + "/hqdefault.jpg"
}

// yearFromUploadDate reads the year out of yt-dlp's "YYYYMMDD". An upload date
// is not a release year, but it is the only date YouTube offers and it is
// better than nothing in a list sorted by year.
func yearFromUploadDate(s string) *int {
	if len(s) < 4 {
		return nil
	}
	y, err := strconv.Atoi(s[:4])
	if err != nil || y < 1900 || y > 2200 {
		return nil
	}
	return &y
}

// Request implements provider.Provider: resolve the video, decide where it
// belongs in the library, and hand the download to the sidecar. The returned
// handle is the sidecar's job id.
func (p *Provider) Request(ctx context.Context, ref string) (string, error) {
	parsed, err := provider.ParseRef(ref)
	if err != nil {
		return "", err
	}
	if parsed.Provider != Name {
		return "", fmt.Errorf("ref %q is not a youtube ref: %w", ref, provider.ErrNotFound)
	}
	if parsed.Kind != provider.KindVideo {
		return "", fmt.Errorf("youtube cannot request kind %q, only video: %w",
			parsed.Kind, provider.ErrUnsupported)
	}
	if !videoID.MatchString(parsed.ID) {
		return "", fmt.Errorf("ref %q does not carry a youtube video id: %w", ref, provider.ErrNotFound)
	}

	// Resolve the metadata rather than trusting anything a client sent: the
	// artist, album and title written to disk must be derived from YouTube's
	// own metadata, by the same functions Search used, or the request's
	// recorded artist/title would not match the tags and the library scanner
	// could never reconcile it.
	v, err := p.c.resolve(ctx, parsed.ID)
	if err != nil {
		return "", err
	}
	place := Place(metaOf(v))

	created, err := p.c.createJob(ctx, jobSpec{
		VideoID:  parsed.ID,
		Dir:      place.Dir,
		Filename: place.Filename,
		Tags: jobTags{
			Artist: place.Artist,
			Album:  place.Album,
			Title:  place.Title,
		},
	})
	if err != nil {
		return "", err
	}
	if created.ID == "" {
		return "", fmt.Errorf("youtube sidecar accepted the job but returned no id: %w",
			provider.ErrUnavailable)
	}
	return created.ID, nil
}

// Status implements provider.Provider.
//
// The sidecar's vocabulary is deliberately its own, and this is the only place
// that translates it. An unrecognised state is reported as pending with the raw
// state in the detail: a sidecar that learns a new state must never make a
// client see an invalid one, which §4 of the contract promises.
func (p *Provider) Status(ctx context.Context, handle string) (provider.Status, error) {
	if handle == "" {
		return provider.Status{State: model.StatePending}, nil
	}

	job, err := p.c.job(ctx, handle)
	if err != nil {
		return provider.Status{}, err
	}

	switch job.State {
	case "queued":
		return provider.Status{State: model.StateSearching, Detail: detailOr(job, "queued")}, nil

	case "downloading":
		prog := 0.0
		if job.Progress != nil {
			prog = min(max(*job.Progress, 0), 1)
		}
		return provider.Status{
			State:    model.StateDownloading,
			Progress: &prog,
			Detail:   detailOr(job, fmt.Sprintf("%.0f%% downloaded", prog*100)),
		}, nil

	case "importing":
		return provider.Status{State: model.StateImporting, Detail: detailOr(job, "tagging and filing the audio")}, nil

	case "done":
		// The audio is on disk and tagged. It is deliberately *not* reported
		// available: only the library scanner decides what is playable, and
		// until it has indexed the file there would be nothing to play.
		//
		// Path carries the file the sidecar wrote, relative to the music root
		// — both containers mount the same library, so the path is meaningful
		// on this side too. It is what lets the server scan that one directory
		// now rather than leaving the download unplayable until the next
		// scheduled sweep.
		return provider.Status{
			State:  model.StateImporting,
			Detail: "waiting for the library scan",
			Path:   job.Path,
		}, nil

	case "failed":
		msg := strings.TrimSpace(job.Error)
		if msg == "" {
			msg = "the download failed"
		}
		return provider.Status{State: model.StateFailed, Err: msg, Detail: job.Detail}, nil

	case "cancelled":
		return provider.Status{State: model.StateCancelled, Detail: detailOr(job, "cancelled")}, nil

	default:
		return provider.Status{
			State:  model.StatePending,
			Detail: fmt.Sprintf("the sidecar reports an unfamiliar state (%q)", job.State),
		}, nil
	}
}

func detailOr(job jobStatus, fallback string) string {
	if d := strings.TrimSpace(job.Detail); d != "" {
		return d
	}
	return fallback
}

// Cancel implements provider.Provider: kill the download and drop its partial
// files. A handle the sidecar has forgotten — it keeps jobs in memory, so a
// restart forgets them all — is not an error.
func (p *Provider) Cancel(ctx context.Context, handle string) error {
	if handle == "" {
		return nil
	}
	if err := p.c.cancelJob(ctx, handle); err != nil && !errors.Is(err, provider.ErrNotFound) {
		return err
	}
	return nil
}
