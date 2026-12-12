//go:build integration

package main

// 装配回归锁：GET /api/classes/{id}/statistics 必须通过**真实组合根**返回 200。
//
// WHY（为什么必须走 newDomains）：W3 组合根把 ojdata.Deps.ClassMembers 传成了 nil，
// 该接口在请求期才被调用，于是端点 panic 成 500 —— 适配器本身是平凡的，单元测试
// 看不见「忘了赋值」这种装配错误。只有把 newDomains 真正构造出来打一次请求，才能
// 锁住这条接线（与 cmd/server/router_wiring_test.go 的思路一致：测组合根本身）。
//
// 运行：JUFE_TEST_POSTGRES_DSN=... go test -p 1 -tags=integration ./cmd/server/ -run ClassStatisticsWiring

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2/memstore"
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/session"
	"jufe-algo/test/testutil"
)

// wiringClassName is the class the regression test resolves through ORG's reader.
const wiringClassName = "Wiring Class"

// TestIntegrationClassStatisticsWiringReturns200 drives the production composition.
func TestIntegrationClassStatisticsWiringReturns200(t *testing.T) {
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("db.New: %v", err)
	}
	t.Cleanup(database.Close)

	classID, userID := seedWiringClass(t, ctx, database)
	sessions := session.NewManager(memstore.New(), session.Options{})
	authCtx := loginAs(t, sessions, userID)

	modules := newDomains(database, logger, sessions)
	response, err := modules.ojdata.ClassStats.GetClassStatistics(authCtx,
		privateapi.GetClassStatisticsRequestObject{Id: openapi_types.UUID(classID)})
	if err != nil {
		t.Fatalf("GetClassStatistics: %v (is ojdata.Deps.ClassMembers wired in newOJDModule?)", err)
	}
	ok, isOK := response.(privateapi.GetClassStatistics200JSONResponse)
	if !isOK {
		t.Fatalf("response = %T, want the 200 JSON projection", response)
	}
	if ok.ClassId != openapi_types.UUID(classID) {
		t.Errorf("class_id = %s, want %s", ok.ClassId, classID)
	}
	if ok.ClassName != wiringClassName {
		t.Errorf("class_name = %q, want %q (ORG reader not used?)", ok.ClassName, wiringClassName)
	}
}

// seedWiringClass inserts one class, one member and the matching user row.
func seedWiringClass(t *testing.T, ctx context.Context, database *db.DB) (uuid.UUID, uuid.UUID) {
	t.Helper()
	classID, userID := uuid.New(), uuid.New()
	statements := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO iam.users (id, username, name, role, password_hash)
		 VALUES ($1, 'wiring_class_user', 'Wiring User', 'STUDENT', 'x')`,
			[]any{userID}},
		{`INSERT INTO org.classes (id, type, name) VALUES ($1, 'ADMIN', $2)`,
			[]any{classID, wiringClassName}},
		{`INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1, $2)`,
			[]any{userID, classID}},
	}
	for _, statement := range statements {
		if _, err := database.Pool().Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatalf("seed %q: %v", statement.sql, err)
		}
	}
	return classID, userID
}

// loginAs stamps a session context for userID (Load/Commit without HTTP middleware).
func loginAs(t *testing.T, sessions *session.Manager, userID uuid.UUID) context.Context {
	t.Helper()
	base, err := sessions.Load(context.Background(), "")
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	if _, err := sessions.Login(base, userID.String(), 1, false); err != nil {
		t.Fatalf("login: %v", err)
	}
	token, _, err := sessions.Commit(base)
	if err != nil {
		t.Fatalf("commit session: %v", err)
	}
	authCtx, err := sessions.Load(context.Background(), token)
	if err != nil {
		t.Fatalf("reload session: %v", err)
	}
	return authCtx
}
