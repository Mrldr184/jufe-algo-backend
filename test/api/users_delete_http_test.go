package api_test

// DELETE /api/users/{id} HTTP 级：真实二进制 + 真实 PostgreSQL +
// 真会话/CSRF，覆盖 private.yaml#deleteUser / 《用户与登录》：
//   - ADMIN 删普通用户 204（软删 + 八域 Purger 在同一事务内，旧会话失效）；
//   - 重复删同一账号仍 204，且不再执行 Purger（只有审计 +1）；
//   - 删自己 403、删其他 ADMIN 403、从未存在的 id 404；
//   - 资源清理只发生一次：首次删除后重新插入的 ORG 成员行在第二次 DELETE 后仍在。
// 未设 JUFE_TEST_POSTGRES_DSN 时 skip（PR 档无库）。

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

// TestDeleteUserHTTP is the end-to-end contract for the admin deletion route.
func TestDeleteUserHTTP(t *testing.T) {
	testutil.RequirePostgres(t, "DELETE /api/users/{id}")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)
	ctx := context.Background()
	conn := testutil.Connect(t, dsn)

	var adminID string
	if err := conn.QueryRow(ctx,
		"SELECT id::text FROM iam.users WHERE username = $1", adminUsername).Scan(&adminID); err != nil {
		t.Fatalf("read seeded admin id: %v", err)
	}

	victimID := seedLoginUser(t, dsn, "delete_victim", "待删学生", "STUDENT", "ACTIVE", nil)
	otherAdminID := seedLoginUser(t, dsn, "delete_other_admin", "另一管理员", "ADMIN", "ACTIVE", nil)

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, query, args...); err != nil {
			t.Fatalf("fixture exec: %v (query: %s)", err, query)
		}
	}
	scalar := func(query string, args ...any) int {
		t.Helper()
		var count int
		if err := conn.QueryRow(ctx, query, args...).Scan(&count); err != nil {
			t.Fatalf("fixture query: %v (query: %s)", err, query)
		}
		return count
	}

	// 两个域的可清理行：ORG 成员 + OJD 提交。删号必须在同一事务里清掉它们。
	classID := uuid.NewString()
	exec("INSERT INTO org.classes (id, type, name) VALUES ($1::uuid,'ADMIN','删号行政班')", classID)
	exec("INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1::uuid,$2::uuid)", victimID, classID)
	exec("INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at) VALUES ($1::uuid,$2::uuid,'CODEFORCES','r23-sub-1','1-A','AC',now())", uuid.NewString(), victimID)

	// ① ADMIN 删除普通用户 → 204，空响应体；Purger 清空两域数据，审计一条。
	_, payload := st.call(t, http.MethodDelete, "/api/users/"+victimID, nil, adminCSRF, http.StatusNoContent, "")
	requireCount(t, "204 body length", len(payload), 0)
	requireCount(t, "ORG memberships after delete", scalar("SELECT count(*) FROM org.memberships WHERE user_id = $1::uuid", victimID), 0)
	requireCount(t, "OJD submissions after delete", scalar("SELECT count(*) FROM ojdata.submissions WHERE user_id = $1::uuid", victimID), 0)
	requireCount(t, "iam.user.delete audit rows", scalar("SELECT count(*) FROM ops.operation_logs WHERE action = 'iam.user.delete' AND target_id = $1", victimID), 1)

	// 删号后详情按软删语义 404。
	st.call(t, http.MethodGet, "/api/users/"+victimID, nil, "", http.StatusNotFound, "NOT_FOUND")

	// ② 重复删除：仍 204；不重跑 Purger（复删前新插的成员行必须还在），只再写一条审计。
	exec("INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1::uuid,$2::uuid)", victimID, classID)
	st.call(t, http.MethodDelete, "/api/users/"+victimID, nil, adminCSRF, http.StatusNoContent, "")
	requireCount(t, "ORG memberships after repeated delete", scalar("SELECT count(*) FROM org.memberships WHERE user_id = $1::uuid", victimID), 1)
	requireCount(t, "iam.user.delete audit rows after repeat", scalar("SELECT count(*) FROM ops.operation_logs WHERE action = 'iam.user.delete' AND target_id = $1", victimID), 2)
	st.call(t, http.MethodGet, "/api/users/"+victimID, nil, "", http.StatusNotFound, "NOT_FOUND")

	// ③ 删自己 403，账号保持可用。
	st.call(t, http.MethodDelete, "/api/users/"+adminID, nil, adminCSRF, http.StatusForbidden, "PERMISSION_DENIED")
	requireCount(t, "admin row still active", scalar("SELECT count(*) FROM iam.users WHERE id = $1::uuid AND deleted_at IS NULL", adminID), 1)

	// ④ 删其他 ADMIN 403，目标保持未删除。
	st.call(t, http.MethodDelete, "/api/users/"+otherAdminID, nil, adminCSRF, http.StatusForbidden, "PERMISSION_DENIED")
	requireCount(t, "other admin still active", scalar("SELECT count(*) FROM iam.users WHERE id = $1::uuid AND deleted_at IS NULL", otherAdminID), 1)

	// ⑤ 从未存在的 id → 404（不能被幂等 204 吞掉）。
	st.call(t, http.MethodDelete, "/api/users/"+uuid.NewString(), nil, adminCSRF, http.StatusNotFound, "NOT_FOUND")
}
