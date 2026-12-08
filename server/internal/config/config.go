// Package config loads myTunes configuration from the environment.
//
// Required values have no defaults and cause a loud failure at startup; in
// particular there is deliberately no fallback JWT secret, because booting with
// a well-known signing key would silently let anyone mint access tokens.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/audio"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/oidc"
)

// Config is the fully resolved runtime configuration.
type Config struct {
	// HTTP
	ListenAddr string

	// Storage
	MusicRoot string
	DataDir   string

	// Derived from DataDir.
	DBPath       string
	ArtworkCache string

	// TrashDir is where a deleted track's audio is moved to. It defaults to a
	// directory under DataDir and is deliberately *outside* MusicRoot: the
	// scanner indexes everything it finds in the music tree, so a trash
	// directory inside it would be re-indexed and the delete would undo itself
	// on the next sweep.
	//
	// It is overridable (MYTUNES_TRASH_DIR) because the data directory is
	// usually a small volume holding a database, while the music tree is on
	// bulk storage. A deployment that deletes a lot wants the trash on the big
	// disk, in a sibling of the music root rather than inside it.
	TrashDir string

	// TrashRetention is how long a deleted file is kept before the scan tick
	// sweeps it. Zero is not accepted: "delete" in this product means "move to
	// trash", and a zero retention would quietly turn it back into unlink.
	TrashRetention time.Duration

	// Secrets
	JWTSecret    []byte
	StreamSecret []byte

	// Token lifetimes
	AccessTokenTTL  time.Duration
	RefreshTokenTTL time.Duration
	StreamTokenTTL  time.Duration

	// RefreshGrace is how long after a refresh token has been rotated its
	// immediate predecessor may still be presented without being treated as a
	// replay attack. See store.Rotation.
	RefreshGrace time.Duration

	// Library scanner
	ScanInterval time.Duration
	ScanOnStart  bool

	// ScanDebounce is how long a provider-completion scan waits for further
	// completions before it runs, so a batch of finishing downloads costs one
	// scan rather than one each.
	ScanDebounce time.Duration

	// Provider reconciliation
	PollInterval time.Duration

	// ProviderNames are the acquisition providers to register, in the order
	// MYTUNES_PROVIDER listed them. More than one is normal: Lidarr covers
	// releases it can find on usenet and Soulseek, YouTube covers everything
	// else, and refs route themselves to whichever minted them.
	ProviderNames []string

	// ProviderName is the active provider — the one new searches and requests
	// go to. It is the first entry in ProviderNames.
	ProviderName string

	// ProviderDisplayNames are MYTUNES_PROVIDER_<NAME>_DISPLAY_NAME overrides,
	// keyed by lower-cased provider name.
	//
	// display_name is the only provider string a client ever renders
	// (docs/PLUGINS.md), so being able to set it from configuration is how a
	// deployment renames a source without an app update — and how a provider
	// this repository has never heard of gets a presentable name at all.
	ProviderDisplayNames map[string]string

	// Catalogs are the music databases artist pages come from (docs/PLUGINS.md,
	// "Catalog plugins"). Catalogs is MYTUNES_CATALOGS: the ones turned on
	// until an admin chooses in Settings, after which the admin's choice,
	// stored in the database, wins. Empty by default, because every artist
	// search made through a catalog is sent to that service.
	Catalogs     []string
	LastFMAPIKey string

	// Lidarr provider
	LidarrURL        string
	LidarrAPIKey     string
	LidarrRootFolder string
	LidarrQualityID  int
	LidarrMetadataID int

	// YouTube provider. The Go process never runs yt-dlp itself; it talks to
	// the mytunes-ytdl sidecar over HTTP on an internal network.
	YTDLURL   string
	YTDLToken string

	// Music videos (docs/API.md §18). On whenever the sidecar is configured,
	// since that is what fetches them; MYTUNES_VIDEOS=false turns them off
	// with the sidecar still serving the youtube provider. VideoMaxHeight is
	// the tallest picture kept, in lines.
	Videos         bool
	VideoMaxHeight int

	// Volume equalisation. The analyser is a worker, not a user: it has no
	// myTunes account and authenticates with a shared key on its own two
	// endpoints. Leave WorkerKey empty and those endpoints are not registered
	// at all, which is the right default — a deployment that does not run the
	// analyser should not be carrying an extra credential or an extra route.
	WorkerKey          string
	LoudnessTargetLUFS float64

	// Sign-in through OpenID Connect (docs/API.md §15). Optional and additive:
	// with no providers, username and password is the only way in, as before.
	//
	// PublicURL is the server's externally reachable base URL. Each provider's
	// redirect URI is built from it and must be registered with the provider
	// exactly, so it is required as soon as one provider is configured.
	PublicURL     string
	OIDCProviders []oidc.ProviderConfig
	// OIDCAppRedirects is the allowlist of URLs a sign-in may return to.
	// Defaults to the apps' own `mytunes://auth/callback`.
	OIDCAppRedirects []string

	// Admin bootstrap (optional; only used when the users table is empty).
	AdminUser     string
	AdminPassword string

	LogLevel string
}

// Version is the service version reported by GET /healthz. Release builds set
// it with -ldflags "-X github.com/austinarlint/mytunes/server/internal/config.Version=…";
// the Docker image passes its tag through the VERSION build argument.
var Version = "1.0.0-dev"

const envPrefix = "MYTUNES_"

// Load reads configuration from the process environment.
//
// Every variable is prefixed MYTUNES_ except the Lidarr credentials, which also
// accept the unprefixed LIDARR_URL / LIDARR_API_KEY spellings commonly used in
// *arr docker-compose stacks.
func Load() (*Config, error) {
	var missing []string

	c := &Config{
		ProviderDisplayNames: providerDisplayNames(os.Environ()),

		ListenAddr:       envStr("LISTEN_ADDR", ":8080"),
		MusicRoot:        envStr("MUSIC_ROOT", "/mnt/media/music"),
		DataDir:          envStr("DATA_DIR", "/var/lib/mytunes"),
		RefreshTokenTTL:  30 * 24 * time.Hour,
		StreamTokenTTL:   time.Hour,
		ProviderNames:    splitProviders(envStr("PROVIDER", "lidarr")),
		LidarrRootFolder: envStr("LIDARR_ROOT_FOLDER", ""),
		YTDLURL:          strings.TrimRight(envStr("YTDL_URL", ""), "/"),
		YTDLToken:        envStr("YTDL_TOKEN", ""),
		WorkerKey:        envStr("WORKER_KEY", ""),
		AdminUser:        envStr("ADMIN_USER", ""),
		AdminPassword:    envStr("ADMIN_PASSWORD", ""),
		LogLevel:         envStr("LOG_LEVEL", "info"),
		ScanOnStart:      envBool("SCAN_ON_START", true),
		Catalogs:         splitProviders(envStr("CATALOGS", "")),
		LastFMAPIKey:     envStr("LASTFM_API_KEY", ""),
	}

	// Lidarr credentials accept both spellings.
	c.LidarrURL = strings.TrimRight(firstNonEmpty(envStr("LIDARR_URL", ""), os.Getenv("LIDARR_URL")), "/")
	c.LidarrAPIKey = firstNonEmpty(envStr("LIDARR_API_KEY", ""), os.Getenv("LIDARR_API_KEY"))

	secret := envStr("JWT_SECRET", "")
	if secret == "" {
		missing = append(missing, envPrefix+"JWT_SECRET")
	} else if len(secret) < 16 {
		return nil, fmt.Errorf("%sJWT_SECRET must be at least 16 characters", envPrefix)
	}
	c.JWTSecret = []byte(secret)

	// Stream tokens get their own key by default so that a leaked media URL can
	// never be reused against the JSON API, even if the HMAC construction is
	// ever found to be malleable.
	if s := envStr("STREAM_SECRET", ""); s != "" {
		c.StreamSecret = []byte(s)
	} else {
		c.StreamSecret = []byte(secret + "|stream")
	}

	var err error

	c.Videos = c.YTDLURL != "" && envBool("VIDEOS", true)
	c.VideoMaxHeight, err = envInt("VIDEO_MAX_HEIGHT", 1080)
	if err != nil {
		return nil, err
	}
	if c.VideoMaxHeight < 144 || c.VideoMaxHeight > 2160 {
		return nil, fmt.Errorf("%sVIDEO_MAX_HEIGHT must be between 144 and 2160", envPrefix)
	}

	var target float64
	target, err = envFloat("LOUDNESS_TARGET_LUFS", audio.DefaultTargetLUFS)
	if err != nil {
		return nil, err
	}
	// A positive target asks for every track to be pushed into clipping, and a
	// target below -40 LUFS asks for a library nobody can hear. Both are
	// typos rather than intentions, so they are refused at boot rather than
	// quietly producing bad audio for everyone.
	if target > 0 || target < -40 {
		return nil, fmt.Errorf("%sLOUDNESS_TARGET_LUFS: %v is not a usable target (expected between -40 and 0)", envPrefix, target)
	}
	c.LoudnessTargetLUFS = target

	c.PublicURL = strings.TrimRight(envStr("PUBLIC_URL", ""), "/")
	if c.OIDCProviders, err = oidcProviders(); err != nil {
		return nil, err
	}
	if raw := envStr("OIDC_APP_REDIRECTS", ""); raw != "" {
		for _, r := range strings.Split(raw, ",") {
			if r = strings.TrimSpace(r); r != "" {
				c.OIDCAppRedirects = append(c.OIDCAppRedirects, r)
			}
		}
	}

	// An hour, not the 15 minutes the contract first specified. A 15-minute
	// access token means the iOS app refreshes four times an hour, and every
	// refresh is a chance for its concurrent on-resume requests to race each
	// other into the reuse detector (see store.Rotation). An hour cuts that
	// exposure fourfold; the blast radius of a leaked access token grows to an
	// hour in exchange, which is bounded by it being read-only-ish bearer
	// access that cannot change a password or mint refresh tokens.
	if c.AccessTokenTTL, err = envDur("ACCESS_TOKEN_TTL", time.Hour); err != nil {
		return nil, err
	}
	// Ten seconds. It has to cover one client's burst of concurrent refreshes
	// — an app resuming on a cold LTE connection can take several seconds to
	// get all of them answered — while staying far below the minutes-to-days
	// timescale on which a stolen token is actually replayed. Only the
	// immediate predecessor of the live token qualifies, and it is answered
	// with the tokens that already exist rather than new ones, so the window
	// grants no capability that the racing client did not already have.
	// "0" is accepted and disables the window entirely, for a deployment that
	// would rather log its user out than ever answer a replayed token.
	if c.RefreshGrace, err = envDurAllowZero("REFRESH_GRACE", 10*time.Second); err != nil {
		return nil, err
	}
	if c.ScanInterval, err = envDur("SCAN_INTERVAL", time.Hour); err != nil {
		return nil, err
	}
	// Two seconds is long enough that a batch of downloads finishing in the
	// same poll pass coalesces into one scan, and short enough that a single
	// finished download is playable about as soon as it is on disk.
	if c.ScanDebounce, err = envDur("SCAN_DEBOUNCE", 2*time.Second); err != nil {
		return nil, err
	}
	if c.PollInterval, err = envDur("POLL_INTERVAL", 30*time.Second); err != nil {
		return nil, err
	}
	// Thirty days. Long enough that a mistap discovered a fortnight later is
	// still recoverable, short enough that the space comes back without anyone
	// having to think about it. envDur rejects zero and negatives, which is
	// what keeps "delete" from degrading into unlink by misconfiguration.
	if c.TrashRetention, err = envDur("TRASH_RETENTION", 30*24*time.Hour); err != nil {
		return nil, err
	}
	if c.LidarrQualityID, err = envInt("LIDARR_QUALITY_PROFILE_ID", 1); err != nil {
		return nil, err
	}
	if c.LidarrMetadataID, err = envInt("LIDARR_METADATA_PROFILE_ID", 1); err != nil {
		return nil, err
	}

	if c.MusicRoot == "" {
		missing = append(missing, envPrefix+"MUSIC_ROOT")
	}
	if c.DataDir == "" {
		missing = append(missing, envPrefix+"DATA_DIR")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required configuration: %s", strings.Join(missing, ", "))
	}

	// MYTUNES_PROVIDER is a comma-separated list; the first entry is the one
	// new searches and requests go to, and every entry is registered so that
	// refs minted earlier keep routing and /healthz reports each backend.
	if len(c.ProviderNames) == 0 {
		return nil, fmt.Errorf("%sPROVIDER is empty (known: lidarr, youtube, manual, fake)", envPrefix)
	}
	for _, name := range c.ProviderNames {
		switch name {
		case "lidarr":
			if c.LidarrURL == "" || c.LidarrAPIKey == "" {
				return nil, errors.New("provider \"lidarr\" requires " + envPrefix + "LIDARR_URL and " + envPrefix + "LIDARR_API_KEY (set " + envPrefix + "PROVIDER=manual to run without it)")
			}
		case "youtube":
			if c.YTDLURL == "" {
				return nil, errors.New("provider \"youtube\" requires " + envPrefix +
					"YTDL_URL, the mytunes-ytdl sidecar (for example http://mytunes-ytdl:8098)")
			}
		case "manual", "fake":
		default:
			return nil, fmt.Errorf("unknown %sPROVIDER %q (known: lidarr, youtube, manual, fake)", envPrefix, name)
		}
	}
	c.ProviderName = c.ProviderNames[0]

	if c.MusicRoot, err = filepath.Abs(c.MusicRoot); err != nil {
		return nil, fmt.Errorf("resolving music root: %w", err)
	}
	if c.DataDir, err = filepath.Abs(c.DataDir); err != nil {
		return nil, fmt.Errorf("resolving data dir: %w", err)
	}
	c.DBPath = filepath.Join(c.DataDir, "mytunes.db")
	c.ArtworkCache = filepath.Join(c.DataDir, "artwork")

	if c.TrashDir = envStr("TRASH_DIR", ""); c.TrashDir == "" {
		c.TrashDir = filepath.Join(c.DataDir, "trash")
	}
	if c.TrashDir, err = filepath.Abs(c.TrashDir); err != nil {
		return nil, fmt.Errorf("resolving trash dir: %w", err)
	}
	// The one thing a trash directory must not be is inside the library: the
	// scanner would index it and the next sweep would resurrect everything
	// deleted. Refuse at startup rather than discover it a month later.
	if rel, relErr := filepath.Rel(c.MusicRoot, c.TrashDir); relErr == nil &&
		rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%sTRASH_DIR (%s) must not be inside %sMUSIC_ROOT (%s): the library scanner would re-index deleted files",
			envPrefix, c.TrashDir, envPrefix, c.MusicRoot)
	}

	return c, nil
}

// EnsureDirs creates the data directory tree and verifies the music root is
// readable.
//
// The music root is only required to be *readable* here, and still is: a
// server whose library mount is read-only boots, scans and serves exactly as
// before. Deleting is the one operation that needs to write there, and it is
// the delete path — not startup — that discovers it cannot, so a deployment
// that never deletes never has to grant it.
func (c *Config) EnsureDirs() error {
	for _, d := range []string{c.DataDir, c.ArtworkCache, c.TrashDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("creating %s: %w", d, err)
		}
	}
	fi, err := os.Stat(c.MusicRoot)
	if err != nil {
		return fmt.Errorf("music root %s: %w", c.MusicRoot, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("music root %s is not a directory", c.MusicRoot)
	}
	return nil
}

// envStr reads an optional setting, treating an empty value as absent.
//
// That matters in a compose file: `MYTUNES_LISTEN_ADDR=${LISTEN_ADDR}` with
// LISTEN_ADDR unset expands to an empty string, and letting that override the
// default would silently bind port 80 instead of 8080. Required settings are
// checked for emptiness explicitly in Load, so they still fail loudly.
func envStr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(envPrefix + key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) (int, error) {
	v := envStr(key, "")
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s%s: %w", envPrefix, key, err)
	}
	return n, nil
}

// envFloat reads a decimal setting, rejecting anything unparseable rather than
// falling back to the default: a mistyped loudness target that silently became
// -14 would be indistinguishable from one that worked.
func envFloat(key string, def float64) (float64, error) {
	raw := strings.TrimSpace(os.Getenv(envPrefix + key))
	if raw == "" {
		return def, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("%s%s: %q is not a number", envPrefix, key, raw)
	}
	return v, nil
}

func envBool(key string, def bool) bool {
	v := envStr(key, "")
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func envDur(key string, def time.Duration) (time.Duration, error) {
	v := envStr(key, "")
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s%s: %w", envPrefix, key, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s%s must be positive", envPrefix, key)
	}
	return d, nil
}

// envDurAllowZero is envDur for a setting where zero is meaningful ("off")
// rather than a mistake. A negative value is still an error.
func envDurAllowZero(key string, def time.Duration) (time.Duration, error) {
	v := envStr(key, "")
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s%s: %w", envPrefix, key, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("%s%s must not be negative", envPrefix, key)
	}
	return d, nil
}

// splitProviders parses MYTUNES_PROVIDER, which is one name or a
// comma-separated list ("youtube,lidarr"). Blank entries are dropped and
// duplicates collapse, so a list a human edited by hand still works.
func splitProviders(s string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, part := range strings.Split(s, ",") {
		name := strings.ToLower(strings.TrimSpace(part))
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// providerDisplayNames picks MYTUNES_PROVIDER_<NAME>_DISPLAY_NAME out of the
// environment.
//
// It reads the environment rather than taking a list of provider names, so a
// provider added by configuration alone can be named by configuration alone —
// the whole point of the plugin architecture is that adding one needs no code
// here. Names are lower-cased to match registry keys; an empty value is
// dropped so an unset compose variable does not blank out a display name.
func providerDisplayNames(environ []string) map[string]string {
	const suffix = "_DISPLAY_NAME"
	prefix := envPrefix + "PROVIDER_"

	out := make(map[string]string)
	for _, entry := range environ {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(key, prefix) || !strings.HasSuffix(key, suffix) {
			continue
		}
		name := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(key, prefix), suffix))
		value = strings.TrimSpace(value)
		if name == "" || value == "" {
			continue
		}
		out[name] = value
	}
	return out
}

// oidcProviderName is what a provider may be called. It appears in URLs and
// in stored identities, so it is restricted to what needs no escaping in
// either and cannot be confused with a path.
var oidcProviderName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// oidcProviders reads MYTUNES_OIDC_PROVIDERS and each provider's settings:
//
//	MYTUNES_OIDC_PROVIDERS=google,pocketid
//	MYTUNES_OIDC_GOOGLE_ISSUER=https://accounts.google.com
//	MYTUNES_OIDC_GOOGLE_CLIENT_ID=…
//	MYTUNES_OIDC_GOOGLE_CLIENT_SECRET=…
//	MYTUNES_OIDC_GOOGLE_DISPLAY_NAME=Google        (optional)
//	MYTUNES_OIDC_GOOGLE_SCOPES=openid email profile (optional)
//	MYTUNES_OIDC_GOOGLE_AUTO_CREATE=child           (optional: member or child)
//
// A name with a dash uses an underscore in its variables (pocket-id →
// MYTUNES_OIDC_POCKET_ID_…). A provider missing its issuer or client id fails
// the boot loudly: a half-configured sign-in button that errors when tapped is
// worse than a server that says what is missing.
func oidcProviders() ([]oidc.ProviderConfig, error) {
	raw := envStr("OIDC_PROVIDERS", "")
	if raw == "" {
		return nil, nil
	}
	var out []oidc.ProviderConfig
	for _, name := range strings.Split(raw, ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		if !oidcProviderName.MatchString(name) {
			return nil, fmt.Errorf("%sOIDC_PROVIDERS: %q is not a usable name "+
				"(lowercase letters, digits and dashes)", envPrefix, name)
		}
		key := "OIDC_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_")) + "_"
		cfg := oidc.ProviderConfig{
			Name:         name,
			DisplayName:  envStr(key+"DISPLAY_NAME", ""),
			Issuer:       strings.TrimRight(envStr(key+"ISSUER", ""), "/"),
			ClientID:     envStr(key+"CLIENT_ID", ""),
			ClientSecret: envStr(key+"CLIENT_SECRET", ""),
			AutoCreate:   model.Role(strings.ToLower(envStr(key+"AUTO_CREATE", ""))),
		}
		if scopes := envStr(key+"SCOPES", ""); scopes != "" {
			cfg.Scopes = strings.Fields(strings.ReplaceAll(scopes, ",", " "))
		}
		if cfg.Issuer == "" || cfg.ClientID == "" {
			return nil, fmt.Errorf("OIDC provider %q needs %s%sISSUER and %s%sCLIENT_ID",
				name, envPrefix, key, envPrefix, key)
		}
		out = append(out, cfg)
	}
	return out, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
