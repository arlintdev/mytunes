// Package reconcile polls the active providers about open requests.
//
// It is one of two independent routes by which a request completes; the other is
// the library scanner noticing the audio on disk. Neither depends on the other,
// which is the point: a provider that forgets a request does not strand it, and
// a request whose provider has been removed from the registry simply stops being
// polled rather than erroring forever.
package reconcile

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// Rescanner is told when a provider has finished writing audio, so the library
// can index it immediately instead of at the next scheduled scan.
//
// It is an interface, and optional, for the same reason the provider contract
// is one: the poller must not know that a library scanner exists, let alone
// that it debounces. library.ScanTrigger implements it.
type Rescanner interface {
	// RequestScan asks for a path (relative to the music root, empty for the
	// whole library) to be scanned soon. It must not block.
	RequestScan(dir string)
}

// Poller reconciles request state against provider state.
type Poller struct {
	store    *store.Store
	registry *provider.Registry
	log      *slog.Logger
	rescan   Rescanner

	// mu guards asked, which records the scan already requested for a request
	// so that a finished download does not re-trigger a scan on every tick
	// when the library cannot match it.
	mu    sync.Mutex
	asked map[int64]string
}

// New builds a Poller.
func New(st *store.Store, reg *provider.Registry, log *slog.Logger) *Poller {
	if log == nil {
		log = slog.Default()
	}
	return &Poller{store: st, registry: reg, log: log, asked: make(map[int64]string)}
}

// WithRescanner attaches r, which is notified when a provider finishes writing.
// Without one the poller behaves exactly as before: requests complete on the
// scheduled scan.
func (p *Poller) WithRescanner(r Rescanner) *Poller {
	p.rescan = r
	return p
}

// Run polls every interval until ctx is cancelled.
func (p *Poller) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// One pass immediately, so a restart picks up anything that moved while the
	// process was down.
	if err := p.Once(ctx); err != nil && !errors.Is(err, context.Canceled) {
		p.log.ErrorContext(ctx, "request reconciliation failed", "err", err)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := p.Once(ctx); err != nil && !errors.Is(err, context.Canceled) {
				p.log.ErrorContext(ctx, "request reconciliation failed", "err", err)
			}
		}
	}
}

// Once makes a single reconciliation pass over every open request.
func (p *Poller) Once(ctx context.Context) error {
	open, err := p.store.OpenRequests(ctx)
	if err != nil {
		return err
	}
	p.forgetClosed(open)
	for _, req := range open {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p.pollOne(ctx, req)
	}
	return nil
}

// forgetClosed drops scan bookkeeping for requests that are no longer open, so
// the map tracks the open set rather than growing for the life of the process.
func (p *Poller) forgetClosed(open []model.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.asked) == 0 {
		return
	}
	stillOpen := make(map[int64]bool, len(open))
	for _, req := range open {
		stillOpen[req.ID] = true
	}
	for id := range p.asked {
		if !stillOpen[id] {
			delete(p.asked, id)
		}
	}
}

func (p *Poller) pollOne(ctx context.Context, req model.Request) {
	log := p.log.With("request_id", req.ID, "provider", req.Provider)

	prov, err := p.registry.Get(req.Provider)
	if err != nil {
		// The provider this request was made through is no longer configured.
		// Leave the request alone: the scanner can still complete it, and
		// failing it would lose a legitimate pending wish.
		log.DebugContext(ctx, "no provider registered for request; leaving to the scanner")
		return
	}

	// A request that was never handed to the provider goes out now. This is how
	// a request survives the provider being down at the moment it was created.
	if req.ProviderRequestID == "" && req.Status == model.StatePending {
		// `req` was read at the start of this pass and may already be stale:
		// the request handler could be submitting it right now, and would set
		// the handle a moment from now. The claim is taken against the row as
		// it is at this instant, so only one of the two ever submits. Without
		// it, a tick landing in the seconds a new request spends being
		// submitted sent it twice — and the library got the song twice.
		claimed, err := p.store.ClaimSubmission(ctx, req.ID)
		if err != nil {
			log.WarnContext(ctx, "claiming the request for submission failed", "err", err)
			return
		}
		if !claimed {
			log.DebugContext(ctx, "request is being submitted elsewhere; leaving it")
			return
		}
		handle, err := prov.Request(ctx, req.Ref)
		switch {
		case errors.Is(err, provider.ErrUnsupported):
			_ = p.store.ReleaseSubmission(ctx, req.ID)
			log.DebugContext(ctx, "provider cannot submit requests; leaving at pending")
			return
		case err != nil:
			_ = p.store.ReleaseSubmission(ctx, req.ID)
			log.WarnContext(ctx, "submitting request to provider failed", "err", err)
			return
		}
		if handle == "" {
			// Nothing to poll (the manual provider, for instance).
			_ = p.store.ReleaseSubmission(ctx, req.ID)
			return
		}
		if err := p.store.SetProviderRequestID(ctx, req.ID, handle); err != nil {
			log.ErrorContext(ctx, "recording provider handle failed", "err", err)
			return
		}
		req.ProviderRequestID = handle
		log.InfoContext(ctx, "request submitted to provider")
	}

	if req.ProviderRequestID == "" {
		return
	}

	st, err := prov.Status(ctx, req.ProviderRequestID)
	switch {
	case errors.Is(err, provider.ErrUnsupported):
		return
	case errors.Is(err, provider.ErrNotFound):
		// The provider has forgotten this request. Do not fail it: the scanner
		// may still find the audio, which is exactly the case the contract
		// cares about.
		log.InfoContext(ctx, "provider no longer knows this request; leaving to the scanner")
		return
	case err != nil:
		log.WarnContext(ctx, "polling provider failed", "err", err)
		return
	}

	if !st.State.Valid() {
		log.WarnContext(ctx, "provider reported an unknown state", "state", string(st.State))
		return
	}

	// A provider that has finished writing is the earliest moment the audio
	// can be indexed. Ask for a scan before the early returns below: a job
	// that reported "done" keeps reporting it, so by the second tick the
	// status has stopped changing and the request would otherwise sit here
	// until the next scheduled sweep.
	if req.Status != model.StateAvailable {
		p.requestScan(ctx, req, st)
	}

	// A request already marked available by the scanner must not be dragged
	// backwards by a provider that is still catching up.
	if req.Status == model.StateAvailable {
		return
	}

	if sameStatus(req, st) {
		return
	}

	upd := store.StatusUpdate{
		Status:   st.State,
		Progress: st.Progress,
		Detail:   st.Detail,
	}
	if st.State == model.StateFailed {
		msg := st.Err
		if msg == "" {
			msg = "the provider gave up on this request"
		}
		upd.Error = &msg
	}
	if st.State == model.StateAvailable {
		// Trust the library, not the provider, for the album id: look it up
		// and leave album_id nil if the scan has not caught up yet. A client
		// polling again shortly will see it filled in.
		if album, err := p.store.FindAlbum(ctx, req.Artist, req.Title); err == nil {
			upd.AlbumID = &album.ID
		} else {
			// The provider thinks it is done but the library has not indexed it
			// yet. Report importing rather than a done state with nothing to
			// play, which would be a dead end in the app.
			upd.Status = model.StateImporting
			upd.Detail = "waiting for the library scan"
		}
	}

	if err := p.store.UpdateRequestStatus(ctx, req.ID, upd); err != nil {
		log.ErrorContext(ctx, "updating request status failed", "err", err)
		return
	}
	log.InfoContext(ctx, "request status updated",
		"from", string(req.Status), "to", string(upd.Status), "detail", upd.Detail)
}

// requestScan asks for a library scan when a provider reports that it has
// finished writing, at most once per request and path.
//
// "Finished" is either a path — a provider saying where the audio landed, which
// is as close to a completion event as the contract has — or a claim of
// `available`, which a provider may make while the library has not indexed
// anything yet. Both mean the same thing here: there is something new on disk
// worth looking at.
func (p *Poller) requestScan(ctx context.Context, req model.Request, st provider.Status) {
	if p.rescan == nil {
		return
	}
	if st.Path == "" && st.State != model.StateAvailable {
		return
	}

	p.mu.Lock()
	if prev, done := p.asked[req.ID]; done && prev == st.Path {
		p.mu.Unlock()
		return
	}
	p.asked[req.ID] = st.Path
	p.mu.Unlock()

	p.log.InfoContext(ctx, "provider finished writing; asking for a library scan",
		"request_id", req.ID, "provider", req.Provider, "path", st.Path)
	p.rescan.RequestScan(st.Path)
}

// sameStatus reports whether a provider's report adds nothing, so the poller
// does not rewrite rows (and log lines) every tick.
func sameStatus(req model.Request, st provider.Status) bool {
	if req.Status != st.State || req.StatusDetail != st.Detail {
		return false
	}
	switch {
	case req.Progress == nil && st.Progress == nil:
		return true
	case req.Progress == nil || st.Progress == nil:
		return false
	default:
		// Ignore sub-percent churn in a download's progress.
		d := *req.Progress - *st.Progress
		return d < 0.005 && d > -0.005
	}
}
