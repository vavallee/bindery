// Package config loads Bindery's runtime configuration from environment
// variables with sensible defaults.
package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/vavallee/bindery/internal/auth"
)

// Config holds the application configuration loaded from environment variables.
type Config struct {
	Port    string
	DBPath  string
	DataDir string
	// PreMigrationBackup is false when BINDERY_PRE_MIGRATION_BACKUP is off.
	PreMigrationBackup   bool
	LogLevel             string
	APIKey               string
	DownloadDir          string
	AudiobookDownloadDir string
	LibraryDir           string
	AudiobookDir         string
	// Enhanced Hardcover series API (BINDERY_ENHANCED_HARDCOVER_API, default true).
	EnhancedHardcoverAPI bool
	DownloadPathRemap    string
	// Proxy SSO settings (Phase 1).
	ProxyAuthHeader    string // BINDERY_PROXY_AUTH_HEADER
	ProxyAutoProvision bool   // BINDERY_PROXY_AUTO_PROVISION
	// OIDC settings (Phase 2).
	OIDCRedirectBaseURL string // BINDERY_OIDC_REDIRECT_BASE_URL
	// Auth policy controls (Phase 3).
	LocalAuthEnabled  bool // BINDERY_LOCAL_AUTH_ENABLED (default true)
	OIDCAutoProvision bool // BINDERY_OIDC_AUTO_PROVISION (default true)
	OIDCEmailLink     bool // BINDERY_OIDC_EMAIL_LINK (default false)
	// OIDC role mapping (issue #688).
	// OIDCDefaultRole is the role assigned to a freshly auto-provisioned OIDC
	// user. Valid values: "user", "admin"; anything else falls back to "user".
	OIDCDefaultRole string // BINDERY_OIDC_DEFAULT_ROLE: admin, user (default) or requester
	// OIDCAdminGroup, when non-empty, makes the IdP authoritative for the admin
	// role: on every OIDC login the user is promoted to admin if this group is
	// present in the group claim, and demoted to user if absent.
	OIDCAdminGroup string // BINDERY_OIDC_ADMIN_GROUP (default "")
	// OIDCGroupClaim is the ID-token claim path holding the user's groups.
	OIDCGroupClaim string // BINDERY_OIDC_GROUP_CLAIM (default "groups")
	// Log retention in days (BINDERY_LOG_RETENTION_DAYS, default 14).
	LogRetentionDays int
	// DownloadRetentionDays is how long a finished (imported or failed)
	// download row is kept before the scheduler trims it
	// (BINDERY_DOWNLOAD_RETENTION_DAYS, default 90). 0 disables trimming and
	// keeps every row, which is how Bindery behaved before the setting existed.
	// History is never trimmed by this.
	DownloadRetentionDays int
	// ImageCacheMaxMB caps the proxied cover cache under the data directory, in
	// megabytes (BINDERY_IMAGE_CACHE_MAX_MB, default 2048). At the cap covers
	// are still fetched and served, just not stored. Never above
	// MaxImageCacheMB.
	ImageCacheMaxMB int
	// Login rate limit (per-IP sliding window).
	// BINDERY_RATE_LIMIT_MAX_FAILURES  (default: 5)
	// BINDERY_RATE_LIMIT_WINDOW_MINUTES (default: 15)
	RateLimitMaxFailures   int
	RateLimitWindowMinutes int
	// URLBase is an optional path prefix under which the entire app is served
	// (e.g. "/bindery"). Default "" mounts at the root. Set via
	// BINDERY_URL_BASE. Automatically normalised: leading slash added, trailing
	// slash removed, full URLs truncated to their path component.
	URLBase string
	// FrameAncestors opts the UI out of the default clickjacking lockdown so it
	// can be embedded in an <iframe> by a dashboard such as Organizr (issue
	// #1367). Empty (the default) keeps embedding fully blocked
	// (`frame-ancestors 'none'` + `X-Frame-Options: DENY`). A non-empty value is
	// used verbatim as the CSP `frame-ancestors` source list, e.g. "'self'" for
	// same-origin framing or "https://organizr.example.com" for a specific host.
	// Set via BINDERY_FRAME_ANCESTORS.
	FrameAncestors string
	// OutboundProxy routes Bindery's remote-facing outbound HTTP (indexers,
	// metadata providers, cover images, webhook notifications, telemetry)
	// through a proxy. Set via BINDERY_OUTBOUND_PROXY as a single URL, e.g.
	// "http://user:pass@host:3128" or "socks5://host:1080"; empty disables it.
	// Named with the OUTBOUND infix to avoid confusion with the inbound
	// reverse-proxy SSO settings (BINDERY_PROXY_AUTH_HEADER / _AUTO_PROVISION).
	// Download clients and OIDC discovery deliberately stay direct.
	OutboundProxy string
	// OutboundProxyBypassLocal sends LAN / loopback / single-label destinations
	// (e.g. a Docker-hosted Jackett/Prowlarr at "prowlarr" or "192.168.x.x")
	// direct instead of through the proxy. Mirrors Sonarr's "bypass proxy for
	// local addresses". BINDERY_OUTBOUND_PROXY_BYPASS_LOCAL, default true.
	OutboundProxyBypassLocal bool
	// OutboundProxyNoProxy is a comma-separated list of additional hosts, domain
	// suffixes, or CIDRs that always bypass the proxy (e.g. a Prowlarr reached by
	// a public-looking hostname). BINDERY_OUTBOUND_PROXY_NO_PROXY.
	OutboundProxyNoProxy string
}

// Load reads configuration from environment variables with sensible defaults.
// BINDERY_AUDIOBOOK_DIR falls back to BINDERY_LIBRARY_DIR when unset so
// ebook-only installs continue to work unchanged.
// BINDERY_AUDIOBOOK_DOWNLOAD_DIR falls back to BINDERY_DOWNLOAD_DIR when
// unset so existing single-download-dir installs continue to work unchanged.
// BINDERY_DOWNLOAD_PATH_REMAP is a comma-separated list of `from:to` pairs
// applied to paths returned by the download client before bindery reads
// them, for cases where SAB and bindery run in separate containers that
// mount the same storage at different paths.
// BINDERY_API_KEY is honoured as a one-time seed for the persisted API key
// on first boot only. Once saved to the DB, rotating the key in the UI
// takes precedence and the env var becomes a no-op.
func Load() *Config {
	return &Config{
		Port:                     envOr("BINDERY_PORT", "8787"),
		DBPath:                   envOr("BINDERY_DB_PATH", defaultDBPath(runtime.GOOS, os.UserConfigDir)),
		DataDir:                  envOr("BINDERY_DATA_DIR", defaultDataDir(runtime.GOOS, os.UserConfigDir)),
		PreMigrationBackup:       !envOff("BINDERY_PRE_MIGRATION_BACKUP"),
		LogLevel:                 envOr("BINDERY_LOG_LEVEL", "info"),
		APIKey:                   envOr("BINDERY_API_KEY", ""),
		DownloadDir:              envOr("BINDERY_DOWNLOAD_DIR", defaultDownloadDir(runtime.GOOS)),
		AudiobookDownloadDir:     envOr("BINDERY_AUDIOBOOK_DOWNLOAD_DIR", ""),
		LibraryDir:               envOr("BINDERY_LIBRARY_DIR", "/books"),
		AudiobookDir:             envOr("BINDERY_AUDIOBOOK_DIR", ""),
		EnhancedHardcoverAPI:     envBool("BINDERY_ENHANCED_HARDCOVER_API", true),
		DownloadPathRemap:        envOr("BINDERY_DOWNLOAD_PATH_REMAP", ""),
		ProxyAuthHeader:          envOr("BINDERY_PROXY_AUTH_HEADER", "X-Forwarded-User"),
		ProxyAutoProvision:       envBool("BINDERY_PROXY_AUTO_PROVISION", true),
		OIDCRedirectBaseURL:      envOr("BINDERY_OIDC_REDIRECT_BASE_URL", ""),
		LocalAuthEnabled:         envBool("BINDERY_LOCAL_AUTH_ENABLED", true),
		OIDCAutoProvision:        envBool("BINDERY_OIDC_AUTO_PROVISION", true),
		OIDCEmailLink:            envBool("BINDERY_OIDC_EMAIL_LINK", false),
		OIDCDefaultRole:          normalizeOIDCRole(envOr("BINDERY_OIDC_DEFAULT_ROLE", "user")),
		OIDCAdminGroup:           strings.TrimSpace(envOr("BINDERY_OIDC_ADMIN_GROUP", "")),
		OIDCGroupClaim:           envOr("BINDERY_OIDC_GROUP_CLAIM", "groups"),
		LogRetentionDays:         envInt("BINDERY_LOG_RETENTION_DAYS", 14),
		DownloadRetentionDays:    envIntAllowZero("BINDERY_DOWNLOAD_RETENTION_DAYS", 90),
		ImageCacheMaxMB:          min(envInt("BINDERY_IMAGE_CACHE_MAX_MB", 2048), MaxImageCacheMB),
		RateLimitMaxFailures:     envInt("BINDERY_RATE_LIMIT_MAX_FAILURES", 5),
		RateLimitWindowMinutes:   envInt("BINDERY_RATE_LIMIT_WINDOW_MINUTES", 15),
		URLBase:                  normalizeURLBase(envOr("BINDERY_URL_BASE", "")),
		FrameAncestors:           strings.TrimSpace(envOr("BINDERY_FRAME_ANCESTORS", "")),
		OutboundProxy:            envOr("BINDERY_OUTBOUND_PROXY", ""),
		OutboundProxyBypassLocal: envBool("BINDERY_OUTBOUND_PROXY_BYPASS_LOCAL", true),
		OutboundProxyNoProxy:     envOr("BINDERY_OUTBOUND_PROXY_NO_PROXY", ""),
	}
}

// normalizeURLBase ensures the prefix always starts with "/" and never ends
// with one. Full URLs are reduced to their path component so that copy-paste
// of a full origin URL (e.g. "https://example.com/bindery") still works.
// Returns "" for an empty or root-only value so callers can use a simple
// `if cfg.URLBase != ""` check.
func normalizeURLBase(raw string) string {
	s := strings.TrimSpace(raw)
	// Drop scheme + host if someone passed a full URL.
	if i := strings.Index(s, "://"); i >= 0 {
		rest := s[i+3:]
		if j := strings.Index(rest, "/"); j >= 0 {
			s = rest[j:]
		} else {
			s = ""
		}
	}
	s = strings.TrimRight(s, "/")
	if s == "" || s == "/" {
		return ""
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	return s
}

// defaultDownloadDir is the BINDERY_DOWNLOAD_DIR used when the variable is not
// set. Linux and macOS keep the historical `/downloads`. Windows has none: a
// path with no drive letter there resolves against whatever drive Bindery
// started on, so `/downloads` named a folder nobody created, and the health
// check then insisted every client save under it (#2902). Unset is a state
// the rest of Bindery already handles: no save path is sent, the health check
// only asks that the client's folder exist, and Manual Import still allows the
// library and root folders.
func defaultDownloadDir(goos string) string {
	if goos == "windows" {
		return ""
	}
	return "/downloads"
}

// defaultDBPath resolves the platform-appropriate SQLite path. Linux keeps the
// historical `/config/bindery.db` so existing Docker / Helm / bare-metal
// deployments that bind-mount `/config` are unchanged. Windows and macOS
// resolve under os.UserConfigDir so double-clicking the published binary
// works without setting env vars. Falls back to `/config/bindery.db` if
// UserConfigDir errors (vanishingly rare; cmd/bindery's db.Open preflight
// catches the resulting write failure with a clear message).
func defaultDBPath(goos string, userConfigDir func() (string, error)) string {
	if goos != "linux" {
		if d, err := userConfigDir(); err == nil {
			return filepath.Join(d, "Bindery", "bindery.db")
		}
	}
	return "/config/bindery.db"
}

// defaultDataDir mirrors defaultDBPath for BINDERY_DATA_DIR (where backups
// land). Same linux-preserving logic so the two stay in the same directory
// on every platform.
func defaultDataDir(goos string, userConfigDir func() (string, error)) string {
	if goos != "linux" {
		if d, err := userConfigDir(); err == nil {
			return filepath.Join(d, "Bindery")
		}
	}
	return "/config"
}

// normalizeOIDCRole validates the BINDERY_OIDC_DEFAULT_ROLE value. The three
// role names ("admin", "user", "requester") are accepted case-insensitively;
// anything else (typos, empty, "moderator") falls back to "user" so a
// misconfigured env var can never silently grant unintended privileges.
func normalizeOIDCRole(raw string) string {
	role := strings.ToLower(strings.TrimSpace(raw))
	if auth.ValidRole(role) {
		return role
	}
	return auth.RoleUser
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// MaxImageCacheMB is the most BINDERY_IMAGE_CACHE_MAX_MB can ask for: 1 TiB.
// A larger value is brought down to it, which keeps the megabyte to byte
// conversion well inside an int64 and is far beyond any cover cache.
const MaxImageCacheMB = 1 << 20

func envInt(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

// envIntAllowZero is envInt for a setting where 0 is a real value (here, "off")
// rather than "unset". A negative or unparseable value falls back.
func envIntAllowZero(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
	}
	return fallback
}

// envOff reports whether key is set to off, false, 0, no or disabled. Anything
// else, including unset, is on.
func envOff(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "off", "false", "0", "no", "disabled":
		return true
	}
	return false
}

func envBool(key string, fallback bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch v {
	case "false", "0", "no":
		return false
	case "true", "1", "yes":
		return true
	}
	return fallback
}
