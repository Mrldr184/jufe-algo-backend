package testutil

// NewOrgStack composes the real IAM + ORG modules on a throwaway PostgreSQL database.
//
// Why this lives in test/testutil: cmd/server is the only composition root, and
// internal/org/internal/repo is unreachable from test/** (Go internal rule). The
// exported module constructors (iam.New / org.New) are the supported seam, so
// building the stack through them also proves the composition root wiring works.
//
// Everything is opt-in: without JUFE_TEST_POSTGRES_DSN the calling test is skipped
// (《测试怎么做》 — PR tier runs without a database).

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/iam"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/org"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
)

// SaltSource is a tiny deterministic password-hash seam for tests that only need
// rows to exist (the real Argon2id hasher is used when SaltSource is nil).
type uuidV7Generator struct{}

// New mints UUIDv7 like the production platform/ids generator.
func (uuidV7Generator) New() (uuid.UUID, error) { return uuid.NewV7() }

// OrgStack is the assembled IAM+ORG pair plus its database handle.
type OrgStack struct {
	DSN  string
	DB   *db.DB
	IAM  *iam.Module
	Org  *org.Module
	Log  *slog.Logger
	mu   sync.Mutex
	used bool
}

// NewOrgStack creates and migrates a fresh algo_test_* database, then assembles
// IAM and ORG through their public module constructors.
func NewOrgStack(t *testing.T) *OrgStack {
	t.Helper()
	dsn := NewTestDatabase(t) // skips the test when no DSN is configured
	// Apply the baseline schema directly: this keeps the ORG stack usable even while
	// cmd/server is mid-edit (a build failure there must not mask ORG results).
	ApplyMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("open db facade: %v", err)
	}
	t.Cleanup(database.Close)

	iamModule := newIAM(t, database, logger)
	orgModule := newOrg(t, database, iamModule, logger)
	return &OrgStack{DSN: dsn, DB: database, IAM: iamModule, Org: orgModule, Log: logger}
}

// newIAM assembles IAM with the minimum collaborators the ORG stack needs.
func newIAM(t *testing.T, database *db.DB, logger *slog.Logger) *iam.Module {
	t.Helper()
	return iam.New(iam.Deps{
		DB:                  database,
		IDs:                 uuidV7Generator{},
		Clock:               clock.System{},
		Audit:               nil, // audit is best-effort in tests; ORG/iam tolerate nil
		Config:              stubConfig{},
		Purgers:             iamapp.Purgers{},
		ExportFiles:         nil,
		ClaimRegistrar:      nil,
		Logger:              logger,
		Sessions:            nil, // HTTP handlers are not exercised here
		ErrorHandler:        nil,
		RequestErrorHandler: nil,
	})
}

// newOrg assembles ORG on top of the IAM ports. HTTP handlers are not exercised
// here: every direct use-case call passes its actor explicitly.
func newOrg(t *testing.T, database *db.DB, iamModule *iam.Module, logger *slog.Logger) *org.Module {
	t.Helper()
	return org.New(org.Deps{
		Database:   database,
		Clock:      clock.System{},
		Audit:      nil,
		Logger:     logger,
		IAMReader:  iamModule.Reader,
		UserReader: iamModule.Reader,
		Registrar:  iamModule.Registration,
		// ADMIN roster imports sync claimed users' display names in the same tx.
		NameSyncer: iamModule.NameSync,
	})
}

// CountRows runs a scalar integer query against the stack database.
func (s *OrgStack) CountRows(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.DB.Pool().QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

// ScalarString runs a scalar text query against the stack database.
func (s *OrgStack) ScalarString(t *testing.T, query string, args ...any) string {
	t.Helper()
	var out string
	if err := s.DB.Pool().QueryRow(context.Background(), query, args...).Scan(&out); err != nil {
		t.Fatalf("scalar query %q: %v", query, err)
	}
	return out
}

// Exec runs one statement against the stack database.
func (s *OrgStack) Exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := s.DB.Pool().Exec(context.Background(), query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

// stubConfig is an empty ops.system_configs reader (teacher invite code absent).
//
// It implements platform/configreader.Reader (Get returns json.RawMessage) so IAM's
// teacher-registration path reports "invite code not configured" instead of failing
// on a nil collaborator.
type stubConfig struct{}

// Get implements configreader.Reader.
func (stubConfig) Get(ctx context.Context, key string) (json.RawMessage, error) {
	return nil, iamapp.ErrConfigNotFound
}
