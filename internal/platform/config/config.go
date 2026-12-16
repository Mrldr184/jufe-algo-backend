// Package config loads the process environment configuration.
//
// Design sources:
//   - docs/本地跑起来.md (env table; DATA_DIR is required only in prod)
//   - I-23 (DATA_DIR layering: dev defaults to ./data, prod must be explicit)
//   - 《部署与运维》 (fail-fast on missing required values)
//
// The package is pure: it reads an injected getenv function, performs no I/O, and
// returns a fully validated value. Composition root (cmd/server) calls Load once.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// AppEnv values documented in 《本地跑起来》
const (
	EnvDev  = "dev"
	EnvProd = "prod"
)

// Defaults from 《本地跑起来》 and I-23.
const (
	defaultDataDir    = "./data"
	defaultHTTPAddr   = "127.0.0.1:8000"
	defaultMetrics    = "127.0.0.1:9090"
	defaultLogLevel   = "info"
	defaultCookie     = "jufe_sid"
	defaultPluginPro  = "1"
	defaultAdminUser  = "jufe_admin"
	defaultAdminName  = "管理员"
	defaultDBMaxConns = 10
	defaultDBMinConns = 1
	defaultLockTimout = 4 * time.Second
	// Culture orphan-asset sweep (《文化与公告》): 12h cadence, 24h grace, 200 per batch.
	defaultAssetGCInterval = 12 * time.Hour
	defaultAssetGCGrace    = 24 * time.Hour
	defaultAssetGCBatch    = 200
)

// Errors returned by LoadFrom. Callers only need to surface the message; tests
// match with errors.Is.
var (
	ErrMissingDatabaseURL = errors.New("DATABASE_URL is required")
	ErrMissingDataDirProd = errors.New("DATA_DIR is required when APP_ENV=prod")
	ErrInvalidAppEnv      = errors.New("invalid APP_ENV")
	ErrInvalidLogLevel    = errors.New("invalid LOG_LEVEL")
	ErrInvalidAddr        = errors.New("invalid listen address")
	ErrInvalidDBPool      = errors.New("invalid database pool configuration")
	ErrInvalidAssetGC     = errors.New("invalid culture asset GC configuration")
	// ErrInvalidPluginLanguageBackfill fails config loading so a malformed
	// window never silently enables or disables history backfill.
	ErrInvalidPluginLanguageBackfill = errors.New("invalid PLUGIN_LANGUAGE_BACKFILL_UNTIL")
)

// Config is the flat, validated process configuration.
type Config struct {
	DatabaseURL string

	// DataDir is the root for uploads/exports. dev defaults to ./data;
	// prod must set it explicitly (I-23).
	DataDir   string
	UploadDir string
	ExportDir string

	HTTPAddr    string
	MetricsAddr string
	AppEnv      string
	LogLevel    slog.Level

	SessionCookieName string
	PluginMinProtocol string

	// OJIStartupFetch runs the OJI fetch-style periodic jobs once at startup (source
	// freshness scan + contest calendar), so a fresh deployment does not wait a whole
	// hour for the first probe/calendar pull. Default true; OJI_STARTUP_FETCH=off is for
	// test databases and network-isolated drills (《数据从哪里来》).
	OJIStartupFetch bool

	BootstrapAdminUsername string
	BootstrapAdminPassword string
	BootstrapAdminName     string

	// Database pool knobs (W1-B04). Optional env: DB_MAX_CONNS / DB_MIN_CONNS /
	// DB_LOCK_TIMEOUT; defaults are 10 / 1 / 4s (3~5s per 《代码怎么组织》).
	DBMaxConns    int32
	DBMinConns    int32
	DBLockTimeout time.Duration

	// CultureAssetGC is the orphan culture-image sweep (《文化与公告》). Enabled by
	// default; knobs are CULTURE_ASSET_GC_ENABLED / _DRY_RUN / _INTERVAL / _GRACE / _BATCH.
	CultureAssetGC CultureAssetGC

	// PluginLanguageBackfillUntil is the exclusive upper bound of the window in
	// which a plugin page resync may overwrite the language of an existing LUOGU
	// submission. Zero disables backfill. Set by PLUGIN_LANGUAGE_BACKFILL_UNTIL
	// (RFC3339 with timezone); active strictly while now < until.
	PluginLanguageBackfillUntil time.Time
}

// CultureAssetGC configures the periodic orphan-asset collector.
type CultureAssetGC struct {
	// Enabled starts the background loop (default true).
	Enabled bool
	// DryRun only counts and logs candidates (default false).
	DryRun bool
	// Interval is the sweep cadence (default 12h, allowed 1h..24h).
	Interval time.Duration
	// Grace is the minimum orphan age before collection (default 24h).
	Grace time.Duration
	// Batch bounds one transaction (default 200, allowed 1..1000).
	Batch int
}

// IsProd reports whether the process runs in production mode.
func (c Config) IsProd() bool { return c.AppEnv == EnvProd }

// Load reads the process environment.
func Load() (Config, error) { return LoadFrom(os.Getenv) }

// LoadFrom parses and validates configuration using getenv. It never touches
// globals beyond the injected getenv, which keeps it table-testable.
func LoadFrom(getenv func(string) string) (Config, error) {
	cfg := Config{
		DatabaseURL:            strings.TrimSpace(getenv("DATABASE_URL")),
		DataDir:                strings.TrimSpace(getenv("DATA_DIR")),
		HTTPAddr:               envOr(getenv, "HTTP_ADDR", defaultHTTPAddr),
		MetricsAddr:            envOr(getenv, "METRICS_ADDR", defaultMetrics),
		AppEnv:                 strings.ToLower(envOr(getenv, "APP_ENV", EnvDev)),
		SessionCookieName:      envOr(getenv, "SESSION_COOKIE_NAME", defaultCookie),
		PluginMinProtocol:      envOr(getenv, "PLUGIN_MIN_PROTOCOL", defaultPluginPro),
		OJIStartupFetch:        boolEnv(getenv, "OJI_STARTUP_FETCH", true),
		BootstrapAdminUsername: envOr(getenv, "BOOTSTRAP_ADMIN_USERNAME", defaultAdminUser),
		BootstrapAdminPassword: strings.TrimSpace(getenv("BOOTSTRAP_ADMIN_PASSWORD")),
		BootstrapAdminName:     envOr(getenv, "BOOTSTRAP_ADMIN_NAME", defaultAdminName),
	}

	if err := cfg.validateCore(); err != nil {
		return Config{}, err
	}
	if err := cfg.resolveDirs(getenv); err != nil {
		return Config{}, err
	}
	level, err := ParseLogLevel(envOr(getenv, "LOG_LEVEL", defaultLogLevel))
	if err != nil {
		return Config{}, err
	}
	cfg.LogLevel = level
	if err := cfg.resolveDBPool(getenv); err != nil {
		return Config{}, err
	}
	if err := cfg.resolveCultureAssetGC(getenv); err != nil {
		return Config{}, err
	}
	if err := cfg.resolvePluginLanguageBackfill(getenv); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c *Config) validateCore() error {
	if c.DatabaseURL == "" {
		return fmt.Errorf("%w: set it to the PostgreSQL connection URL, "+
			"e.g. postgres://user:pass@127.0.0.1:55432/algo?sslmode=disable", ErrMissingDatabaseURL)
	}
	if c.AppEnv != EnvDev && c.AppEnv != EnvProd {
		return fmt.Errorf("%w %q: must be %q or %q", ErrInvalidAppEnv, c.AppEnv, EnvDev, EnvProd)
	}
	if err := validateListenAddr(c.HTTPAddr); err != nil {
		return fmt.Errorf("HTTP_ADDR: %w", err)
	}
	if err := validateListenAddr(c.MetricsAddr); err != nil {
		return fmt.Errorf("METRICS_ADDR: %w", err)
	}
	return nil
}

// resolveDirs applies the DATA_DIR layering rule (I-23) and derives
// UPLOAD_DIR / EXPORT_DIR.
func (c *Config) resolveDirs(getenv func(string) string) error {
	switch {
	case c.DataDir == "" && c.IsProd():
		return fmt.Errorf("%w: prod deployments must set DATA_DIR explicitly "+
			"(e.g. /opt/jufe-algo/data); dev may omit it to default to %s",
			ErrMissingDataDirProd, defaultDataDir)
	case c.DataDir == "":
		c.DataDir = defaultDataDir
	}
	// Relative DATA_DIR is tolerated only in dev; prod paths must be absolute so
	// systemd WorkingDirectory changes cannot silently relocate data.
	if c.IsProd() && !isAbsolutePath(c.DataDir) {
		return fmt.Errorf("%w: DATA_DIR %q must be an absolute path in prod", ErrMissingDataDirProd, c.DataDir)
	}
	c.UploadDir = envOr(getenv, "UPLOAD_DIR", filepath.Join(c.DataDir, "uploads"))
	c.ExportDir = envOr(getenv, "EXPORT_DIR", filepath.Join(c.DataDir, "exports"))
	return nil
}

func (c *Config) resolveDBPool(getenv func(string) string) error {
	maxConns, err := intEnv(getenv, "DB_MAX_CONNS", defaultDBMaxConns)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidDBPool, err)
	}
	minConns, err := intEnv(getenv, "DB_MIN_CONNS", defaultDBMinConns)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidDBPool, err)
	}
	if maxConns <= 0 || minConns < 0 || minConns > maxConns {
		return fmt.Errorf("%w: need 0 <= DB_MIN_CONNS <= DB_MAX_CONNS and DB_MAX_CONNS > 0 (got %d/%d)",
			ErrInvalidDBPool, minConns, maxConns)
	}
	lockTimeout := defaultLockTimout
	if raw := strings.TrimSpace(getenv("DB_LOCK_TIMEOUT")); raw != "" {
		parsed, parseErr := time.ParseDuration(raw)
		if parseErr != nil || parsed < time.Second || parsed > 30*time.Second {
			return fmt.Errorf("%w: DB_LOCK_TIMEOUT %q must be a duration in [1s, 30s]",
				ErrInvalidDBPool, raw)
		}
		lockTimeout = parsed
	}
	c.DBMaxConns = int32(maxConns)
	c.DBMinConns = int32(minConns)
	c.DBLockTimeout = lockTimeout
	return nil
}

// resolveCultureAssetGC parses the optional CULTURE_ASSET_GC_* block. Enabled by
// default (the leak is real and silent); every value is bounded so a typo cannot
// turn the sweep into a hot loop or an unbounded transaction.
func (c *Config) resolveCultureAssetGC(getenv func(string) string) error {
	gc := CultureAssetGC{
		Enabled:  boolEnv(getenv, "CULTURE_ASSET_GC_ENABLED", true),
		DryRun:   boolEnv(getenv, "CULTURE_ASSET_GC_DRY_RUN", false),
		Interval: defaultAssetGCInterval,
		Grace:    defaultAssetGCGrace,
		Batch:    defaultAssetGCBatch,
	}
	if raw := strings.TrimSpace(getenv("CULTURE_ASSET_GC_INTERVAL")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed < time.Hour || parsed > 24*time.Hour {
			return fmt.Errorf("%w: CULTURE_ASSET_GC_INTERVAL %q must be a duration in [1h, 24h]",
				ErrInvalidAssetGC, raw)
		}
		gc.Interval = parsed
	}
	if raw := strings.TrimSpace(getenv("CULTURE_ASSET_GC_GRACE")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed < 0 || parsed > 30*24*time.Hour {
			return fmt.Errorf("%w: CULTURE_ASSET_GC_GRACE %q must be a duration in [0, 720h]",
				ErrInvalidAssetGC, raw)
		}
		gc.Grace = parsed
	}
	if raw := strings.TrimSpace(getenv("CULTURE_ASSET_GC_BATCH")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 1000 {
			return fmt.Errorf("%w: CULTURE_ASSET_GC_BATCH %q must be an integer in [1, 1000]",
				ErrInvalidAssetGC, raw)
		}
		gc.Batch = value
	}
	c.CultureAssetGC = gc
	return nil
}

// resolvePluginLanguageBackfill parses the optional history-backfill deadline.
// Empty/absent means disabled; a malformed value fails config loading rather than
// silently leaving the window closed (or accidentally open) in production.
func (c *Config) resolvePluginLanguageBackfill(getenv func(string) string) error {
	raw := strings.TrimSpace(getenv("PLUGIN_LANGUAGE_BACKFILL_UNTIL"))
	if raw == "" {
		c.PluginLanguageBackfillUntil = time.Time{}
		return nil
	}
	until, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return fmt.Errorf("%w: %q must be an RFC3339 timestamp with timezone, e.g. 2026-12-21T00:00:00+08:00",
			ErrInvalidPluginLanguageBackfill, raw)
	}
	c.PluginLanguageBackfillUntil = until
	return nil
}

// boolEnv parses an optional on/off switch; empty keeps the default.
func boolEnv(getenv func(string) string, key string, fallback bool) bool {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback
	}
	switch strings.ToLower(raw) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

// ParseLogLevel accepts the slog level names documented in 《本地跑起来》
func ParseLogLevel(value string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("%w %q: must be debug, info, warn or error", ErrInvalidLogLevel, value)
	}
}

// validateListenAddr accepts host:port with a non-empty numeric port.
func validateListenAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%w %q: must be host:port", ErrInvalidAddr, addr)
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return fmt.Errorf("%w %q: port must be numeric", ErrInvalidAddr, addr)
	}
	// Empty host would bind all interfaces; config requires an explicit host
	// (《本地跑起来》 keeps both HTTP and metrics on loopback by default).
	if strings.TrimSpace(host) == "" {
		return fmt.Errorf("%w %q: host must not be empty", ErrInvalidAddr, addr)
	}
	return nil
}

// isAbsolutePath accepts both platform-native absolute paths and POSIX-rooted
// paths, so Linux prod paths (/opt/jufe-algo/data) validate on any dev machine.
func isAbsolutePath(path string) bool {
	return filepath.IsAbs(path) || strings.HasPrefix(path, "/")
}

func envOr(getenv func(string) string, key, fallback string) string {
	if value := strings.TrimSpace(getenv(key)); value != "" {
		return value
	}
	return fallback
}

func intEnv(getenv func(string) string, key string, fallback int) (int, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s=%q is not an integer", key, raw)
	}
	return value, nil
}
