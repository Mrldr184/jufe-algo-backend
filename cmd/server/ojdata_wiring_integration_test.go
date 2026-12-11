//go:build integration

package main

// 组合根接线回归（负责人 2026-12-09 独立 golden 套件发现的两个 P0）：
//
//	① ojdata.Deps.ClassMembers 未传 → GET /api/classes/{id}/statistics 命中 nil 接口，panic；
//	② ojdata.Deps.SignalSink 未传 → 成就 Signals 作业永远 dry-run，ojdata.achievement_unlocks 空表。
//
// 本用例走**真实 newDomains**（真 PostgreSQL）：证明两个端口都已接线、班级端口能回答
// 「不存在」而不是 500，并且成就作业真的把解锁写进 ojdata.achievement_unlocks。
//
// 运行：JUFE_TEST_POSTGRES_DSN=... go test -tags=integration ./cmd/server/ -run DomainsWire

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/session"
	"jufe-algo/test/testutil"
)

// wiringUser is the seeded student the Signals job evaluates.
const wiringUser = "0192f0c4-7a3b-7c4d-8e9f-0000000d0001"

// wiringSeedStudent inserts one eligible student with a single AC CodeForces fact
// (submissions only; the view derives solved): TotalAC=1 unlocks the "first-ac" badge.
func wiringSeedStudent(t *testing.T, database *db.DB) {
	t.Helper()
	ctx := context.Background()
	if _, err := database.Pool().Exec(ctx, `
		INSERT INTO iam.users (id, username, name, role, password_hash)
		VALUES ($1, 'wiring_student', '接线学生', 'STUDENT', 'x')`, uuid.MustParse(wiringUser)); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := database.Pool().Exec(ctx, `
		INSERT INTO ojdata.submissions
			(id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, submitted_at)
		VALUES ($1, $2, 'CODEFORCES', 'wiring-sub-1', '1699-A', 'A. The Third Three Number Problem', 'AC', now())`,
		uuid.New(), uuid.MustParse(wiringUser)); err != nil {
		t.Fatalf("seed solved submission: %v", err)
	}
}

// TestIntegrationDomainsWireClassMembersAndAchievementSink is the wiring regression.
func TestIntegrationDomainsWireClassMembersAndAchievementSink(t *testing.T) {
	_ = testutil.RequirePostgres(t, "组合根 OJD 接线")
	database := ojiTestStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sessions := session.NewManager(session.NewStore(database.Pool()), session.Options{
		CookieName: "jufe_sid", Logger: logger,
	})

	modules := newDomains(database, logger, sessions)
	ojdataModule := modules.ojdata

	// ① 班级成员端口必须非 nil，且对不存在的班级返回 (false, nil) → OJD 映射 404。
	if ojdataModule.ClassMembers == nil {
		t.Fatal("ojdata.Deps.ClassMembers 未接线：GET /api/classes/{id}/statistics 会 nil panic")
	}
	if _, ok, err := ojdataModule.ClassMembers.ClassBrief(ctx, uuid.NewString()); err != nil || ok {
		t.Fatalf("ClassBrief(missing) = ok:%v err:%v, want false/nil（不能把 NotFound 变成 500）", ok, err)
	}
	if members, err := ojdataModule.ClassMembers.ListClassMembers(ctx, uuid.NewString(), "ADMIN"); err != nil {
		t.Fatalf("ListClassMembers: %v", err)
	} else if len(members) != 0 {
		t.Fatalf("ListClassMembers = %v, want empty for a missing class", members)
	}

	// ② 成就写入端口必须非 nil，且 Signals 作业真的落库。
	if ojdataModule.AchievementSink == nil {
		t.Fatal("ojdata.Deps.SignalSink 未接线：成就作业会永远 dry-run")
	}
	wiringSeedStudent(t, database)
	run, err := ojdataModule.Signals.Run(ctx)
	if err != nil {
		t.Fatalf("Signals.Run: %v", err)
	}
	if run.Users != 1 || run.Unlocked == 0 {
		t.Fatalf("Signals run = %+v, want one user with unlocks", run)
	}
	var unlocked int
	if err := database.Pool().QueryRow(ctx, `
		SELECT count(*) FROM ojdata.achievement_unlocks
		WHERE user_id = $1 AND achievement_key = 'first-ac'`,
		uuid.MustParse(wiringUser)).Scan(&unlocked); err != nil {
		t.Fatalf("count unlocks: %v", err)
	}
	if unlocked != 1 {
		t.Fatalf("achievement_unlocks(first-ac) = %d, want 1（成就作业必须落库）", unlocked)
	}
}

// TestIntegrationClassMembersAdapterReadsRealClasses proves the org->ojdata adapter is
// a working implementation, not merely non-nil: a real class row and a real membership
// row come back through OJD's port with the right shape.
func TestIntegrationClassMembersAdapterReadsRealClasses(t *testing.T) {
	_ = testutil.RequirePostgres(t, "组合根 OJD 接线")
	database := ojiTestStack(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sessions := session.NewManager(session.NewStore(database.Pool()), session.Options{
		CookieName: "jufe_sid", Logger: logger,
	})
	modules := newDomains(database, logger, sessions)
	ojdataModule := modules.ojdata

	ctx := context.Background()
	classID := uuid.New()
	memberID := uuid.New()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := database.Pool().Exec(ctx, query, args...); err != nil {
			t.Fatalf("seed (%s): %v", query, err)
		}
	}
	exec(`INSERT INTO org.classes (id, type, name, status) VALUES ($1, 'ADMIN', '软件工程251', 'ACTIVE')`, classID)
	exec(`INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1, $2)`, memberID, classID)

	brief, ok, err := ojdataModule.ClassMembers.ClassBrief(ctx, classID.String())
	if err != nil || !ok {
		t.Fatalf("ClassBrief = ok:%v err:%v, want true/nil", ok, err)
	}
	if brief.ID != classID.String() || brief.Name != "软件工程251" || brief.Type != "ADMIN" {
		t.Fatalf("brief = %+v, want the seeded class projection", brief)
	}
	members, err := ojdataModule.ClassMembers.ListClassMembers(ctx, classID.String(), "ADMIN")
	if err != nil {
		t.Fatalf("ListClassMembers: %v", err)
	}
	if len(members) != 1 || members[0] != memberID.String() {
		t.Fatalf("members = %v, want [%s]", members, memberID)
	}
}
