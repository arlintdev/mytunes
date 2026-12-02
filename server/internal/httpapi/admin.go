package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/config"
	"github.com/austinarlint/mytunes/server/internal/library"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
)

type healthResponse struct {
	Status    string             `json:"status"`
	Version   string             `json:"version"`
	Library   model.LibraryStats `json:"library"`
	Providers []provider.Health  `json:"providers"`
}

// handleHealth implements §8. It is unauthenticated and must never fail: a
// monitoring endpoint that 500s when the database hiccups tells you less than
// one that says which part is unwell.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) error {
	status := "ok"

	stats, err := s.Store.Stats(r.Context())
	if err != nil {
		s.log.ErrorContext(r.Context(), "health: library stats failed", "err", err)
		status = "degraded"
	}

	// Cap provider probes: /healthz must answer promptly even when a provider
	// is a black hole.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	providers := s.Registry.Health(ctx)

	return writeJSON(w, http.StatusOK, healthResponse{
		Status:    status,
		Version:   config.Version,
		Library:   stats,
		Providers: providers,
	})
}

type scanResponse struct {
	Started bool           `json:"started"`
	Result  library.Result `json:"result"`
}

// handleAdminScan triggers an on-demand library scan.
//
// This endpoint is an addition to the contract (see §10): the task requires a
// way to rescan without waiting for the interval, and the app may offer it to
// an admin after dropping files in by hand.
func (s *Server) handleAdminScan(w http.ResponseWriter, r *http.Request) error {
	if s.Scanner == nil {
		return apierr.Internal(errors.New("no scanner configured"), "scanning is not available")
	}

	wait, err := queryBool(r, "wait")
	if err != nil {
		return err
	}

	if !wait {
		if s.Scanner.Scanning() {
			return apierr.Conflict("a library scan is already in progress")
		}
		// Detach from the request context: the scan must outlive the response.
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 6*time.Hour)
			defer cancel()
			if _, err := s.Scanner.Scan(ctx); err != nil && !errors.Is(err, library.ErrBusy) {
				s.log.ErrorContext(ctx, "admin-triggered scan failed", "err", err)
			}
		}()
		return writeJSON(w, http.StatusAccepted, scanResponse{Started: true})
	}

	res, err := s.Scanner.Scan(r.Context())
	if errors.Is(err, library.ErrBusy) {
		return apierr.Conflict("a library scan is already in progress")
	}
	if err != nil {
		return apierr.Internal(err, "the library scan failed")
	}
	return writeJSON(w, http.StatusOK, scanResponse{Started: true, Result: res})
}
