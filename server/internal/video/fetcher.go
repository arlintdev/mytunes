// Package video finds and fetches songs' music videos (docs/API.md §18).
//
// A video is found on request — a person asks for one song's video, or an
// album's — never for the whole library behind anyone's back: a music video is
// 60 to 120 MB, against a few for the song, and a library of a few thousand
// songs would quietly become a few hundred gigabytes.
//
// The work runs here, in the server, rather than in the client: the search,
// the choice of upload and the download are the same for every device, and a
// phone that asked and then went to sleep still gets its video.
//
// The sidecar does the fetching. This package searches it, chooses (Choose),
// starts a "video" job, follows it, and records the outcome on the track's
// track_videos row, which is what the API reports and what /sync watches.
package video

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/audio"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// Dir is the hidden folder under the music root the sidecar files videos in.
const Dir = ".mytunes-video"

// maxAttempts bounds how often a video whose job vanished (the sidecar
// restarted mid-download) is started again before it is called failed.
const maxAttempts = 3

// Fetcher finds and fetches music videos.
type Fetcher struct {
	store     *store.Store
	sidecar   *client
	musicRoot string
	maxHeight int
	log       *slog.Logger
	wake      chan struct{}
}

// New builds a Fetcher that uses the sidecar at baseURL.
func New(st *store.Store, baseURL, token, musicRoot string, maxHeight int, log *slog.Logger) *Fetcher {
	if log == nil {
		log = slog.Default()
	}
	return &Fetcher{
		store:     st,
		sidecar:   newClient(baseURL, token),
		musicRoot: musicRoot,
		maxHeight: maxHeight,
		log:       log,
		wake:      make(chan struct{}, 1),
	}
}

// Request asks for one track's video. It reports whether a search started;
// one already available or under way is left as it is.
func (f *Fetcher) Request(ctx context.Context, trackID, userID int64) (bool, error) {
	started, err := f.store.RequestVideo(ctx, trackID, userID)
	if err == nil && started {
		f.poke()
	}
	return started, err
}

func (f *Fetcher) poke() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// Run works through the videos asked for until ctx ends.
func (f *Fetcher) Run(ctx context.Context) {
	f.log.Info("music videos enabled", "max_height", f.maxHeight)
	for {
		busy := f.Step(ctx)
		wait := 30 * time.Second
		if busy {
			wait = 2 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-f.wake:
		case <-time.After(wait):
		}
	}
}

// Step advances every pending video by one move and reports whether any are
// still pending. Run calls it on a timer; tests call it directly.
func (f *Fetcher) Step(ctx context.Context) bool {
	pending, err := f.store.PendingVideos(ctx)
	if err != nil {
		if ctx.Err() == nil {
			f.log.Warn("reading pending music videos failed", "err", err)
		}
		return false
	}
	for _, w := range pending {
		if ctx.Err() != nil {
			return false
		}
		var err error
		if w.JobID == "" {
			err = f.find(ctx, w)
		} else {
			err = f.follow(ctx, w)
		}
		if err != nil && ctx.Err() == nil {
			// The sidecar is down or busy. The row is left as it was and
			// tried again on the next pass.
			f.log.Warn("music video: will retry", "track_id", w.TrackID, "err", err)
		}
	}
	return len(pending) > 0
}

// find searches for the video, chooses one, and starts fetching it.
func (f *Fetcher) find(ctx context.Context, w store.VideoWork) error {
	song := Song{Title: w.Title, Artist: w.Artist, DurationS: w.DurationS}
	results, err := f.sidecar.search(ctx, Query(song))
	if err != nil {
		return err
	}
	c, ok := Choose(song, results)
	if !ok {
		f.log.Info("music video: no match", "track_id", w.TrackID, "artist", w.Artist, "title", w.Title,
			"candidates", len(results))
		return f.store.UpdateVideo(ctx, w.TrackID, store.VideoUpdate{
			Status: model.VideoNotFound,
			Error:  "No official video for this song turned up.",
		})
	}

	// Already filed for another copy of the song, or before the library was
	// rebuilt: no need to fetch it again.
	if done, err := f.existing(ctx, w, c.ID); done || err != nil {
		return err
	}

	j, err := f.sidecar.start(ctx, c.ID, f.maxHeight)
	if err != nil {
		return err
	}
	f.log.Info("music video: fetching", "track_id", w.TrackID, "artist", w.Artist, "title", w.Title,
		"source", c.ID, "upload", c.Title, "channel", c.Channel)
	zero := 0.0
	return f.store.UpdateVideo(ctx, w.TrackID, store.VideoUpdate{
		Status:   model.VideoDownloading,
		SourceID: c.ID,
		JobID:    j.ID,
		Progress: &zero,
		Attempts: w.Attempts + 1,
	})
}

// follow checks on a fetch under way.
func (f *Fetcher) follow(ctx context.Context, w store.VideoWork) error {
	j, err := f.sidecar.job(ctx, w.JobID)
	if errors.Is(err, errJobGone) {
		if done, err := f.existing(ctx, w, w.SourceID); done || err != nil {
			return err
		}
		if w.Attempts >= maxAttempts {
			return f.failed(ctx, w, "The download kept being interrupted.")
		}
		// Start again from the search; the next pass picks it up.
		return f.store.UpdateVideo(ctx, w.TrackID, store.VideoUpdate{
			Status: model.VideoSearching, Attempts: w.Attempts,
		})
	}
	if err != nil {
		return err
	}

	switch j.State {
	case "done":
		abs, err := f.inside(j.Path)
		if err != nil {
			return f.failed(ctx, w, "The download service filed the video somewhere unexpected.")
		}
		u := store.VideoUpdate{Status: model.VideoAvailable, SourceID: w.SourceID, Path: abs, Attempts: w.Attempts}
		if j.Video != nil {
			u.Width, u.Height, u.DurationS = j.Video.Width, j.Video.Height, j.Video.Duration
		}
		if fi, err := os.Stat(abs); err == nil {
			u.Size = fi.Size()
		} else {
			return f.failed(ctx, w, "The video was downloaded but can't be read.")
		}
		f.log.Info("music video: available", "track_id", w.TrackID, "path", abs,
			"width", u.Width, "height", u.Height, "size", u.Size)
		return f.store.UpdateVideo(ctx, w.TrackID, u)
	case "failed", "cancelled":
		msg := strings.TrimSpace(j.Error)
		if msg == "" {
			msg = "The video could not be downloaded."
		}
		return f.failed(ctx, w, msg)
	default:
		return f.store.UpdateVideo(ctx, w.TrackID, store.VideoUpdate{
			Status: model.VideoDownloading, SourceID: w.SourceID, JobID: w.JobID,
			Progress: j.Progress, Attempts: w.Attempts,
		})
	}
}

// existing marks the video available when its file is already on disk.
func (f *Fetcher) existing(ctx context.Context, w store.VideoWork, sourceID string) (bool, error) {
	if sourceID == "" {
		return false, nil
	}
	abs := filepath.Join(f.musicRoot, Dir, sourceID+".mp4")
	fi, err := os.Stat(abs)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return false, nil
	}
	u := store.VideoUpdate{Status: model.VideoAvailable, SourceID: sourceID, Path: abs, Size: fi.Size(), Attempts: w.Attempts}
	// The width and height are not recoverable without a video parser, and
	// are only a hint to the client; the length is, from the MP4 header.
	if p, err := audio.Read(abs); err == nil {
		u.DurationS = p.DurationS
	}
	f.log.Info("music video: already on disk", "track_id", w.TrackID, "path", abs)
	return true, f.store.UpdateVideo(ctx, w.TrackID, u)
}

func (f *Fetcher) failed(ctx context.Context, w store.VideoWork, msg string) error {
	f.log.Warn("music video: failed", "track_id", w.TrackID, "source", w.SourceID, "error", msg)
	return f.store.UpdateVideo(ctx, w.TrackID, store.VideoUpdate{
		Status: model.VideoFailed, SourceID: w.SourceID, Error: msg, Attempts: w.Attempts,
	})
}

// inside resolves a path the sidecar reported against the music root, and
// refuses one that is not a video in the videos folder: the sidecar is
// trusted to fetch, not to tell this process which file to serve.
func (f *Fetcher) inside(rel string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(rel))
	if filepath.IsAbs(clean) || filepath.Dir(clean) != Dir || filepath.Ext(clean) != ".mp4" {
		return "", fmt.Errorf("unexpected video path %q", rel)
	}
	return filepath.Join(f.musicRoot, clean), nil
}
