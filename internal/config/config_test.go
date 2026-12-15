package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	cfg := Load()

	if cfg.Port != "8787" {
		t.Errorf("expected default port 8787, got %s", cfg.Port)
	}
	if cfg.LogLevel != "info" {
		t.Errorf("expected default log level info, got %s", cfg.LogLevel)
	}
	if !cfg.EnhancedHardcoverAPI {
		t.Error("expected enhanced Hardcover API to default to enabled")
	}

	// DBPath/DataDir are platform-dependent as of #7. CI runs on linux so
	// here we only assert the linux invariant; per-platform coverage lives
	// in TestDefaultDBPath / TestDefaultDataDir below.
	if runtime.GOOS == "linux" {
		if cfg.DBPath != "/config/bindery.db" {
			t.Errorf("expected default db path /config/bindery.db, got %s", cfg.DBPath)
		}
		if cfg.DataDir != "/config" {
			t.Errorf("expected default data dir /config, got %s", cfg.DataDir)
		}
	}
}

func TestLoadFromEnv(t *testing.T) {
	t.Setenv("BINDERY_PORT", "9999")
	t.Setenv("BINDERY_LOG_LEVEL", "debug")
	t.Setenv("BINDERY_ENHANCED_HARDCOVER_API", "false")

	cfg := Load()

	if cfg.Port != "9999" {
		t.Errorf("expected port 9999, got %s", cfg.Port)
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("expected log level debug, got %s", cfg.LogLevel)
	}
	if cfg.EnhancedHardcoverAPI {
		t.Error("expected enhanced Hardcover API to respect BINDERY_ENHANCED_HARDCOVER_API=false")
	}
}

// TestDefaultDBPath_Linux pins the linux default at `/config/bindery.db`.
// Existing Docker / Helm / bare-metal installs mount `/config`, so a drift
// here breaks every deployed user; guard it explicitly.
func TestDefaultDBPath_Linux(t *testing.T) {
	got := defaultDBPath("linux", func() (string, error) { return "/home/user/.config", nil })
	if got != "/config/bindery.db" {
		t.Errorf("linux default must be /config/bindery.db (unchanged), got %s", got)
	}
}

// TestDefaultDBPath_Windows is the #7 regression guard — double-clicking
// bindery.exe was hitting os.MkdirAll("/config", …) and exiting before the
// user could read the error. Default now routes through UserConfigDir
// (%APPDATA% on Windows).
func TestDefaultDBPath_Windows(t *testing.T) {
	got := defaultDBPath("windows", func() (string, error) { return `C:\Users\u\AppData\Roaming`, nil })
	want := filepath.Join(`C:\Users\u\AppData\Roaming`, "Bindery", "bindery.db")
	if got != want {
		t.Errorf("windows default: want %s, got %s", want, got)
	}
}

func TestDefaultDBPath_Darwin(t *testing.T) {
	got := defaultDBPath("darwin", func() (string, error) { return "/Users/u/Library/Application Support", nil })
	want := filepath.Join("/Users/u/Library/Application Support", "Bindery", "bindery.db")
	if got != want {
		t.Errorf("darwin default: want %s, got %s", want, got)
	}
}

// TestDefaultDBPath_FallsBackOnDirError — if UserConfigDir errors on a
// non-linux platform, fall back to the linux default. db.Open's preflight
// will still surface a clear "not writable" message rather than a silent
// SQLite error.
func TestDefaultDBPath_FallsBackOnDirError(t *testing.T) {
	got := defaultDBPath("windows", func() (string, error) { return "", errors.New("no APPDATA") })
	if got != "/config/bindery.db" {
		t.Errorf("expected fallback /config/bindery.db on UserConfigDir error, got %s", got)
	}
}

func TestDefaultDataDir_Linux(t *testing.T) {
	got := defaultDataDir("linux", func() (string, error) { return "/home/user/.config", nil })
	if got != "/config" {
		t.Errorf("linux default must be /config, got %s", got)
	}
}

func TestDefaultDataDir_Windows(t *testing.T) {
	got := defaultDataDir("windows", func() (string, error) { return `C:\Users\u\AppData\Roaming`, nil })
	want := filepath.Join(`C:\Users\u\AppData\Roaming`, "Bindery")
	if got != want {
		t.Errorf("windows default: want %s, got %s", want, got)
	}
	if !strings.HasSuffix(got, "Bindery") {
		t.Errorf("windows data dir should end in Bindery/: %s", got)
	}
}

func TestDefaultDataDir_FallsBackOnDirError(t *testing.T) {
	got := defaultDataDir("darwin", func() (string, error) { return "", os.ErrNotExist })
	if got != "/config" {
		t.Errorf("expected fallback /config on UserConfigDir error, got %s", got)
	}
}

// TestDefaultDownloadDir pins `/downloads` for Linux and macOS, where existing
// installs rely on it, and no default on Windows, where `/downloads` is a
// drive relative path nobody created (#2902).
func TestDefaultDownloadDir(t *testing.T) {
	for goos, want := range map[string]string{"linux": "/downloads", "darwin": "/downloads", "freebsd": "/downloads", "windows": ""} {
		if got := defaultDownloadDir(goos); got != want {
			t.Errorf("defaultDownloadDir(%q) = %q, want %q", goos, got, want)
		}
	}
}

func TestRateLimitDefaults(t *testing.T) {
	// Ensure no relevant env vars are set.
	t.Setenv("BINDERY_RATE_LIMIT_MAX_FAILURES", "")
	t.Setenv("BINDERY_RATE_LIMIT_WINDOW_MINUTES", "")

	cfg := Load()

	if cfg.RateLimitMaxFailures != 5 {
		t.Errorf("default RateLimitMaxFailures = %d; want 5", cfg.RateLimitMaxFailures)
	}
	if cfg.RateLimitWindowMinutes != 15 {
		t.Errorf("default RateLimitWindowMinutes = %d; want 15", cfg.RateLimitWindowMinutes)
	}
}

func TestRateLimitFromEnv(t *testing.T) {
	t.Setenv("BINDERY_RATE_LIMIT_MAX_FAILURES", "10")
	t.Setenv("BINDERY_RATE_LIMIT_WINDOW_MINUTES", "30")

	cfg := Load()

	if cfg.RateLimitMaxFailures != 10 {
		t.Errorf("RateLimitMaxFailures = %d; want 10", cfg.RateLimitMaxFailures)
	}
	if cfg.RateLimitWindowMinutes != 30 {
		t.Errorf("RateLimitWindowMinutes = %d; want 30", cfg.RateLimitWindowMinutes)
	}
}

// TestAuthPolicyDefaults verifies the three auth-policy env vars default to
// the expected safe values: local auth on, OIDC auto-provision on, email-link off.
func TestAuthPolicyDefaults(t *testing.T) {
	t.Setenv("BINDERY_LOCAL_AUTH_ENABLED", "")
	t.Setenv("BINDERY_OIDC_AUTO_PROVISION", "")
	t.Setenv("BINDERY_OIDC_EMAIL_LINK", "")

	cfg := Load()

	if !cfg.LocalAuthEnabled {
		t.Error("LocalAuthEnabled: expected default true")
	}
	if !cfg.OIDCAutoProvision {
		t.Error("OIDCAutoProvision: expected default true")
	}
	if cfg.OIDCEmailLink {
		t.Error("OIDCEmailLink: expected default false")
	}
}

// TestAuthPolicyFromEnv verifies explicit values override the defaults.
func TestAuthPolicyFromEnv(t *testing.T) {
	cases := []struct {
		localAuth     string
		autoProvision string
		emailLink     string
		wantLocal     bool
		wantProv      bool
		wantLink      bool
	}{
		{"false", "false", "true", false, false, true},
		{"0", "0", "1", false, false, true},
		{"no", "no", "yes", false, false, true},
		{"true", "true", "false", true, true, false},
		{"1", "1", "0", true, true, false},
	}
	for _, c := range cases {
		t.Run(c.localAuth+"/"+c.autoProvision+"/"+c.emailLink, func(t *testing.T) {
			t.Setenv("BINDERY_LOCAL_AUTH_ENABLED", c.localAuth)
			t.Setenv("BINDERY_OIDC_AUTO_PROVISION", c.autoProvision)
			t.Setenv("BINDERY_OIDC_EMAIL_LINK", c.emailLink)

			cfg := Load()

			if cfg.LocalAuthEnabled != c.wantLocal {
				t.Errorf("LocalAuthEnabled=%v, want %v", cfg.LocalAuthEnabled, c.wantLocal)
			}
			if cfg.OIDCAutoProvision != c.wantProv {
				t.Errorf("OIDCAutoProvision=%v, want %v", cfg.OIDCAutoProvision, c.wantProv)
			}
			if cfg.OIDCEmailLink != c.wantLink {
				t.Errorf("OIDCEmailLink=%v, want %v", cfg.OIDCEmailLink, c.wantLink)
			}
		})
	}
}

func TestPreMigrationBackupSwitch(t *testing.T) {
	cases := map[string]bool{"": true, "on": true, "yes": true, "off": false, "OFF": false, " false ": false, "0": false, "disabled": false}
	for v, want := range cases {
		t.Setenv("BINDERY_PRE_MIGRATION_BACKUP", v)
		if got := Load().PreMigrationBackup; got != want {
			t.Errorf("BINDERY_PRE_MIGRATION_BACKUP=%q: got %v, want %v", v, got, want)
		}
	}
}
