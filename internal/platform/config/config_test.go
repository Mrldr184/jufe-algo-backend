package config

import (
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func envMap(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

// wantDefaults asserts the dev-mode defaults documented in 《本地跑起来》 and I-23.
func wantDefaults(t *testing.T, cfg Config) {
	t.Helper()
	if cfg.DataDir != "./data" {
		t.Errorf("DataDir = %q, want ./data", cfg.DataDir)
	}
	if cfg.UploadDir != filepath.Join("./data", "uploads") || cfg.ExportDir != filepath.Join("./data", "exports") {
		t.Errorf("upload/export = %q/%q", cfg.UploadDir, cfg.ExportDir)
	}
	if cfg.HTTPAddr != "127.0.0.1:8000" || cfg.MetricsAddr != "127.0.0.1:9090" {
		t.Errorf("addrs = %q/%q", cfg.HTTPAddr, cfg.MetricsAddr)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v", cfg.LogLevel)
	}
	if cfg.SessionCookieName != "jufe_sid" {
		t.Errorf("cookie = %q", cfg.SessionCookieName)
	}
	if cfg.DBMaxConns != 10 || cfg.DBMinConns != 1 || cfg.DBLockTimeout != 4*time.Second {
		t.Errorf("pool = %d/%d/%s", cfg.DBMaxConns, cfg.DBMinConns, cfg.DBLockTimeout)
	}
	if !cfg.OJIStartupFetch {
		t.Errorf("OJIStartupFetch = false, want true（默认 on：部署后第一小时不能空）")
	}
}

// TestOJIStartupFetchSwitch covers OJI_STARTUP_FETCH 的取值口径（t18）。
func TestOJIStartupFetchSwitch(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"", true},
		{"on", true},
		{"1", true},
		{"off", false},
		{"0", false},
		{"false", false},
	}
	for _, tc := range cases {
		env := map[string]string{"DATABASE_URL": "postgres://u:p@127.0.0.1:5432/algo"}
		if tc.value != "" {
			env["OJI_STARTUP_FETCH"] = tc.value
		}
		cfg, err := LoadFrom(envMap(env))
		if err != nil {
			t.Fatalf("OJI_STARTUP_FETCH=%q: %v", tc.value, err)
		}
		if cfg.OJIStartupFetch != tc.want {
			t.Errorf("OJI_STARTUP_FETCH=%q → %v, want %v", tc.value, cfg.OJIStartupFetch, tc.want)
		}
	}
}

type loadCase struct {
	name    string
	env     map[string]string
	wantErr error
	check   func(t *testing.T, cfg Config)
}

// runLoadCases executes the table shared by LoadFrom tests.
func runLoadCases(t *testing.T, tests []loadCase) {
	t.Helper()
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := LoadFrom(envMap(tc.env))
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.check != nil {
				tc.check(t, cfg)
			}
		})
	}
}

func TestLoadFromRequiredAndDefaults(t *testing.T) {
	t.Parallel()
	tests := []loadCase{
		{
			name:    "missing database url fails fast",
			env:     map[string]string{},
			wantErr: ErrMissingDatabaseURL,
		},
		{
			name:    "blank database url fails fast",
			env:     map[string]string{"DATABASE_URL": "   "},
			wantErr: ErrMissingDatabaseURL,
		},
		{
			name:  "dev defaults data dir to ./data",
			env:   map[string]string{"DATABASE_URL": "postgres://x"},
			check: wantDefaults,
		},
		{
			name:    "invalid app env",
			env:     map[string]string{"DATABASE_URL": "postgres://x", "APP_ENV": "staging"},
			wantErr: ErrInvalidAppEnv,
		},
		{
			name:    "invalid log level",
			env:     map[string]string{"DATABASE_URL": "postgres://x", "LOG_LEVEL": "verbose"},
			wantErr: ErrInvalidLogLevel,
		},
		{
			name:    "invalid http addr",
			env:     map[string]string{"DATABASE_URL": "postgres://x", "HTTP_ADDR": "127.0.0.1"},
			wantErr: ErrInvalidAddr,
		},
		{
			name:    "invalid db pool bounds",
			env:     map[string]string{"DATABASE_URL": "postgres://x", "DB_MAX_CONNS": "2", "DB_MIN_CONNS": "5"},
			wantErr: ErrInvalidDBPool,
		},
		{
			name:    "invalid lock timeout",
			env:     map[string]string{"DATABASE_URL": "postgres://x", "DB_LOCK_TIMEOUT": "500ms"},
			wantErr: ErrInvalidDBPool,
		},
	}
	runLoadCases(t, tests)
}

func TestLoadFromDataDirLayering(t *testing.T) {
	t.Parallel()
	// POSIX-rooted absolute path, as Linux prod deployments pass it.
	const prodDir = "/opt/jufe-algo/data"
	tests := []loadCase{
		{
			name:    "prod without DATA_DIR fails fast (I-23)",
			env:     map[string]string{"DATABASE_URL": "postgres://x", "APP_ENV": "prod"},
			wantErr: ErrMissingDataDirProd,
		},
		{
			name:    "prod with relative DATA_DIR is rejected",
			env:     map[string]string{"DATABASE_URL": "postgres://x", "APP_ENV": "prod", "DATA_DIR": "./data"},
			wantErr: ErrMissingDataDirProd,
		},
		{
			name: "prod with absolute DATA_DIR derives upload/export",
			env:  map[string]string{"DATABASE_URL": "postgres://x", "APP_ENV": "prod", "DATA_DIR": prodDir},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				if !cfg.IsProd() {
					t.Error("IsProd() = false")
				}
				if cfg.UploadDir != filepath.Join(prodDir, "uploads") {
					t.Errorf("UploadDir = %q", cfg.UploadDir)
				}
			},
		},
		{
			name: "explicit upload/export override derived defaults",
			env:  map[string]string{"DATABASE_URL": "postgres://x", "UPLOAD_DIR": "/tmp/u", "EXPORT_DIR": "/tmp/e"},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				if cfg.UploadDir != "/tmp/u" || cfg.ExportDir != "/tmp/e" {
					t.Errorf("dirs = %q/%q", cfg.UploadDir, cfg.ExportDir)
				}
			},
		},
		{
			name: "explicit db pool values",
			env: map[string]string{
				"DATABASE_URL": "postgres://x", "DB_MAX_CONNS": "20",
				"DB_MIN_CONNS": "2", "DB_LOCK_TIMEOUT": "5s",
			},
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				if cfg.DBMaxConns != 20 || cfg.DBMinConns != 2 || cfg.DBLockTimeout != 5*time.Second {
					t.Errorf("pool = %d/%d/%s", cfg.DBMaxConns, cfg.DBMinConns, cfg.DBLockTimeout)
				}
			},
		},
	}
	runLoadCases(t, tests)
}

// TestPluginLanguageBackfillUntil covers the optional history-backfill window:
// absent/blank keeps it disabled, RFC3339 with timezone parses, malformed fails load.
func TestPluginLanguageBackfillUntil(t *testing.T) {
	t.Parallel()
	base := map[string]string{"DATABASE_URL": "postgres://x"}
	with := func(value string) map[string]string {
		env := map[string]string{"DATABASE_URL": base["DATABASE_URL"]}
		if value != "" {
			env["PLUGIN_LANGUAGE_BACKFILL_UNTIL"] = value
		}
		return env
	}
	valid := []struct {
		name string
		raw  string
		want time.Time
	}{
		{"shanghai offset", "2026-12-21T00:00:00+08:00", time.Date(2026, 12, 20, 16, 0, 0, 0, time.UTC)},
		{"utc", "2026-12-21T00:00:00Z", time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)},
	}
	for _, tc := range valid {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := LoadFrom(envMap(with(tc.raw)))
			if err != nil {
				t.Fatalf("LoadFrom(%q): %v", tc.raw, err)
			}
			if !cfg.PluginLanguageBackfillUntil.Equal(tc.want) {
				t.Fatalf("PluginLanguageBackfillUntil = %s, want instant %s",
					cfg.PluginLanguageBackfillUntil, tc.want)
			}
		})
	}
	for _, raw := range []string{"", "   "} {
		cfg, err := LoadFrom(envMap(with(raw)))
		if err != nil {
			t.Fatalf("empty value must be accepted as disabled: %v", err)
		}
		if !cfg.PluginLanguageBackfillUntil.IsZero() {
			t.Fatalf("empty value enabled backfill until %s, want zero/disabled", cfg.PluginLanguageBackfillUntil)
		}
	}
	invalid := []string{
		"2026-12-21",
		"2026-12-21T00:00:00",
		"2026-12-21 00:00:00+08:00",
		"tomorrow",
	}
	for _, raw := range invalid {
		if _, err := LoadFrom(envMap(with(raw))); !errors.Is(err, ErrInvalidPluginLanguageBackfill) {
			t.Fatalf("PLUGIN_LANGUAGE_BACKFILL_UNTIL=%q err = %v, want ErrInvalidPluginLanguageBackfill", raw, err)
		}
	}
}

func TestParseLogLevel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in      string
		want    slog.Level
		wantErr bool
	}{
		{"debug", slog.LevelDebug, false},
		{"DEBUG", slog.LevelDebug, false},
		{"info", slog.LevelInfo, false},
		{"warn", slog.LevelWarn, false},
		{"warning", slog.LevelWarn, false},
		{"error", slog.LevelError, false},
		{"", 0, true},
		{"trace", 0, true},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()
			got, err := ParseLogLevel(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseLogLevel(%q) = %v, want error", tc.in, got)
				}
				if !strings.Contains(err.Error(), "LOG_LEVEL") {
					t.Fatalf("error should name LOG_LEVEL, got %v", err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ParseLogLevel(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
			}
		})
	}
}
