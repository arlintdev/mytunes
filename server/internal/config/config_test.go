package config_test

import (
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
	if cfg.AccessTokenTTL != 15*time.Minute {
		t.Errorf("AccessTokenTTL = %v, want 15m", cfg.AccessTokenTTL)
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
