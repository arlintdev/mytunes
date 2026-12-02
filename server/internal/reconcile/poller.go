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
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// Poller reconciles request state against provider state.
type Poller struct {
	store    *store.Store
	registry *provider.Registry
	log      *slog.Logger
}

// New builds a Poller.
func New(st *store.Store, reg *provider.Registry, log *slog.Logger) *Poller {
	if log == nil {
		log = slog.Default()
	}
	return &Poller{store: st, registry: reg, log: log}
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
	for _, req := range open {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p.pollOne(ctx, req)
	}
	return nil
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
		handle, err := prov.Request(ctx, req.Ref)
		switch {
		case errors.Is(err, provider.ErrUnsupported):
			log.DebugContext(ctx, "provider cannot submit requests; leaving at pending")
			return
		case err != nil:
			log.WarnContext(ctx, "submitting request to provider failed", "err", err)
			return
		}
		if handle == "" {
			// Nothing to poll (the manual provider, for instance).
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
