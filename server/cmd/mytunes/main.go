// Command mytunes is the myTunes backend: a personal music service that
// searches for music through a pluggable acquisition provider, watches it land
// on disk, scans it into a library and serves it back for playback.
//
// Configuration is entirely by environment variable; see README.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/austinarlint/mytunes/server/internal/artwork"
	"github.com/austinarlint/mytunes/server/internal/auth"
	"github.com/austinarlint/mytunes/server/internal/catalog"
	"github.com/austinarlint/mytunes/server/internal/catalog/deezer"
	"github.com/austinarlint/mytunes/server/internal/catalog/lastfm"
	"github.com/austinarlint/mytunes/server/internal/catalog/musicbrainz"
	"github.com/austinarlint/mytunes/server/internal/config"
	"github.com/austinarlint/mytunes/server/internal/httpapi"
	"github.com/austinarlint/mytunes/server/internal/library"
	"github.com/austinarlint/mytunes/server/internal/oidc"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/provider/fake"
	"github.com/austinarlint/mytunes/server/internal/provider/lidarr"
	"github.com/austinarlint/mytunes/server/internal/provider/manual"
	"github.com/austinarlint/mytunes/server/internal/provider/youtube"
	"github.com/austinarlint/mytunes/server/internal/reconcile"
	"github.com/austinarlint/mytunes/server/internal/store"
	"github.com/austinarlint/mytunes/server/internal/trash"
	"github.com/austinarlint/mytunes/server/internal/video"
)

func main() {
	// -healthcheck exists for the container health check: the final image is
	// built FROM scratch and so has no shell and no curl. It probes the local
	// /healthz and exits 0 or 1.
	healthcheck := flag.Bool("healthcheck", false,
		"probe the local /healthz endpoint and exit 0 if healthy")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(config.Version)
		return
	}
	if *healthcheck {
		if err := probeHealth(); err != nil {
			fmt.Fprintf(os.Stderr, "mytunes: unhealthy: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if err := run(); err != nil {
		// Configuration errors must be loud: a service that boots with a
		// default signing key is worse than one that refuses to boot.
		slog.Error("mytunes failed to start", "err", err)
		fmt.Fprintf(os.Stderr, "\nmytunes: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log := newLogger(cfg.LogLevel)
	slog.SetDefault(log)

	if err := cfg.EnsureDirs(); err != nil {
		return err
	}

	// Signals cancel the root context; everything else hangs off it.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	// Every track's gain is derived on read from its stored measurement and
	// this target, so changing the target takes effect on the next request
	// with no re-analysis. See store.Store.loudnessTarget.
	st.SetLoudnessTarget(cfg.LoudnessTargetLUFS)

	if err := bootstrapAdmin(ctx, st, cfg, log); err != nil {
		return err
	}

	signer, err := auth.NewSigner(cfg.JWTSecret, cfg.AccessTokenTTL)
	if err != nil {
		return err
	}
	streamSigner, err := auth.NewStreamSigner(cfg.StreamSecret, cfg.StreamTokenTTL)
	if err != nil {
		return err
	}

	registry, err := buildRegistry(cfg)
	if err != nil {
		return err
	}

	artCache, err := artwork.NewCache(cfg.ArtworkCache)
	if err != nil {
		return err
	}

	// Deleting a track moves its audio here rather than unlinking it. The bin
	// is outside the music root (config.Load refuses otherwise) so the scanner
	// cannot re-index what was deleted, and the scan tick below sweeps
	// anything past its retention.
	bin := trash.New(cfg.TrashDir, cfg.MusicRoot, cfg.TrashRetention, log)
	remover := library.NewRemover(st, bin, cfg.MusicRoot, log)

	// The remover is both: it enforces the trash retention on the tick, and it
	// retires a track that a replacement has superseded. Without it a
	// replacement still lands and the original is simply left alone.
	scanner := library.NewScanner(st, cfg.MusicRoot, log).
		WithSweeper(remover).
		WithTrackDeleter(remover)

	// A provider finishing a download is the earliest the audio can be
	// indexed; without this the request waits out MYTUNES_SCAN_INTERVAL (an
	// hour by default) with the file already on disk. The trigger coalesces a
	// batch of completions into one scan, and the scheduled sweep below is
	// still the backstop.
	scanTrigger := library.NewScanTrigger(cfg.ScanDebounce, log, func(dirs []string) {
		scanner.ScanTargets(ctx, dirs)
	})
	poller := reconcile.New(st, registry, log).WithRescanner(scanTrigger)
	limiter := auth.NewLoginLimiter()

	// Sign-in providers. Discovery is lazy (see the oidc package), so an
	// identity provider that is down at boot does not stop the server: its
	// button fails when tapped and works once the provider is back.
	oidcRegistry, err := oidc.NewRegistry(cfg.PublicURL, cfg.OIDCProviders)
	if err != nil {
		return err
	}
	if names := oidcRegistry.Names(); len(names) > 0 {
		log.Info("oidc sign-in configured", "providers", names, "public_url", cfg.PublicURL)
	}

	// Music videos, when the sidecar that fetches them is configured.
	var videos *video.Fetcher
	if cfg.Videos {
		videos = video.New(st, cfg.YTDLURL, cfg.YTDLToken, cfg.MusicRoot, cfg.VideoMaxHeight, log)
	}

	// Catalogs: the music databases artist pages come from. All three are
	// registered; which are on is the admin's choice (Settings), starting from
	// MYTUNES_CATALOGS.
	catalog.SetVersion(config.Version)
	catalogs, err := catalog.NewService(ctx, st, log, cfg.Catalogs,
		musicbrainz.New(musicbrainz.Options{}),
		deezer.New(deezer.Options{}),
		lastfm.New(lastfm.Options{APIKey: cfg.LastFMAPIKey}),
	)
	if err != nil {
		return err
	}
	if on := catalogs.Enabled(); len(on) > 0 {
		log.Info("catalogs enabled", "catalogs", on)
	}

	srv, err := httpapi.New(httpapi.Deps{
		Store:        st,
		Catalogs:     catalogs,
		Signer:       signer,
		StreamSigner: streamSigner,
		Limiter:      limiter,
		Registry:     registry,
		Scanner:      scanner,
		Remover:      remover,
		Artwork:      artCache,
		OIDC:         oidcRegistry,
		Videos:       videos,
		Config:       cfg,
		Logger:       log,
	})
	if err != nil {
		return err
	}

	httpServer := &http.Server{
		Addr:    cfg.ListenAddr,
		Handler: srv.Handler(),
		// No WriteTimeout: a client streaming a long FLAC over a slow
		// connection is a legitimate, long-lived write, and a write deadline
		// would cut it off mid-track.
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       2 * time.Minute,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	// Background workers. Each takes the root context, so a signal stops them.
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		scanner.Run(ctx, cfg.ScanInterval, cfg.ScanOnStart)
	}()
	go func() {
		defer wg.Done()
		poller.Run(ctx, cfg.PollInterval)
	}()
	go func() {
		defer wg.Done()
		runHousekeeping(ctx, st, limiter, log)
	}()
	if videos != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			videos.Run(ctx)
		}()
	}

	log.Info("mytunes starting",
		"version", config.Version,
		"listen", cfg.ListenAddr,
		"music_root", cfg.MusicRoot,
		"data_dir", cfg.DataDir,
		"trash_dir", cfg.TrashDir,
		"trash_retention", cfg.TrashRetention.String(),
		"active_provider", cfg.ProviderName,
		"providers", strings.Join(registry.Names(), ","),
		"scan_interval", cfg.ScanInterval.String(),
		"scan_debounce", cfg.ScanDebounce.String(),
		"poll_interval", cfg.PollInterval.String(),
		"access_token_ttl", cfg.AccessTokenTTL.String(),
		"refresh_grace", cfg.RefreshGrace.String())

	serveErr := make(chan error, 1)
	go func() {
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
			return
		}
		serveErr <- nil
	}()

	select {
	case err := <-serveErr:
		if err != nil {
			return fmt.Errorf("http server: %w", err)
		}
	case <-ctx.Done():
		log.Info("shutdown signal received; draining connections")
	}

	// Give in-flight requests — including a track someone is mid-way through
	// streaming — a chance to finish.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Warn("graceful shutdown timed out", "err", err)
		_ = httpServer.Close()
	}

	stop() // release the signal handler so a second Ctrl-C kills us outright
	wg.Wait()
	log.Info("mytunes stopped")
	return nil
}

// buildRegistry wires up the providers.
//
// Adding a provider is one import and one Register call. Nothing else in the
// service needs to change — that is the whole bargain of the abstraction.
//
// MYTUNES_PROVIDER is a list, not a choice: the first name is active (it serves
// new searches and requests) and every name is registered, so refs minted by a
// provider that is no longer first still route to it and /healthz reports each
// backend separately.
func buildRegistry(cfg *config.Config) (*provider.Registry, error) {
	reg := provider.NewRegistry()

	selected := make(map[string]bool, len(cfg.ProviderNames))
	for _, name := range cfg.ProviderNames {
		selected[name] = true
	}

	// The YouTube provider is an HTTP client to the mytunes-ytdl sidecar: it
	// execs nothing and has no binary dependencies, which is what lets the
	// myTunes image stay FROM scratch while yt-dlp, ffmpeg and Node live in
	// their own container.
	if selected["youtube"] {
		p, err := youtube.New(youtube.Options{
			BaseURL: cfg.YTDLURL,
			Token:   cfg.YTDLToken,
		})
		if err != nil {
			return nil, err
		}
		if err := reg.Register(p); err != nil {
			return nil, err
		}
	}

	// Selected, not merely configured. Leaving Lidarr's credentials in the
	// environment must not register it behind the operator's back: whatever
	// MYTUNES_PROVIDER lists is exactly what GET /api/v1/providers reports,
	// and therefore exactly what the app offers. Taking a provider out of
	// that list is how you turn it off.
	if selected["lidarr"] && cfg.LidarrURL != "" && cfg.LidarrAPIKey != "" {
		p, err := lidarr.New(lidarr.Options{
			BaseURL:           cfg.LidarrURL,
			APIKey:            cfg.LidarrAPIKey,
			RootFolder:        cfg.LidarrRootFolder,
			QualityProfileID:  cfg.LidarrQualityID,
			MetadataProfileID: cfg.LidarrMetadataID,
		})
		if err != nil {
			return nil, err
		}
		if err := reg.Register(p); err != nil {
			return nil, err
		}
	}

	// The manual provider is always registered: it costs nothing and it means a
	// deployment with no acquisition backend still accepts requests that the
	// scanner can satisfy.
	if err := reg.Register(manual.New()); err != nil {
		return nil, err
	}

	// The fake provider serves a tiny built-in catalogue so the service can be
	// exercised end to end — search included — before a real Lidarr exists. It
	// is registered only when explicitly selected, never alongside a real
	// provider, and startup logs a warning so it cannot be mistaken for one.
	if selected["fake"] {
		if err := reg.Register(fake.New().Seed(fake.DemoCatalogue()...)); err != nil {
			return nil, err
		}
		slog.Warn("the \"fake\" acquisition provider is active: search results are " +
			"invented and nothing will actually be downloaded; it exists for " +
			"local development only")
	}

	if err := reg.SetActive(cfg.ProviderName); err != nil {
		return nil, err
	}

	// display_name is the only provider string the app ever renders, so a
	// deployment may override it from configuration. A name that matches
	// nothing registered is a typo worth saying out loud, not a failure: it
	// only affects a label.
	for name, display := range cfg.ProviderDisplayNames {
		if err := reg.SetDisplayName(name, display); err != nil {
			slog.Warn("ignoring a display-name override for an unregistered provider",
				"provider", name, "display_name", display)
		}
	}
	return reg, nil
}

// bootstrapAdmin reconciles the administrator account against the environment
// on every boot.
//
// MYTUNES_ADMIN_USER and MYTUNES_ADMIN_PASSWORD are declarative, not
// create-once: whatever they say is what the account ends up being. The
// account is created if missing, and its password is reset if it no longer
// matches. That makes the password recoverable by editing the environment and
// restarting, instead of needing the database deleted.
//
// It is idempotent. A boot where the password already matches changes nothing
// and logs nothing, so restarts are quiet and existing sessions survive.
//
// The trade-off, documented in README.md: while the variable is set it is
// authoritative, so a password changed by any other means is reverted on the
// next restart. Unset it to hand control back to the application.
func bootstrapAdmin(ctx context.Context, st *store.Store, cfg *config.Config, log *slog.Logger) error {
	n, err := st.CountUsers(ctx)
	if err != nil {
		return fmt.Errorf("counting users: %w", err)
	}

	if cfg.AdminUser == "" || cfg.AdminPassword == "" {
		if n == 0 {
			log.Warn("no users exist and MYTUNES_ADMIN_USER / MYTUNES_ADMIN_PASSWORD are not set; " +
				"nobody can log in until an account is created")
		}
		return nil
	}

	existing, err := st.UserByUsername(ctx, cfg.AdminUser)
	switch {
	case err == nil:
		// The account exists. Only touch it if the password actually differs,
		// so an unchanged environment is a no-op.
		if auth.CheckPassword(existing.PasswordHash, cfg.AdminPassword) == nil {
			return nil
		}
		hash, err := auth.HashPassword(cfg.AdminPassword)
		if err != nil {
			return fmt.Errorf("MYTUNES_ADMIN_PASSWORD rejected: %w", err)
		}
		if err := st.SetPasswordHash(ctx, existing.ID, hash); err != nil {
			return fmt.Errorf("resetting the admin password: %w", err)
		}
		log.Warn("reset the administrator password from the environment; "+
			"all existing sessions for this account were revoked",
			"user_id", existing.ID, "username", existing.Username,
			"hint", "unset MYTUNES_ADMIN_PASSWORD to stop managing the password this way")
		return nil

	case errors.Is(err, store.ErrNotFound):
		hash, err := auth.HashPassword(cfg.AdminPassword)
		if err != nil {
			return fmt.Errorf("MYTUNES_ADMIN_PASSWORD rejected: %w", err)
		}
		user, err := st.CreateUser(ctx, cfg.AdminUser, hash, cfg.AdminUser, true)
		if err != nil {
			return fmt.Errorf("creating the admin account: %w", err)
		}
		log.Warn("created the administrator account from the environment",
			"user_id", user.ID, "username", user.Username,
			"hint", "unset MYTUNES_ADMIN_PASSWORD once you have logged in")
		return nil

	default:
		return fmt.Errorf("looking up %q: %w", cfg.AdminUser, err)
	}
}

// runHousekeeping periodically drops expired refresh tokens and stale rate
// limit counters.
func runHousekeeping(ctx context.Context, st *store.Store, limiter *auth.LoginLimiter, log *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			limiter.Sweep()
			n, err := st.PurgeExpiredRefreshTokens(ctx, time.Now().Add(-7*24*time.Hour))
			if err != nil {
				log.WarnContext(ctx, "purging refresh tokens failed", "err", err)
				continue
			}
			if n > 0 {
				log.InfoContext(ctx, "purged expired refresh tokens", "count", n)
			}
		}
	}
}

// probeHealth asks the locally running server whether it is healthy. It reads
// the listen address from the same environment variable the server uses, so a
// container with a custom port needs no extra configuration.
func probeHealth() error {
	addr := os.Getenv("MYTUNES_LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	// ":8080" and "0.0.0.0:8080" both have to become a dialable host.
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("parsing MYTUNES_LISTEN_ADDR %q: %w", addr, err)
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}

	url := "http://" + net.JoinHostPort(host, port) + "/healthz"
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s returned HTTP %d", url, resp.StatusCode)
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return fmt.Errorf("decoding %s: %w", url, err)
	}
	if body.Status != "ok" {
		return fmt.Errorf("status is %q", body.Status)
	}
	return nil
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
}
