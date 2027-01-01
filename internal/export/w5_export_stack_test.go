package export

// Shared wiring for the DSN-gated EXP end-to-end test.
//
// The test builds the real IAM/ORG/OJD/EXP modules against a throwaway database
// (testutil.NewTestDatabase + the baseline migration) and adapts the cross-domain
// readers exactly the way cmd/server will. Only the caller and River seams are
// fakes: no HTTP server and no River client are needed to prove the
// create -> worker -> download chain.

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	exportapp "jufe-algo/internal/export/app"
	"jufe-algo/internal/iam"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/org"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/configreader"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/session"
	"jufe-algo/internal/platform/tx"
	"jufe-algo/test/testutil"
)

// exportStack is the fully wired EXP domain under test.
type exportStack struct {
	module     *Module
	service    *exportapp.Service
	audit      *testutil.RecordingAuditWriter
	enqueue    *fakeEnqueuer
	caller     *fixedCaller
	identities *iamapp.Reader
	pool       *pgxpool.Pool
	dbURL      string
}

// stackUser is one seeded account.
type stackUser struct {
	ID        uuid.UUID
	StudentID string
	Name      string
	Username  string
	Role      string
}

// newExportStack provisions a throwaway database and wires all four modules.
func newExportStack(t *testing.T) *exportStack {
	t.Helper()
	logger := testLogger()
	database, dsn := testutil.NewTestDB(t)
	pool := database.Pool()
	clk := clock.System{}
	idGen := ids.New(clk)
	sessions := session.NewManager(session.NewStore(pool), session.Options{Logger: logger})
	rec := &testutil.RecordingAuditWriter{}

	iamModule := iam.New(iam.Deps{
		DB: database, Sessions: sessions,
		ErrorHandler: nil, RequestErrorHandler: nil,
		IDs: idGen, Clock: clk, Audit: rec,
		Config: fakeConfig{}, Purgers: iamapp.Purgers{}, ExportFiles: nil,
		ClaimRegistrar: nil, Logger: logger,
	})
	orgModule := org.New(org.Deps{
		Database: database, Clock: clk, Audit: rec, Logger: logger,
		IAMReader: iamModule.Reader, UserReader: iamModule.Reader,
		Registrar: iamModule.Registration,
	})
	ojdataModule := ojdata.New(ojdata.Deps{
		Pool: pool, Clock: clk, IDs: idGen, Tx: database,
	})
	enqueuer := &fakeEnqueuer{}
	exportDir := t.TempDir()
	module := New(Deps{
		Database: database, Clock: clk, IDs: idGen, Audit: rec,
		Identities:  testutil.IAMExportSource(iamModule.Reader),
		Org:         testutil.OrgExportSource(orgModule.Reader),
		Submissions: testutil.OJDExportSource(ojdataModule.Export),
		Enqueuer:    enqueuer,
		ExportDir:   exportDir,
		Logger:      logger,
	})
	return &exportStack{module: module, service: module.Service, audit: rec, enqueue: enqueuer,
		caller: &fixedCaller{}, identities: iamModule.Reader, pool: pool, dbURL: dsn}
}

// seedUser inserts one iam.users row.
func (s *exportStack) seedUser(t *testing.T, user stackUser) {
	t.Helper()
	ctx := context.Background()
	_, err := s.pool.Exec(ctx,
		`INSERT INTO iam.users (id, username, name, role, status, student_id, password_hash)
		 VALUES ($1, $2, $3, $4, 'ACTIVE', $5, 'x')`,
		user.ID, user.Username, user.Name, user.Role, user.StudentID)
	if err != nil {
		t.Fatalf("seed user %s: %v", user.Username, err)
	}
}

// seedClass inserts one class and the matching membership column for the given
// users: ADMIN -> admin_class_id, ELECTIVE -> elective_class_id.
func (s *exportStack) seedClass(t *testing.T, classID uuid.UUID, name, classType string, userIDs ...uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	_, err := s.pool.Exec(ctx,
		`INSERT INTO org.classes (id, type, name) VALUES ($1, $2, $3)`, classID, classType, name)
	if err != nil {
		t.Fatalf("seed class: %v", err)
	}
	for _, userID := range userIDs {
		query := `INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1, $2)
			 ON CONFLICT (user_id) DO UPDATE SET admin_class_id = EXCLUDED.admin_class_id`
		if classType == "ELECTIVE" {
			query = `INSERT INTO org.memberships (user_id, elective_class_id) VALUES ($1, $2)
			 ON CONFLICT (user_id) DO UPDATE SET elective_class_id = EXCLUDED.elective_class_id`
		}
		if _, err = s.pool.Exec(ctx, query, userID, classID); err != nil {
			t.Fatalf("seed membership: %v", err)
		}
	}
}

// seedSubmission inserts one real submission row.
func (s *exportStack) seedSubmission(t *testing.T, userID uuid.UUID, platform, key, name, verdict string, at time.Time) {
	t.Helper()
	_, err := s.pool.Exec(context.Background(),
		`INSERT INTO ojdata.submissions
		 (id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, submitted_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		uuid.New(), userID, platform, uuid.NewString(), key, name, verdict, at)
	if err != nil {
		t.Fatalf("seed submission: %v", err)
	}
}

// ── fakes and cross-domain adapters ─────────────────────────────────────

// fixedCaller is the caller the test wants the private handler to see.
type fixedCaller struct {
	mu     sync.Mutex
	userID string
}

func (c *fixedCaller) set(userID uuid.UUID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.userID = userID.String()
}

func (c *fixedCaller) current() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.userID
}

// callerCtx stands in for the platform router's principal stage: the caller chosen
// with caller.set is resolved through IAM's reader (the production PrincipalSource)
// and the principal is placed in the request context the handler reads.
func (s *exportStack) callerCtx(t *testing.T, ctx context.Context) context.Context {
	t.Helper()
	principal, err := s.identities.Principal(ctx, s.caller.current())
	if err != nil {
		t.Fatalf("resolve caller: %v", err)
	}
	return authz.WithPrincipal(ctx, principal)
}

// fakeEnqueuer records InsertTx calls and proves the ambient transaction exists.
type fakeEnqueuer struct {
	mu        sync.Mutex
	calls     int
	missingTx bool
}

func (f *fakeEnqueuer) InsertTx(ctx context.Context, _ uuid.UUID) (int64, error) {
	_, hasTx := tx.FromContext(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if !hasTx {
		f.missingTx = true
	}
	return int64(f.calls), nil
}

func (f *fakeEnqueuer) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls, f.missingTx = 0, false
}

// fakeConfig satisfies IAM's ops.system_configs read port.
type fakeConfig struct{}

func (fakeConfig) Get(context.Context, string) (json.RawMessage, error) {
	return nil, configreader.ErrNotFound
}
