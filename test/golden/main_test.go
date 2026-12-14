package golden_test

// W3b-07 — golden suite entry point.
//
// TestMain provisions exactly one throwaway database, applies the whole migration
// chain, seeds the frozen fixture (facts + bindings only, ADR-029) and assembles
// the real modules + HTTP adapter once.
// Without JUFE_TEST_POSTGRES_DSN it does not provision anything and each test
// skips with a visible reason (the PR tier runs without PostgreSQL, 《测试怎么做》).

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"jufe-algo/internal/iam"
	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/oji"
	ojiapp "jufe-algo/internal/oji/app"
	"jufe-algo/internal/org"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/team"
	"jufe-algo/test/testutil"
)

// shared is nil when the L3 database is not configured.
var shared *goldenStack

func TestMain(m *testing.M) {
	if strings.TrimSpace(testutil.PostgresDSN()) == "" {
		// Tests call requireStack and skip individually; no database is created.
		os.Exit(m.Run())
	}
	stack, err := setupSharedStack()
	if err != nil {
		fmt.Fprintf(os.Stderr, "golden: setup failed: %v\n", err)
		os.Exit(1)
	}
	shared = stack
	code := m.Run()
	stack.close()
	os.Exit(code)
}

// setupSharedStack builds the whole golden stack: migrated database, deterministic
// seed, real IAM/ORG/OJD modules and the generated strict-server HTTP surface.
func setupSharedStack() (_ *goldenStack, err error) {
	maintenance := testutil.PostgresDSN()
	name := goldenDBName()
	dsn, err := createGoldenDatabase(maintenance, name)
	if err != nil {
		return nil, err
	}
	cleanup := func() { dropGoldenDatabase(name) }
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	if err := applyMigrations(dsn); err != nil {
		return nil, err
	}

	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		return nil, fmt.Errorf("open db facade: %w", err)
	}
	stack := &goldenStack{
		dbName: name, dsn: dsn, database: database, pool: database.Pool(),
		logger: logger, now: fixedNow,
	}
	if err := seedFixture(ctx, stack.pool); err != nil {
		database.Close()
		return nil, err
	}

	clk := clock.NewFixed(fixedNow)
	iamModule := iam.New(iam.Deps{
		DB: database, Clock: clk, IDs: ids.New(clk), Logger: logger,
	})
	orgModule := org.New(org.Deps{
		Database: database, Clock: clk, Logger: logger,
		IAMReader: iamModule.Reader, UserReader: iamModule.Reader,
		Registrar: iamModule.Registration,
		// ORG's management writes resolve the real session principal; the golden
		// stack pins it to Alice exactly like OJI's session seam below.
		Sessions: goldenSessions{},
	})
	// TEAM's cross-domain reader is the production path for team statistics (W4): the
	// module is built through its public constructor exactly like cmd/server does.
	teamModule := team.New(team.Deps{
		Database: database, Clock: clk, IDs: ids.New(clk), Logger: logger,
		Users: iamModule.Reader,
	})
	// OJD is built before OJI (OJI needs OJD's ingest/purger ports), so the binding
	// read port is late-bound exactly like cmd/server's deferredBoundPlatforms.
	boundPlatforms := &goldenBoundPlatforms{}
	ojdModule := ojdata.New(ojdata.Deps{
		Pool: stack.pool, Clock: clk, IDs: ids.New(clk), TxRunner: database,
		Principal: principalResolver, Logger: logger,
		ClassMembers:   orgClassSource{reader: orgModule.Reader},
		Teams:          teamSource{reader: teamModule.Reader},
		UserReader:     iamModule.Reader,
		OrgReader:      orgModule.Reader,
		BoundPlatforms: boundPlatforms,
	})
	// OJI owns GET /api/contests/{id}/matrix (W3c-11). The golden suite pins the
	// session to Alice and uses empty external sources, so the matrix is site-only
	// and deterministic (official_rank_available=false, no network).
	ojiModule := oji.New(oji.Deps{
		DB: database, Sessions: goldenSessions{}, Roles: goldenRoles{reader: iamModule.Reader},
		Logger: logger, Clock: clk, Purger: ojdModule.Purger,
		ContestAggregates: ojdModule.ContestAggregates,
		MatrixSources:     map[string]ojiapp.MatrixSource{},
		RankSources:       map[string]ojiapp.RankSource{},
	})
	// /statistics/platforms decides bound from OJI's binding relation; bind the port
	// only after OJI exists so the fixture state (not the wiring) drives the answer.
	boundPlatforms.bind(ojiModule.Reader)
	stack.iam, stack.org, stack.ojd, stack.oji = iamModule, orgModule, ojdModule, ojiModule

	// Build the ranking read-model snapshots with the frozen clock so the pages
	// (including generated_at/expires_at) are deterministic.
	if err := ojdModule.Rankings.RefreshAll(ctx); err != nil {
		database.Close()
		return nil, fmt.Errorf("refresh ranking snapshots: %w", err)
	}

	stack.server = httptest.NewServer(stack.newGoldenHTTP())
	return stack, nil
}
