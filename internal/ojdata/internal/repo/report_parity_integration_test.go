//go:build integration

package repo_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/internal/repo"
)

func insertReportClass(t *testing.T, pool *pgxpool.Pool, name, typ string) string {
	t.Helper()
	id := uuid.New().String()
	if _, err := pool.Exec(context.Background(), `INSERT INTO org.classes (id, type, name, status) VALUES ($1::uuid, $2, $3, 'ACTIVE')`, id, typ, name); err != nil {
		t.Fatalf("insert report class: %v", err)
	}
	return id
}

func insertReportMembership(t *testing.T, pool *pgxpool.Pool, userID, adminClassID, electiveClassID string) {
	t.Helper()
	var admin, elective any
	if adminClassID != "" {
		admin = adminClassID
	}
	if electiveClassID != "" {
		elective = electiveClassID
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO org.memberships (user_id, admin_class_id, elective_class_id) VALUES ($1::uuid, $2::uuid, $3::uuid)`, userID, admin, elective); err != nil {
		t.Fatalf("insert report membership: %v", err)
	}
}

// TestIntegrationPeriodReportClassTeamParity locks the report aggregation to the
// owner's RankClass/RankTeam membership predicates on real PG fixtures.
func TestIntegrationPeriodReportClassTeamParity(t *testing.T) {
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	_, store, pool := newStack(t, now)
	ctx := context.Background()
	reportRepo := repo.NewReportRepo(pool)
	alice, bob, carol := newUser(t, pool), newUser(t, pool), newUser(t, pool)
	teacher := insertRtbTeacher(t, pool)
	adminClass := insertReportClass(t, pool, "报告对账班", "ADMIN")
	elective := insertReportClass(t, pool, "报告选修班", "ELECTIVE")
	insertReportMembership(t, pool, alice, adminClass, elective)
	insertReportMembership(t, pool, bob, adminClass, "")
	insertReportMembership(t, pool, teacher, adminClass, "")
	teamID := insertRtbTeam(t, pool, "报告对账队", alice)
	insertRtbMember(t, pool, teamID, alice, true)
	insertRtbMember(t, pool, teamID, bob, false)
	insertRtbMember(t, pool, teamID, teacher, false)
	insertRtbSubmission(t, pool, alice, "report-parity-a", "report-parity-key", now.Add(-2*time.Hour))
	insertRtbSubmission(t, pool, bob, "report-parity-b", "report-parity-key-b", now.Add(-time.Hour))
	from, to := now.Add(-7*24*time.Hour), now.Add(time.Hour)
	classes, err := reportRepo.ReportClasses(ctx, from, to)
	if err != nil {
		t.Fatalf("ReportClasses: %v", err)
	}
	if len(classes) != 2 {
		t.Fatalf("classes=%d, want 2: %+v", len(classes), classes)
	}
	ranked := map[string]int{"报告对账班": 2, "报告选修班": 1}
	for _, class := range classes {
		id := adminClass
		if class.Name == "报告选修班" {
			id = elective
		}
		rows, err := store.RankClass(ctx, id, "CAREER", from, now)
		if err != nil {
			t.Fatalf("RankClass(%s): %v", class.Name, err)
		}
		if int(class.Members) != len(rows) || int(class.Members) != ranked[class.Name] {
			t.Fatalf("%s report members=%d RankClass=%d want=%d", class.Name, class.Members, len(rows), ranked[class.Name])
		}
		if int(class.ActiveMembers) != len(rows) {
			t.Fatalf("%s active members=%d, want %d", class.Name, class.ActiveMembers, len(rows))
		}
	}
	teams, err := reportRepo.ReportTeams(ctx, from, to)
	if err != nil {
		t.Fatalf("ReportTeams: %v", err)
	}
	if len(teams) != 1 {
		t.Fatalf("teams=%+v", teams)
	}
	rows, err := store.RankTeam(ctx, teamID, "CAREER", from, now)
	if err != nil {
		t.Fatalf("RankTeam: %v", err)
	}
	if int(teams[0].Members) != len(rows) || teams[0].Members != 2 {
		t.Fatalf("team report members=%d RankTeam=%d want 2", teams[0].Members, len(rows))
	}
	if int(teams[0].ActiveMembers) != len(rows) {
		t.Fatalf("team active members=%d, want %d", teams[0].ActiveMembers, len(rows))
	}
	_ = carol
}
