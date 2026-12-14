// Package testutil holds shared helpers for the repository's integration and e2e tests.
//
// Scope (docs/测试怎么做.md): helpers live under test/ and are imported
// only by *_test packages; no production package may import this package.
// It contains no assertions of its own — only module discovery, binary build
// and process execution with a bounded wait (no time.Sleep anywhere).
package testutil

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// CommandTimeout bounds every child process. The tests never sleep: they wait
// for the process to exit with a hard ceiling instead (《测试怎么做》:94「禁止 sleep」).
const CommandTimeout = 30 * time.Second

// ModuleRoot walks up from the test working directory until it finds go.mod.
func ModuleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found above %q", dir)
		}
		dir = parent
	}
}

var (
	buildOnce sync.Once
	buildPath string
	buildErr  error
)

// BuildBinary builds cmd/server once per test process without a *testing.T, so
// TestMain can prepare a migrated database before individual tests run.
func BuildBinary(root string) (string, error) {
	buildOnce.Do(func() {
		name := "jufe-algo-test"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		// The build target must be unique per test PROCESS: go test runs each package in
		// its own process, so a deterministic path would let concurrent packages clobber
		// each other's binary (observed as flaky "text file busy"/exit status failures).
		out := filepath.Join(os.TempDir(), fmt.Sprintf("w0-test-bin-%d-%s", os.Getpid(), sanitize(root)), name)
		cmd := exec.Command("go", "build", "-o", out, "./cmd/server")
		cmd.Dir = root
		cmd.Env = os.Environ()
		combined, err := cmd.CombinedOutput()
		if err != nil {
			buildErr = &buildFailure{err: err, output: string(combined)}
			return
		}
		buildPath = out
	})
	if buildErr != nil {
		return "", buildErr
	}
	return buildPath, nil
}

// Binary builds cmd/server once per test process and returns its path.
// A build failure is reported as a test failure in the calling test, never skipped.
func Binary(t *testing.T) string {
	t.Helper()
	out, err := BuildBinary(ModuleRoot(t))
	if err != nil {
		t.Fatalf("build ./cmd/server: %v\n%s", err, err.(*buildFailure).output)
	}
	return out
}

type buildFailure struct {
	err    error
	output string
}

func (b *buildFailure) Error() string { return b.err.Error() }

func sanitize(s string) string {
	repl := strings.NewReplacer(":", "", "\\", "-", "/", "-", " ", "-", ".", "-")
	return repl.Replace(s)
}

// RunResult captures one child-process execution.
type RunResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
	Err      error
}

// Combined returns stdout+stderr for substring assertions.
func (r RunResult) Combined() string { return r.Stdout + "\n" + r.Stderr }

// Run executes the binary with args in dir, with an explicit env (nil = parent env
// minus DATABASE_URL/MIGRATIONS_DIR so the caller fully controls the inputs).
func Run(t *testing.T, bin, dir string, env []string, args ...string) RunResult {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	if env == nil {
		cmd.Env = CleanEnv()
	} else {
		cmd.Env = env
	}
	done := make(chan RunResult, 1)
	go func() {
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		result := RunResult{Stdout: stdout.String(), Stderr: stderr.String(), Err: err}
		if err != nil {
			var exitErr *exec.ExitError
			if ok := asExitError(err, &exitErr); ok {
				result.ExitCode = exitErr.ExitCode()
			} else {
				result.ExitCode = -1
			}
		}
		done <- result
	}()
	select {
	case result := <-done:
		return result
	case <-time.After(CommandTimeout):
		_ = cmd.Process.Kill()
		t.Fatalf("command %v in %q exceeded %s (bounded wait, no sleep)", args, dir, CommandTimeout)
		return RunResult{ExitCode: -1}
	}
}

func asExitError(err error, target **exec.ExitError) bool {
	if e, ok := err.(*exec.ExitError); ok {
		*target = e
		return true
	}
	return false
}

// ProtectedDatabases must never be dropped by a test (shared evidence databases).
var ProtectedDatabases = map[string]bool{
	"algo":              true,
	"algo_w0_05":        true,
	"algo_w0_05_goose":  true,
	"jufe_w0_04":        true,
	"jufe_w0_04_migdir": true,
	"jufe_w1_c":         true,
	"postgres":          true,
	"template0":         true,
	"template1":         true,
}

// TestDBPrefix marks databases owned by the test suite.
const TestDBPrefix = "algo_test_"

// PostgresDSNEnv is the explicit opt-in for tests that need a real PostgreSQL.
//
// PR CI has no database, and 《测试怎么做》 puts PostgreSQL-backed tests in the L3/nightly
// tier. A test must therefore never assume a local server: it opts in through this
// variable and skips (with a visible reason) when it is absent.
const PostgresDSNEnv = "JUFE_TEST_POSTGRES_DSN"

// LegacyPostgresDSNEnv is accepted for backward compatibility with the W0/W1 smoke
// scripts. It is not preferred; new call sites use PostgresDSNEnv.
const LegacyPostgresDSNEnv = "DATABASE_URL_TEST"

// PostgresDSN returns the configured maintenance DSN, or "" when nobody opted in.
// There is deliberately NO default value: a hardcoded localhost fallback turns
// "no database here" into a failure and red-lines PR CI.
func PostgresDSN() string {
	if dsn := strings.TrimSpace(os.Getenv(PostgresDSNEnv)); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv(LegacyPostgresDSNEnv))
}

// RequirePostgres skips the calling test unless a PostgreSQL DSN was configured
// explicitly. The skip message names the variable so CI logs are self-explanatory.
func RequirePostgres(t *testing.T, capability string) string {
	t.Helper()
	dsn := PostgresDSN()
	if dsn == "" {
		t.Skipf("%s not set: %s needs PostgreSQL, which is an L3/nightly capability (《测试怎么做》) and is not provisioned in the PR tier",
			PostgresDSNEnv, capability)
	}
	return dsn
}

// MaintenanceDSN is the maintenance connection used to CREATE/DROP test databases.
// Callers must gate themselves with RequirePostgres first.
func MaintenanceDSN() string { return PostgresDSN() }

// DSNForDatabase swaps the database name in a postgres:// URL.
func DSNForDatabase(base, name string) string {
	idx := strings.LastIndex(base, "/")
	if idx < 0 {
		return base
	}
	tail := base[idx+1:]
	query := ""
	if q := strings.IndexByte(tail, '?'); q >= 0 {
		query = tail[q:]
	}
	return base[:idx+1] + name + query
}

// SafeTestDBName refuses anything that is not clearly owned by the test suite.
func SafeTestDBName(name string) error {
	if ProtectedDatabases[name] {
		return fmt.Errorf("refusing to touch protected database %q (shared evidence)", name)
	}
	if !strings.HasPrefix(name, TestDBPrefix) {
		return fmt.Errorf("refusing to touch %q: test databases must be prefixed %q", name, TestDBPrefix)
	}
	return nil
}

// CleanEnv returns the parent environment without DATABASE_URL and MIGRATIONS_DIR,
// so directory-resolution assertions cannot be masked by ambient values.
func CleanEnv() []string {
	blocked := map[string]bool{"DATABASE_URL": true, "MIGRATIONS_DIR": true}
	out := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if blocked[strings.ToUpper(key)] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// DisableOJIStartupFetch turns off the OJI fetch-style periodic jobs (source freshness
// scan and contest calendar) in the child process. Tests must not let serve hit the
// network at startup: those jobs write rows into the throwaway database and race the
// tests that seed and then assert exact row counts（t18：赛历「恰好 3 行」首跑红、重跑绿）。
// Production keeps the default (on) — 部署后第一小时不能是空的。
const DisableOJIStartupFetch = "OJI_STARTUP_FETCH=off"

// EnvWith returns CleanEnv plus the given key=value pairs. Unless the caller sets
// OJI_STARTUP_FETCH itself, the test default (DisableOJIStartupFetch) is appended so
// every test-started serve boots without network-fetching RunOnStart jobs.
func EnvWith(pairs ...string) []string {
	env := append(CleanEnv(), pairs...)
	for _, pair := range pairs {
		if strings.HasPrefix(strings.ToUpper(pair), "OJI_STARTUP_FETCH=") {
			return env
		}
	}
	return append(env, DisableOJIStartupFetch)
}
