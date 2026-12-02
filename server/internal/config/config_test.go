package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/config"
)

// setEnv applies a set of MYTUNES_* variables for one test.
func setEnv(t *testing.T, vars map[string]string) {
	t.Helper()
	// t.Setenv restores the previous value, and refuses to run in parallel
	// tests, which is exactly the isolation this needs.
	for k, v := range vars {
		t.Setenv(k, v)
	}
}

// minimalEnv is the smallest configuration that boots.
func minimalEnv(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"MYTUNES_JWT_SECRET": "a-sufficiently-long-secret",
		"MYTUNES_MUSIC_ROOT": t.TempDir(),
		"MYTUNES_DATA_DIR":   t.TempDir(),
		"MYTUNES_PROVIDER":   "manual",
		// Clear anything inherited from the developer's shell.
		"LIDARR_URL":                 "",
		"LIDARR_API_KEY":             "",
		"MYTUNES_LIDARR_URL":         "",
		"MYTUNES_LIDARR_API_KEY":     "",
		"MYTUNES_SCAN_INTERVAL":      "",
		"MYTUNES_POLL_INTERVAL":      "",
		"MYTUNES_LISTEN_ADDR":        "",
		"MYTUNES_ADMIN_USER":         "",
		"MYTUNES_ADMIN_PASSWORD":     "",
		"MYTUNES_STREAM_SECRET":      "",
		"MYTUNES_LIDARR_ROOT_FOLDER": "",
		"MYTUNES_LOG_LEVEL":          "",
		"MYTUNES_SCAN_ON_START":      "",
		"MYTUNES_ACCESS_TOKEN_TTL":   "",
		"MYTUNES_REFRESH_GRACE":      "",
		"MYTUNES_SCAN_DEBOUNCE":      "",
	}
}

func TestLoadMinimal(t *testing.T) {
	env := minimalEnv(t)
	setEnv(t, env)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.ListenAddr != ":8080" {
		t.Errorf("ListenAddr = %q, want :8080", cfg.ListenAddr)
	}
	// Contract lifetimes (§2, §3).
	if cfg.AccessTokenTTL != time.Hour {
		t.Errorf("AccessTokenTTL = %v, want 1h", cfg.AccessTokenTTL)
	}
	if cfg.RefreshGrace != 10*time.Second {
		t.Errorf("RefreshGrace = %v, want 10s", cfg.RefreshGrace)
	}
	if cfg.ScanDebounce != 2*time.Second {
		t.Errorf("ScanDebounce = %v, want 2s", cfg.ScanDebounce)
	}
	if cfg.RefreshTokenTTL != 30*24*time.Hour {
		t.Errorf("RefreshTokenTTL = %v, want 720h", cfg.RefreshTokenTTL)
	}
	if cfg.StreamTokenTTL != time.Hour {
		t.Errorf("StreamTokenTTL = %v, want 1h", cfg.StreamTokenTTL)
	}
	if cfg.ScanInterval != time.Hour {
		t.Errorf("ScanInterval = %v, want 1h", cfg.ScanInterval)
	}
	if cfg.DBPath == "" || !strings.HasSuffix(cfg.DBPath, "mytunes.db") {
		t.Errorf("DBPath = %q", cfg.DBPath)
	}
	if cfg.ArtworkCache == "" {
		t.Error("ArtworkCache is empty")
	}
	// The stream key must not be the JWT key verbatim, so a leaked media URL
	// can never be replayed against the JSON API.
	if string(cfg.StreamSecret) == string(cfg.JWTSecret) {
		t.Error("StreamSecret equals JWTSecret; they must be distinct keys")
	}
}

func TestLoadRefusesToBootWithoutAJWTSecret(t *testing.T) {
	// The single most important thing this package does: never boot with a
	// default signing key.
	env := minimalEnv(t)
	delete(env, "MYTUNES_JWT_SECRET")
	setEnv(t, env)
	t.Setenv("MYTUNES_JWT_SECRET", "")

	_, err := config.Load()
	if err == nil {
		t.Fatal("Load succeeded with no JWT secret")
	}
	if !strings.Contains(err.Error(), "JWT_SECRET") {
		t.Errorf("error = %q, want it to name MYTUNES_JWT_SECRET", err)
	}
}

func TestLoadRejectsAShortJWTSecret(t *testing.T) {
	env := minimalEnv(t)
	env["MYTUNES_JWT_SECRET"] = "tooshort"
	setEnv(t, env)

	if _, err := config.Load(); err == nil {
		t.Fatal("Load accepted an 8-character JWT secret")
	}
}

func TestLidarrProviderRequiresCredentials(t *testing.T) {
	env := minimalEnv(t)
	env["MYTUNES_PROVIDER"] = "lidarr"
	setEnv(t, env)

	_, err := config.Load()
	if err == nil {
		t.Fatal("Load succeeded with provider=lidarr and no credentials")
	}
	if !strings.Contains(err.Error(), "LIDARR_URL") {
		t.Errorf("error = %q, want it to name the missing Lidarr settings", err)
	}
}

func TestLidarrProviderWithCredentials(t *testing.T) {
	env := minimalEnv(t)
	env["MYTUNES_PROVIDER"] = "lidarr"
	env["MYTUNES_LIDARR_URL"] = "http://lidarr:8686/"
	env["MYTUNES_LIDARR_API_KEY"] = "abc123"
	setEnv(t, env)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// The trailing slash must be trimmed, or every request path doubles it.
	if cfg.LidarrURL != "http://lidarr:8686" {
		t.Errorf("LidarrURL = %q, want the trailing slash removed", cfg.LidarrURL)
	}
	if cfg.LidarrAPIKey != "abc123" {
		t.Errorf("LidarrAPIKey = %q", cfg.LidarrAPIKey)
	}
}

func TestLidarrCredentialsAcceptTheUnprefixedSpelling(t *testing.T) {
	// *arr docker-compose stacks conventionally set LIDARR_URL / LIDARR_API_KEY.
	env := minimalEnv(t)
	env["MYTUNES_PROVIDER"] = "lidarr"
	setEnv(t, env)
	t.Setenv("LIDARR_URL", "http://lidarr:8686")
	t.Setenv("LIDARR_API_KEY", "from-the-unprefixed-name")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.LidarrAPIKey != "from-the-unprefixed-name" {
		t.Errorf("LidarrAPIKey = %q", cfg.LidarrAPIKey)
	}
}

func TestLoadRejectsAnUnknownProvider(t *testing.T) {
	env := minimalEnv(t)
	env["MYTUNES_PROVIDER"] = "soulseek"
	setEnv(t, env)

	_, err := config.Load()
	if err == nil {
		t.Fatal("Load accepted an unregistered provider name")
	}
	if !strings.Contains(err.Error(), "soulseek") {
		t.Errorf("error = %q, want it to name the offending value", err)
	}
}

func TestDurationParsing(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		want    time.Duration
		wantErr bool
	}{
		{name: "minutes", value: "15m", want: 15 * time.Minute},
		{name: "hours", value: "6h", want: 6 * time.Hour},
		{name: "seconds", value: "90s", want: 90 * time.Second},
		{name: "nonsense", value: "soon", wantErr: true},
		{name: "zero is rejected", value: "0s", wantErr: true},
		{name: "negative is rejected", value: "-5m", wantErr: true},
		{name: "a bare number is rejected", value: "3600", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := minimalEnv(t)
			env["MYTUNES_SCAN_INTERVAL"] = tc.value
			setEnv(t, env)

			cfg, err := config.Load()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Load accepted MYTUNES_SCAN_INTERVAL=%q", tc.value)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.ScanInterval != tc.want {
				t.Errorf("ScanInterval = %v, want %v", cfg.ScanInterval, tc.want)
			}
		})
	}
}

func TestEnsureDirs(t *testing.T) {
	env := minimalEnv(t)
	setEnv(t, env)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	// Running twice must be fine.
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs again: %v", err)
	}
}

func TestEnsureDirsRejectsAMissingMusicRoot(t *testing.T) {
	env := minimalEnv(t)
	env["MYTUNES_MUSIC_ROOT"] = "/definitely/not/a/real/path/anywhere"
	setEnv(t, env)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// A music root that is not there is a misconfiguration worth failing on:
	// scanning an empty mount would silently delete the whole library.
	if err := cfg.EnsureDirs(); err == nil {
		t.Fatal("EnsureDirs accepted a music root that does not exist")
	}
}

func TestExplicitStreamSecretIsUsedVerbatim(t *testing.T) {
	env := minimalEnv(t)
	env["MYTUNES_STREAM_SECRET"] = "a-separate-media-signing-key"
	setEnv(t, env)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if string(cfg.StreamSecret) != "a-separate-media-signing-key" {
		t.Errorf("StreamSecret = %q", cfg.StreamSecret)
	}
}

// --- provider lists ---------------------------------------------------------

// MYTUNES_PROVIDER grew into a list when a second real provider arrived:
// Lidarr covers what usenet and Soulseek can find, YouTube covers the rest, and
// both have to be registered at once so refs minted by either keep routing.
func TestProviderListIsParsed(t *testing.T) {
	tests := []struct {
		name       string
		value      string
		extra      map[string]string
		want       []string
		wantActive string
		wantErr    string
	}{
		{
			name: "a single name still works", value: "manual",
			want: []string{"manual"}, wantActive: "manual",
		},
		{
			name:  "two providers",
			value: "youtube,lidarr",
			extra: map[string]string{
				"MYTUNES_YTDL_URL":       "http://mytunes-ytdl:8098",
				"MYTUNES_LIDARR_URL":     "http://lidarr:8686",
				"MYTUNES_LIDARR_API_KEY": "abc123",
			},
			want: []string{"youtube", "lidarr"}, wantActive: "youtube",
		},
		{
			name:  "whitespace and case are tolerated",
			value: " YouTube , Manual ",
			extra: map[string]string{"MYTUNES_YTDL_URL": "http://mytunes-ytdl:8098"},
			want:  []string{"youtube", "manual"}, wantActive: "youtube",
		},
		{
			name:  "duplicates collapse",
			value: "manual,manual",
			want:  []string{"manual"}, wantActive: "manual",
		},
		{
			name:  "empty entries are dropped",
			value: "manual,,",
			want:  []string{"manual"}, wantActive: "manual",
		},
		{
			name:    "an unknown name in the list is named in the error",
			value:   "manual,soulseek",
			wantErr: "soulseek",
		},
		{
			name:    "youtube without a sidecar url is refused",
			value:   "youtube",
			wantErr: "YTDL_URL",
		},
		{
			name:    "lidarr in a list still needs its credentials",
			value:   "manual,lidarr",
			wantErr: "LIDARR_URL",
		},
		{
			name:    "an empty list is refused",
			value:   " , ",
			wantErr: "PROVIDER",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := minimalEnv(t)
			env["MYTUNES_PROVIDER"] = tc.value
			env["MYTUNES_YTDL_URL"] = ""
			env["MYTUNES_YTDL_TOKEN"] = ""
			for k, v := range tc.extra {
				env[k] = v
			}
			setEnv(t, env)

			cfg, err := config.Load()
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("Load accepted MYTUNES_PROVIDER=%q", tc.value)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error = %q, want it to mention %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if len(cfg.ProviderNames) != len(tc.want) {
				t.Fatalf("ProviderNames = %v, want %v", cfg.ProviderNames, tc.want)
			}
			for i := range tc.want {
				if cfg.ProviderNames[i] != tc.want[i] {
					t.Fatalf("ProviderNames = %v, want %v", cfg.ProviderNames, tc.want)
				}
			}
			// The first name is the active provider: the one new searches and
			// requests go to.
			if cfg.ProviderName != tc.wantActive {
				t.Errorf("ProviderName = %q, want %q", cfg.ProviderName, tc.wantActive)
			}
		})
	}
}

func TestYTDLSettings(t *testing.T) {
	env := minimalEnv(t)
	env["MYTUNES_PROVIDER"] = "youtube"
	env["MYTUNES_YTDL_URL"] = "http://mytunes-ytdl:8098/"
	env["MYTUNES_YTDL_TOKEN"] = "a-shared-secret"
	setEnv(t, env)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// A trailing slash would double up in every sidecar request path.
	if cfg.YTDLURL != "http://mytunes-ytdl:8098" {
		t.Errorf("YTDLURL = %q, want the trailing slash removed", cfg.YTDLURL)
	}
	if cfg.YTDLToken != "a-shared-secret" {
		t.Errorf("YTDLToken = %q", cfg.YTDLToken)
	}
}

// The token lifetime and the reuse grace window are both operator settings:
// the access token lifetime trades blast radius against how often the client
// has to refresh, and the window trades strictness against logging a racing
// client out. Zero turns the window off, which a duration setting would
// normally reject.
func TestTokenTimingSettings(t *testing.T) {
	t.Run("overrides", func(t *testing.T) {
		env := minimalEnv(t)
		env["MYTUNES_ACCESS_TOKEN_TTL"] = "30m"
		env["MYTUNES_REFRESH_GRACE"] = "3s"
		env["MYTUNES_SCAN_DEBOUNCE"] = "500ms"
		setEnv(t, env)

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.AccessTokenTTL != 30*time.Minute {
			t.Errorf("AccessTokenTTL = %v, want 30m", cfg.AccessTokenTTL)
		}
		if cfg.RefreshGrace != 3*time.Second {
			t.Errorf("RefreshGrace = %v, want 3s", cfg.RefreshGrace)
		}
		if cfg.ScanDebounce != 500*time.Millisecond {
			t.Errorf("ScanDebounce = %v, want 500ms", cfg.ScanDebounce)
		}
	})

	t.Run("a zero grace window disables it", func(t *testing.T) {
		env := minimalEnv(t)
		env["MYTUNES_REFRESH_GRACE"] = "0s"
		setEnv(t, env)

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("Load with a zero grace window: %v", err)
		}
		if cfg.RefreshGrace != 0 {
			t.Errorf("RefreshGrace = %v, want 0", cfg.RefreshGrace)
		}
	})

	t.Run("a negative grace window is rejected", func(t *testing.T) {
		env := minimalEnv(t)
		env["MYTUNES_REFRESH_GRACE"] = "-1s"
		setEnv(t, env)

		if _, err := config.Load(); err == nil {
			t.Error("Load accepted a negative MYTUNES_REFRESH_GRACE")
		}
	})

	t.Run("a zero access token lifetime is still rejected", func(t *testing.T) {
		env := minimalEnv(t)
		env["MYTUNES_ACCESS_TOKEN_TTL"] = "0s"
		setEnv(t, env)

		if _, err := config.Load(); err == nil {
			t.Error("Load accepted MYTUNES_ACCESS_TOKEN_TTL=0s")
		}
	})
}

// TestProviderDisplayNameOverrides covers the configuration half of the
// promise that display_name is always presentable: a deployment can name any
// provider, including one this repository has never heard of, without code.
func TestProviderDisplayNameOverrides(t *testing.T) {
	env := minimalEnv(t)
	env["MYTUNES_PROVIDER_MANUAL_DISPLAY_NAME"] = "Dropped In By Hand"
	env["MYTUNES_PROVIDER_MYPROVIDER_DISPLAY_NAME"] = "My Provider"
	// An unset compose variable expands to empty and must not register as a
	// blank display name.
	env["MYTUNES_PROVIDER_BLANK_DISPLAY_NAME"] = "   "
	// Neither a provider setting that is not a display name, nor a variable
	// that merely looks similar, may be mistaken for one.
	env["MYTUNES_PROVIDER_MYPROVIDER_URL"] = "http://myprovider:8080"
	env["MYTUNES_DISPLAY_NAME"] = "not a provider"
	setEnv(t, env)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got := cfg.ProviderDisplayNames["manual"]; got != "Dropped In By Hand" {
		t.Errorf("display name for manual = %q", got)
	}
	if got := cfg.ProviderDisplayNames["myprovider"]; got != "My Provider" {
		t.Errorf("display name for myprovider = %q", got)
	}
	if _, ok := cfg.ProviderDisplayNames["blank"]; ok {
		t.Error("a whitespace-only override was kept")
	}
	if len(cfg.ProviderDisplayNames) != 2 {
		t.Errorf("display names = %v, want exactly the two real overrides",
			cfg.ProviderDisplayNames)
	}
}

// --- the trash directory ----------------------------------------------------

// Deleting means moving audio out of the library, and the scanner indexes
// whatever it finds *in* the library. A trash directory inside the music root
// would therefore be re-indexed on the next sweep and every delete would undo
// itself — silently, and a scan interval later. It is refused at startup.
func TestTrashDirInsideTheMusicRootIsRefused(t *testing.T) {
	env := minimalEnv(t)
	music := env["MYTUNES_MUSIC_ROOT"]

	for _, dir := range []string{
		music,
		filepath.Join(music, "trash"),
		filepath.Join(music, "a", "b", "trash"),
	} {
		env["MYTUNES_TRASH_DIR"] = dir
		setEnv(t, env)
		_, err := config.Load()
		if err == nil {
			t.Fatalf("MYTUNES_TRASH_DIR=%q was accepted; it is inside the music root", dir)
		}
		if !strings.Contains(err.Error(), "TRASH_DIR") {
			t.Errorf("error does not name the setting: %v", err)
		}
	}
}

func TestTrashDefaultsUnderTheDataDirectory(t *testing.T) {
	env := minimalEnv(t)
	env["MYTUNES_TRASH_DIR"] = ""
	setEnv(t, env)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := filepath.Join(cfg.DataDir, "trash"); cfg.TrashDir != want {
		t.Errorf("TrashDir = %q, want %q", cfg.TrashDir, want)
	}
	// Thirty days, which is what makes a mistap recoverable long enough to be
	// noticed.
	if cfg.TrashRetention != 30*24*time.Hour {
		t.Errorf("TrashRetention = %v, want 720h", cfg.TrashRetention)
	}
	// EnsureDirs has to create it, or the first delete of a fresh install
	// fails on a missing directory.
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	if fi, err := os.Stat(cfg.TrashDir); err != nil || !fi.IsDir() {
		t.Errorf("EnsureDirs did not create %s: %v", cfg.TrashDir, err)
	}
}

// The retention is configurable, and a zero or negative one is refused: "move
// to trash with no retention" is unlink wearing a disguise.
func TestTrashRetentionIsConfigurableAndMustBePositive(t *testing.T) {
	env := minimalEnv(t)
	env["MYTUNES_TRASH_RETENTION"] = "168h"
	setEnv(t, env)
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.TrashRetention != 168*time.Hour {
		t.Errorf("TrashRetention = %v, want 168h", cfg.TrashRetention)
	}

	for _, bad := range []string{"0", "-1h", "not-a-duration"} {
		env["MYTUNES_TRASH_RETENTION"] = bad
		setEnv(t, env)
		if _, err := config.Load(); err == nil {
			t.Errorf("MYTUNES_TRASH_RETENTION=%q was accepted", bad)
		}
	}
}
