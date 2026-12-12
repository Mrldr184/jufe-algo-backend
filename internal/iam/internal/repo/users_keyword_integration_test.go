//go:build integration

package repo_test

// t21: the ADMIN user list keyword also matches student_id (08 §2.19).
//
// The contract always said "模糊匹配 username / name / student_id"; the SQL only
// matched the first two, so an admin who only holds a student number got an empty
// page. The SELECT now matches all three columns with the same escaping rule.
// Real PostgreSQL is required — this is SQL behaviour, not a Go rule.
//
// Run: go test -tags=integration ./internal/iam/internal/repo/ -run Integration -v

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/iam/internal/domain"
	"jufe-algo/internal/iam/internal/repo"
	"jufe-algo/test/testutil"
)

// keywordUser is one seeded account of the keyword test ("" = NULL student_id).
type keywordUser struct {
	Username  string
	Name      string
	StudentID string
}

// TestIntegrationListUsersKeywordMatchesStudentID covers the three-column match.
func TestIntegrationListUsersKeywordMatchesStudentID(t *testing.T) {
	_ = testutil.RequirePostgres(t, "IAM admin user list keyword")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool := integrationPool(t, ctx)
	defer pool.Close()

	byStudentID := seedKeywordUser(t, ctx, pool, keywordUser{
		Username: "kw_student_1", Name: "张三", StudentID: "2024000123",
	})
	multiColumn := seedKeywordUser(t, ctx, pool, keywordUser{
		Username: "u2024000999", Name: "测试2024000999", StudentID: "2024000999",
	})
	noStudentID := seedKeywordUser(t, ctx, pool, keywordUser{
		Username: "kw_admin_1", Name: "无学号管理员",
	})
	users := repo.NewUserRepo(pool)

	// 1) A student number finds the account (this used to be an empty page).
	requireOnlyUser(t, listKeyword(t, ctx, users, "2024000123"), byStudentID)

	// 2) A keyword that hits username + name + student_id at once still yields one
	//    row: the three matches are OR branches of a single SELECT, not a join.
	requireOnlyUser(t, listKeyword(t, ctx, users, "2024000999"), multiColumn)

	// 3) The NULL student_id row neither errors the query nor matches a number;
	//    it stays reachable through its own name.
	requireOnlyUser(t, listKeyword(t, ctx, users, "无学号"), noStudentID)
	if rows := listKeyword(t, ctx, users, "2024000123"); len(rows) != 1 {
		t.Fatalf("numeric keyword returned %d rows, want 1 (NULL student_id must not match)", len(rows))
	}

	// 4) A partial number matches both students (contains semantics, not prefix).
	if rows := listKeyword(t, ctx, users, "2024000"); len(rows) != 2 {
		t.Fatalf("partial student number returned %d rows, want 2", len(rows))
	}
}

// seedKeywordUser inserts one ACTIVE student account and returns its id.
func seedKeywordUser(t *testing.T, ctx context.Context, pool *pgxpool.Pool, user keywordUser) string {
	t.Helper()
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatalf("uuid: %v", err)
	}
	var studentID *string
	if user.StudentID != "" {
		studentID = &user.StudentID
	}
	if _, err := pool.Exec(ctx, `INSERT INTO iam.users (id, username, name, role, status, student_id, password_hash)
		VALUES ($1, $2, $3, 'STUDENT', 'ACTIVE', $4, 'integration-hash')`,
		id, user.Username, user.Name, studentID); err != nil {
		t.Fatalf("seed user %s: %v", user.Username, err)
	}
	return id.String()
}

// listKeyword runs one repository page for the given keyword.
func listKeyword(t *testing.T, ctx context.Context, users *repo.UserRepo, keyword string) []domain.User {
	t.Helper()
	rows, err := users.List(ctx, app.ListFilter{Keyword: keyword, Limit: 20})
	if err != nil {
		t.Fatalf("list users (keyword %q): %v", keyword, err)
	}
	return rows
}

// requireOnlyUser asserts the page contains exactly the expected account.
func requireOnlyUser(t *testing.T, rows []domain.User, wantID string) {
	t.Helper()
	if len(rows) != 1 {
		t.Fatalf("keyword page returned %d users (%v), want exactly 1", len(rows), userIDs(rows))
	}
	if rows[0].ID != wantID {
		t.Fatalf("keyword matched user %s, want %s", rows[0].ID, wantID)
	}
}

// userIDs renders the returned ids for failure messages.
func userIDs(rows []domain.User) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.ID)
	}
	return out
}
