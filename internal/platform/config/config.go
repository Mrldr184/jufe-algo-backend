// Package config loads the process environment configuration.
//
// Design sources:
//   - docs/架构重构/附录/H-W0执行手册.md §6 (env table; DATA_DIR is required only in prod)
//   - .tmp/lead/ISSUES.md I-23 (DATA_DIR layering: dev defaults to ./data, prod must be explicit)
//   - 00 §8 (fail-fast on missing required values)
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

// AppEnv values documented in H §6.
const (
	EnvDev  = "dev"
	EnvProd = "prod"
)

// Defaults from H §6 and I-23.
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

	BootstrapAdminUsername string
	BootstrapAdminPassword string
	BootstrapAdminName     string

	// Database pool knobs (W1-B04). Optional env: DB_MAX_CONNS / DB_MIN_CONNS /
	// DB_LOCK_TIMEOUT; defaults are 10 / 1 / 4s (3~5s per 03 §1.2).
	DBMaxConns    int32
	DBMinConns    int32
	DBLockTimeout time.Duration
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

// ParseLogLevel accepts the slog level names documented in H §6.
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
	// (H §6 keeps both HTTP and metrics on loopback by default).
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
