package testutil

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/platform/problem"
)

func TestModuleRootFindsGoMod(t *testing.T) {
	root := ModuleRoot(t)
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("ModuleRoot = %q, no go.mod: %v", root, err)
	}
}

func TestSafeTestDBNameGuardsProtectedDatabases(t *testing.T) {
	for _, name := range []string{"algo", "postgres", "template1", "production"} {
		if err := SafeTestDBName(name); err == nil {
			t.Fatalf("SafeTestDBName(%q) accepted a non-test database", name)
		}
	}
	if err := SafeTestDBName(TestDBPrefix + "123_1"); err != nil {
		t.Fatalf("SafeTestDBName rejected a test database: %v", err)
	}
}

func TestDSNForDatabaseSwapsNameAndKeepsQuery(t *testing.T) {
	cases := []struct {
		base, name, want string
	}{
		{"postgres://u:p@h:5432/algo?sslmode=disable", "algo_test_1", "postgres://u:p@h:5432/algo_test_1?sslmode=disable"},
		{"postgres://u:p@h/algo", "algo_test_2", "postgres://u:p@h/algo_test_2"},
		{"invalid-dsn", "algo_test_3", "invalid-dsn"},
	}
	for _, tc := range cases {
		if got := DSNForDatabase(tc.base, tc.name); got != tc.want {
			t.Fatalf("DSNForDatabase(%q,%q) = %q, want %q", tc.base, tc.name, got, tc.want)
		}
	}
}

func TestPostgresDSNPrefersExplicitVariable(t *testing.T) {
	t.Setenv(PostgresDSNEnv, "  postgres://explicit  ")
	t.Setenv(LegacyPostgresDSNEnv, "postgres://legacy")
	if got := PostgresDSN(); got != "postgres://explicit" {
		t.Fatalf("PostgresDSN = %q, want explicit", got)
	}
	if got := MaintenanceDSN(); got != "postgres://explicit" {
		t.Fatalf("MaintenanceDSN = %q", got)
	}
	if got := RequirePostgres(t, "test capability"); got != "postgres://explicit" {
		t.Fatalf("RequirePostgres = %q", got)
	}
	t.Setenv(PostgresDSNEnv, "")
	if got := PostgresDSN(); got != "postgres://legacy" {
		t.Fatalf("PostgresDSN fallback = %q, want legacy", got)
	}
}

func TestCleanEnvDropsInheritedDatabaseKnobs(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://ambient")
	t.Setenv("MIGRATIONS_DIR", "/ambient")
	env := CleanEnv()
	for _, entry := range env {
		upper := strings.ToUpper(entry)
		if strings.HasPrefix(upper, "DATABASE_URL=") || strings.HasPrefix(upper, "MIGRATIONS_DIR=") {
			t.Fatalf("CleanEnv leaked %q", entry)
		}
	}
	with := EnvWith("APP_ENV=test")
	var hasApp, hasFetch bool
	for _, entry := range with {
		if entry == "APP_ENV=test" {
			hasApp = true
		}
		if entry == DisableOJIStartupFetch {
			hasFetch = true
		}
	}
	if !hasApp || !hasFetch {
		t.Fatalf("EnvWith missing entries: app=%v fetch=%v", hasApp, hasFetch)
	}
	explicit := EnvWith("OJI_STARTUP_FETCH=on")
	count := 0
	for _, entry := range explicit {
		if strings.HasPrefix(strings.ToUpper(entry), "OJI_STARTUP_FETCH=") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("EnvWith explicit startup fetch count = %d, want 1", count)
	}
}

func TestRunResultCombinedAndSanitize(t *testing.T) {
	result := RunResult{Stdout: "out", Stderr: "err"}
	if result.Combined() != "out\nerr" {
		t.Fatalf("Combined() = %q", result.Combined())
	}
	if got := sanitize("C:\\a b/c.d:e"); strings.ContainsAny(got, ":\\/. ") {
		t.Fatalf("sanitize left path separators: %q", got)
	}
	failure := &buildFailure{err: os.ErrNotExist, output: "details"}
	if failure.Error() == "" {
		t.Fatal("buildFailure.Error() empty")
	}
}

func TestWaitForHTTPWaitsForWantedStatus(t *testing.T) {
	status := http.StatusServiceUnavailable
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
	}))
	defer server.Close()
	if err := WaitForHTTP(server.URL, http.StatusServiceUnavailable, time.Second); err != nil {
		t.Fatalf("WaitForHTTP matching status: %v", err)
	}
	if err := WaitForHTTP(server.URL, http.StatusOK, 5*time.Millisecond); err == nil {
		t.Fatal("WaitForHTTP accepted a mismatched status")
	}
}

func TestHTTPAssertionFailureBranches(t *testing.T) {
	resp := Response{Status: http.StatusBadRequest,
		Header: http.Header{"Content-Type": []string{"application/problem+json; charset=utf-8"}},
		Body:   []byte(`{"status":400,"code":"INVALID_ARGUMENT"}`)}

	if _, msg := failureMessage(t, func(r *fakeReporter) {
		RequireProblemExact(r, resp, http.StatusBadRequest, problem.InvalidArgument)
	}); !strings.Contains(msg, "content-type") {
		t.Fatalf("exact content-type failure = %q", msg)
	}
	if _, msg := failureMessage(t, func(r *fakeReporter) {
		RequireProblemExact(r, Response{Status: http.StatusNotFound, Header: resp.Header, Body: resp.Body},
			http.StatusBadRequest, problem.InvalidArgument)
	}); !strings.Contains(msg, "status = 404") {
		t.Fatalf("exact status failure = %q", msg)
	}
	if _, msg := failureMessage(t, func(r *fakeReporter) {
		RequireProblemLabeled(r, "ctx", Response{Status: http.StatusNotFound, Header: resp.Header, Body: resp.Body},
			http.StatusBadRequest, problem.InvalidArgument)
	}); !strings.Contains(msg, "ctx = 404") {
		t.Fatalf("labeled status failure = %q", msg)
	}
	if _, msg := failureMessage(t, func(r *fakeReporter) {
		RequireProblemLabeled(r, "ctx", Response{Status: http.StatusBadRequest, Header: http.Header{}, Body: resp.Body},
			http.StatusBadRequest, problem.InvalidArgument)
	}); !strings.Contains(msg, "ctx Content-Type") {
		t.Fatalf("labeled content-type failure = %q", msg)
	}

	err := problem.ErrForbidden("no")
	for name, call := range map[string]func(*fakeReporter){
		"status": func(r *fakeReporter) { RequireProblemStatus(r, err, http.StatusNotFound) },
		"code":   func(r *fakeReporter) { RequireProblemCode(r, err, problem.NotFound) },
		"error":  func(r *fakeReporter) { RequireProblemError(r, err, http.StatusForbidden, problem.NotFound) },
	} {
		if _, msg := failureMessage(t, call); msg == "" {
			t.Fatalf("%s: empty failure", name)
		}
	}

	if _, msg := failureMessage(t, func(r *fakeReporter) {
		JSONBytes(r, func() {})
	}); !strings.Contains(msg, "marshal JSON body") {
		t.Fatalf("JSONBytes failure = %q", msg)
	}
	if _, msg := failureMessage(t, func(r *fakeReporter) {
		DecodeJSONBytes[map[string]any](r, []byte("not json"))
	}); !strings.Contains(msg, "decode body") {
		t.Fatalf("DecodeJSONBytes failure = %q", msg)
	}
}
