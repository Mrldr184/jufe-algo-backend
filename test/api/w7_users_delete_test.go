package api_test

// W7-R23（R23）DELETE /api/users/{id} HTTP 级：真实二进制 + 真实 PostgreSQL +
// 真会话/CSRF，覆盖 private.yaml#deleteUser / 08 §2.18：
//   - ADMIN 删普通用户 204（软删 + session_version+1，八域 Purger 在同一事务内）；
//   - 重复删同一账号仍 204，且不再执行 Purger、不再改 deleted_at（只有审计 +1）；
//   - 删自己 403、删其他 ADMIN 403、从未存在的 id 404；
//   - 资源清理只发生一次：首次删除后重新插入的 ORG 成员行在第二次 DELETE 后仍在。
// 未设 JUFE_TEST_POSTGRES_DSN 时 skip（PR 档无库）。

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

// TestDeleteUserHTTPR23 is the end-to-end contract for the admin deletion route.
func TestDeleteUserHTTPR23(t *testing.T) {
	testutil.RequirePostgres(t, "W7-R23 DELETE /api/users/{id}")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)
	ctx := context.Background()
	conn := testutil.Connect(t, dsn)

	var adminID string
	if err := conn.QueryRow(ctx,
		"SELECT id::text FROM iam.users WHERE username = $1", adminUsername).Scan(&adminID); err != nil {
		t.Fatalf("read seeded admin id: %v", err)
	}

	victimID := seedLoginUser(t, dsn, "w7r23_victim", "R23 被删学生", "STUDENT", "ACTIVE", nil, nil)
	otherAdminID := seedLoginUser(t, dsn, "w7r23_admin2", "R23 另一管理员", "ADMIN", "ACTIVE", nil, nil)

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, query, args...); err != nil {
			t.Fatalf("fixture exec: %v (query: %s)", err, query)
		}
	}
	scalar := func(query string, args ...any) int64 {
		t.Helper()
		var count int64
		if err := conn.QueryRow(ctx, query, args...).Scan(&count); err != nil {
			t.Fatalf("fixture query: %v (query: %s)", err, query)
		}
		return count
	}

	// 两个域的可清理行：ORG 成员 + OJD 提交。删号必须在同一事务里清掉它们。
	classID := uuid.NewString()
	exec("INSERT INTO org.classes (id, type, name) VALUES ($1::uuid,'ADMIN','R23 删号行政班')", classID)
	exec("INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1::uuid,$2::uuid)", victimID, classID)
	exec("INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at) VALUES ($1::uuid,$2::uuid,'CODEFORCES','r23-sub-1','1-A','AC',now())", uuid.NewString(), victimID)

	var versionBefore int
	if err := conn.QueryRow(ctx,
		"SELECT session_version FROM iam.users WHERE id = $1::uuid", victimID).Scan(&versionBefore); err != nil {
		t.Fatalf("read session_version: %v", err)
	}

	// ① ADMIN 删除普通用户 → 204，空响应体。
	resp, payload := st.do(t, http.MethodDelete, "/api/users/"+victimID, nil, adminCSRF)
	requireW4Status(t, resp, payload, http.StatusNoContent)
	if len(payload) != 0 {
		t.Errorf("204 body = %q, want empty", payload)
	}

	var firstDeletedAt time.Time
	var versionAfter int
	if err := conn.QueryRow(ctx,
		"SELECT deleted_at, session_version FROM iam.users WHERE id = $1::uuid", victimID).
		Scan(&firstDeletedAt, &versionAfter); err != nil {
		t.Fatalf("read soft-deleted user: %v", err)
	}
	if versionAfter != versionBefore+1 {
		t.Errorf("session_version = %d, want %d (soft delete bumps it)", versionAfter, versionBefore+1)
	}
	if got := scalar("SELECT count(*) FROM org.memberships WHERE user_id = $1::uuid", victimID); got != 0 {
		t.Errorf("ORG memberships = %d after delete, want 0 (Purger 必须清空)", got)
	}
	if got := scalar("SELECT count(*) FROM ojdata.submissions WHERE user_id = $1::uuid", victimID); got != 0 {
		t.Errorf("OJD submissions = %d after delete, want 0 (Purger 必须清空)", got)
	}
	if got := scalar("SELECT count(*) FROM ops.operation_logs WHERE action = 'iam.user.delete' AND target_id = $1", victimID); got != 1 {
		t.Errorf("iam.user.delete audit rows = %d after first delete, want 1", got)
	}

	// 删号后详情按软删语义 404（FindByID 过滤 deleted_at IS NULL）。
	resp, payload = st.do(t, http.MethodGet, "/api/users/"+victimID, nil, "")
	requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")

	// ② 重复删除：仍 204；不重跑 Purger（复删前新插的成员行必须还在），
	//    不重写 deleted_at，只再写一条审计。
	exec("INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1::uuid,$2::uuid)", victimID, classID)
	resp, payload = st.do(t, http.MethodDelete, "/api/users/"+victimID, nil, adminCSRF)
	requireW4Status(t, resp, payload, http.StatusNoContent)

	var secondDeletedAt time.Time
	var versionAfterRepeat int
	if err := conn.QueryRow(ctx,
		"SELECT deleted_at, session_version FROM iam.users WHERE id = $1::uuid", victimID).
		Scan(&secondDeletedAt, &versionAfterRepeat); err != nil {
		t.Fatalf("re-read soft-deleted user: %v", err)
	}
	if !secondDeletedAt.Equal(firstDeletedAt) {
		t.Errorf("deleted_at changed on repeated delete: %v -> %v (软删不得重跑)", firstDeletedAt, secondDeletedAt)
	}
	if versionAfterRepeat != versionAfter {
		t.Errorf("session_version changed on repeated delete: %d -> %d (不得重复 bump)", versionAfter, versionAfterRepeat)
	}
	if got := scalar("SELECT count(*) FROM org.memberships WHERE user_id = $1::uuid", victimID); got != 1 {
		t.Errorf("ORG memberships = %d after repeated delete, want 1 (Purger 只能执行一次)", got)
	}
	if got := scalar("SELECT count(*) FROM ops.operation_logs WHERE action = 'iam.user.delete' AND target_id = $1", victimID); got != 2 {
		t.Errorf("iam.user.delete audit rows = %d after repeated delete, want 2 (每次 204 一条)", got)
	}

	// ③ 删自己 403，账号保持可用。
	resp, payload = st.do(t, http.MethodDelete, "/api/users/"+adminID, nil, adminCSRF)
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	if got := scalar("SELECT count(*) FROM iam.users WHERE id = $1::uuid AND deleted_at IS NULL", adminID); got != 1 {
		t.Errorf("self-delete changed the admin row (rows=%d, want 1)", got)
	}

	// ④ 删其他 ADMIN 403，目标保持未删除。
	resp, payload = st.do(t, http.MethodDelete, "/api/users/"+otherAdminID, nil, adminCSRF)
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	if got := scalar("SELECT count(*) FROM iam.users WHERE id = $1::uuid AND deleted_at IS NULL", otherAdminID); got != 1 {
		t.Errorf("other-ADMIN delete changed the target row (rows=%d, want 1)", got)
	}

	// ⑤ 从未存在的 id → 404（不能被幂等 204 吞掉）。
	resp, payload = st.do(t, http.MethodDelete, "/api/users/"+uuid.NewString(), nil, adminCSRF)
	requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
}
