package db_test

// W7-02 补测（矩阵 G-31/G-32/G-39）：07 §3 中此前未直撞的 CHECK / 部分唯一索引 /
// ON DELETE CASCADE，全部在真实 PostgreSQL 上直接撞约束（不看 repo 层）。
// 断言落到具体约束名（pgconn.PgError.ConstraintName），避免「任意报错都算红」的软断言。

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/test/testutil"
)

// execViolates asserts the statement fails on the named constraint (CHECK or UNIQUE).
func execViolates(t *testing.T, conn *pgx.Conn, constraint, sql string, args ...any) {
	t.Helper()
	_, err := conn.Exec(context.Background(), sql, args...)
	if err == nil {
		t.Fatalf("expected constraint %q to reject %q, but it succeeded", constraint, sql)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("expected a PostgreSQL constraint error for %q, got %v", sql, err)
	}
	if pgErr.ConstraintName != constraint {
		t.Fatalf("constraint for %q = %q, want %q (err=%v)", sql, pgErr.ConstraintName, constraint, err)
	}
}

// TestW7ConversationPairAndRankingChecksG31 covers 07 §3.9/§3.6 CHECK constraints:
// conversations.user_a_id < user_b_id, ranking_snapshots GLOBAL ⇒ scope_id NULL.
func TestW7ConversationPairAndRankingChecksG31(t *testing.T) {
	testutil.RequirePostgres(t, "DB 约束")
	conn := newSchemaDB(t)

	low := "00000000-0000-7000-8000-000000000001"
	high := "00000000-0000-7000-8000-000000000002"
	execOK(t, conn, `INSERT INTO content.conversations (id, user_a_id, user_b_id)
		VALUES (gen_random_uuid(), $1, $2)`, low, high)
	execViolates(t, conn, "ck_conversations_user_order",
		`INSERT INTO content.conversations (id, user_a_id, user_b_id)
		VALUES (gen_random_uuid(), $1, $2)`, high, low)
	execViolates(t, conn, "uq_conversations_pair",
		`INSERT INTO content.conversations (id, user_a_id, user_b_id)
		VALUES (gen_random_uuid(), $1, $2)`, low, high)

	scopeID := "00000000-0000-7000-8000-0000000000aa"
	// GLOBAL 带 scope_id → CHECK 违约；CLASS 不带 scope_id → 违约。
	execViolates(t, conn, "ck_ranking_snapshots_scope_id",
		`INSERT INTO ojdata.ranking_snapshots (id, scope_type, scope_id, period, expires_at)
		VALUES (gen_random_uuid(), 'GLOBAL', $1, 'CAREER', now())`, scopeID)
	execViolates(t, conn, "ck_ranking_snapshots_scope_id",
		`INSERT INTO ojdata.ranking_snapshots (id, scope_type, scope_id, period, expires_at)
		VALUES (gen_random_uuid(), 'CLASS', NULL, 'CAREER', now())`)
	// 合法：GLOBAL 无 scope_id、CLASS 有 scope_id。
	execOK(t, conn, `INSERT INTO ojdata.ranking_snapshots (id, scope_type, scope_id, period, expires_at)
		VALUES (gen_random_uuid(), 'GLOBAL', NULL, 'CAREER', now())`)
	execOK(t, conn, `INSERT INTO ojdata.ranking_snapshots (id, scope_type, scope_id, period, expires_at)
		VALUES (gen_random_uuid(), 'CLASS', $1, 'WEEK', now())`, scopeID)
}

// TestW7TaskItemShapeG31 covers task.task_items 三类形态互斥（07 §3.7）：
// PROBLEM 不能带 target_count；COUNT 必须 target_count>0；MANUAL 必须有标题。
func TestW7TaskItemShapeG31(t *testing.T) {
	testutil.RequirePostgres(t, "DB 约束")
	conn := newSchemaDB(t)
	var taskID string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO task.tasks (id, title, creator_id, creator_role, start_at, due_at, status)
		VALUES (gen_random_uuid(), '约束任务', gen_random_uuid(), 'ADMIN', now(), now() + interval '1 day', 'ACTIVE')
		RETURNING id::text`).Scan(&taskID); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	// 正例：三种形态各一条合法行。
	execOK(t, conn, `INSERT INTO task.task_items (id, task_id, type, platform, problem_key)
		VALUES (gen_random_uuid(), $1, 'PROBLEM', 'CODEFORCES', '1A')`, taskID)
	execOK(t, conn, `INSERT INTO task.task_items (id, task_id, type, target_count)
		VALUES (gen_random_uuid(), $1, 'COUNT', 5)`, taskID)
	execOK(t, conn, `INSERT INTO task.task_items (id, task_id, type, manual_title)
		VALUES (gen_random_uuid(), $1, 'MANUAL', '手动作业')`, taskID)
	// 反例：PROBLEM 同时给 target_count、COUNT 缺 target_count/给 0、MANUAL 缺标题。
	execViolates(t, conn, "ck_task_items_shape",
		`INSERT INTO task.task_items (id, task_id, type, platform, problem_key, target_count)
		VALUES (gen_random_uuid(), $1, 'PROBLEM', 'CODEFORCES', '1B', 3)`, taskID)
	execViolates(t, conn, "ck_task_items_shape",
		`INSERT INTO task.task_items (id, task_id, type) VALUES (gen_random_uuid(), $1, 'COUNT')`, taskID)
	execViolates(t, conn, "ck_task_items_shape",
		`INSERT INTO task.task_items (id, task_id, type, target_count)
		VALUES (gen_random_uuid(), $1, 'COUNT', 0)`, taskID)
	execViolates(t, conn, "ck_task_items_shape",
		`INSERT INTO task.task_items (id, task_id, type) VALUES (gen_random_uuid(), $1, 'MANUAL')`, taskID)
	execViolates(t, conn, "ck_task_items_shape",
		`INSERT INTO task.task_items (id, task_id, type, manual_title)
		VALUES (gen_random_uuid(), $1, 'MANUAL', '')`, taskID)
}

// TestW7CultureCountersNonNegativeG31 covers 07 §3.8: view/like/favorite counters >= 0.
func TestW7CultureCountersNonNegativeG31(t *testing.T) {
	testutil.RequirePostgres(t, "DB 约束")
	conn := newSchemaDB(t)
	var articleID string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO culture.articles (id, category, status, title, author_id)
		VALUES (gen_random_uuid(), 'NOTE', 'DRAFT', '计数约束', gen_random_uuid())
		RETURNING id::text`).Scan(&articleID); err != nil {
		t.Fatalf("insert article: %v", err)
	}
	execViolates(t, conn, "ck_articles_view_count",
		`UPDATE culture.articles SET view_count = -1 WHERE id = $1`, articleID)
	execViolates(t, conn, "ck_articles_like_count",
		`UPDATE culture.articles SET like_count = -1 WHERE id = $1`, articleID)
	execViolates(t, conn, "ck_articles_favorite_count",
		`UPDATE culture.articles SET favorite_count = -1 WHERE id = $1`, articleID)
	// 正例：计数为 0 可写。
	execOK(t, conn, `UPDATE culture.articles SET view_count = 0, like_count = 0, favorite_count = 0 WHERE id = $1`, articleID)
}

// TestW7PartialUniqueIndexesG32 covers 07 §3 的四条部分唯一索引：
// classes ACTIVE 同名、teams ACTIVE 同名、team_applications PENDING 唯一、
// sync_jobs 活跃唯一、roster_batches 活跃 (kind,sha) 唯一、plugin_authorizations 三哈希唯一。
func TestW7PartialUniqueIndexesG32(t *testing.T) {
	testutil.RequirePostgres(t, "DB 约束")
	conn := newSchemaDB(t)

	// classes：同类型 + lower(name) 仅 ACTIVE 唯一；ARCHIVED 可同名。
	execOK(t, conn, `INSERT INTO org.classes (id, type, name, status) VALUES (gen_random_uuid(), 'ADMIN', 'SE 2301', 'ACTIVE')`)
	execViolates(t, conn, "uq_classes_type_name_active",
		`INSERT INTO org.classes (id, type, name, status) VALUES (gen_random_uuid(), 'ADMIN', 'se 2301', 'ACTIVE')`)
	execOK(t, conn, `INSERT INTO org.classes (id, type, name, status) VALUES (gen_random_uuid(), 'ADMIN', 'SE 2301', 'ARCHIVED')`)

	// teams：ACTIVE 同名（忽略大小写）唯一；DISBANDED 可同名。
	var teamID string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO team.teams (id, name, leader_id, status) VALUES (gen_random_uuid(), 'Alpha', gen_random_uuid(), 'ACTIVE')
		RETURNING id::text`).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	execViolates(t, conn, "uq_teams_name_lower_active",
		`INSERT INTO team.teams (id, name, leader_id, status) VALUES (gen_random_uuid(), 'alpha', gen_random_uuid(), 'ACTIVE')`)
	execOK(t, conn, `INSERT INTO team.teams (id, name, leader_id, status) VALUES (gen_random_uuid(), 'alpha', gen_random_uuid(), 'DISBANDED')`)

	// team_applications：同队同人仅一条 PENDING。
	applicant := "00000000-0000-7000-8000-0000000000b1"
	execOK(t, conn, `INSERT INTO team.team_applications (id, team_id, user_id, status)
		VALUES (gen_random_uuid(), $1, $2, 'PENDING')`, teamID, applicant)
	execViolates(t, conn, "uq_team_applications_pending",
		`INSERT INTO team.team_applications (id, team_id, user_id, status)
		VALUES (gen_random_uuid(), $1, $2, 'PENDING')`, teamID, applicant)
	execOK(t, conn, `INSERT INTO team.team_applications (id, team_id, user_id, status)
		VALUES (gen_random_uuid(), $1, $2, 'REJECTED')`, teamID, applicant)

	// sync_jobs：同 user/platform(COALESCE NULL='')/kind 仅一条 QUEUED/RUNNING。
	user := "00000000-0000-7000-8000-0000000000c1"
	execOK(t, conn, `INSERT INTO oj.sync_jobs (id, user_id, platform, kind, status)
		VALUES (gen_random_uuid(), $1, 'CODEFORCES', 'MANUAL', 'QUEUED')`, user)
	execViolates(t, conn, "uq_sync_jobs_active",
		`INSERT INTO oj.sync_jobs (id, user_id, platform, kind, status)
		VALUES (gen_random_uuid(), $1, 'CODEFORCES', 'MANUAL', 'RUNNING')`, user)
	execOK(t, conn, `INSERT INTO oj.sync_jobs (id, user_id, platform, kind, status)
		VALUES (gen_random_uuid(), $1, 'CODEFORCES', 'MANUAL', 'SUCCEEDED')`, user)
	execOK(t, conn, `INSERT INTO oj.sync_jobs (id, user_id, platform, kind, status)
		VALUES (gen_random_uuid(), $1, NULL, 'CRON', 'QUEUED')`, user)
	execViolates(t, conn, "uq_sync_jobs_active",
		`INSERT INTO oj.sync_jobs (id, user_id, platform, kind, status)
		VALUES (gen_random_uuid(), $1, NULL, 'CRON', 'RUNNING')`, user)

	// roster_batches：同 kind+sha256 仅 PREVIEWED/COMMITTED 唯一，FAILED 释放。
	adminID := "00000000-0000-7000-8000-0000000000d1"
	execOK(t, conn, `INSERT INTO org.roster_batches (id, kind, file_name, file_size_bytes, file_sha256, status, uploaded_by)
		VALUES (gen_random_uuid(), 'ADMIN', 'a.csv', 10, 'sha-w7t2', 'PREVIEWED', $1)`, adminID)
	execViolates(t, conn, "uq_roster_batches_kind_sha",
		`INSERT INTO org.roster_batches (id, kind, file_name, file_size_bytes, file_sha256, status, uploaded_by)
		VALUES (gen_random_uuid(), 'ADMIN', 'b.csv', 10, 'sha-w7t2', 'COMMITTED', $1)`, adminID)
	execOK(t, conn, `INSERT INTO org.roster_batches (id, kind, file_name, file_size_bytes, file_sha256, status, uploaded_by)
		VALUES (gen_random_uuid(), 'ADMIN', 'c.csv', 10, 'sha-w7t2', 'FAILED', $1)`, adminID)

	// plugin_authorizations：token_hash/code_hash/claim_code_hash 非 NULL 唯一，多个 NULL 允许。
	execOK(t, conn, `INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, token_hash)
		VALUES (gen_random_uuid(), $1, 'LUOGU', 'ACTIVE', 'tok-1')`, user)
	execViolates(t, conn, "uq_plugin_authorizations_token_hash",
		`INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, token_hash)
		VALUES (gen_random_uuid(), $1, 'LUOGU', 'ACTIVE', 'tok-1')`, user)
	execOK(t, conn, `INSERT INTO oj.plugin_authorizations (id, user_id, platform, status)
		VALUES (gen_random_uuid(), $1, 'LUOGU', 'ACTIVE')`, user)
	execOK(t, conn, `INSERT INTO oj.plugin_authorizations (id, user_id, platform, status)
		VALUES (gen_random_uuid(), $1, 'QOJ', 'PENDING')`, user)
	execOK(t, conn, `INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, code_hash)
		VALUES (gen_random_uuid(), $1, 'LUOGU', 'PENDING', 'code-1')`, user)
	execViolates(t, conn, "uq_plugin_authorizations_code_hash",
		`INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, code_hash)
		VALUES (gen_random_uuid(), $1, 'LUOGU', 'PENDING', 'code-1')`, user)
}

// TestW7UsersEmailUniqueG32 covers 07 §3.2 uq_users_email_lower:
// lower(email) 仅对「非 NULL 且未软删」的行唯一；NULL 可重复，软删释放。
func TestW7UsersEmailUniqueG32(t *testing.T) {
	testutil.RequirePostgres(t, "DB 约束")
	conn := newSchemaDB(t)

	execOK(t, conn, `INSERT INTO iam.users (id, username, name, role, email, password_hash)
		VALUES (gen_random_uuid(), 'email_u1', 'A', 'STUDENT', 'Alice@Example.com', 'x')`)
	// 反例：大小写不同的同一邮箱（lower(email) 撞唯一索引）。
	execViolates(t, conn, "uq_users_email_lower",
		`INSERT INTO iam.users (id, username, name, role, email, password_hash)
		VALUES (gen_random_uuid(), 'email_u2', 'B', 'STUDENT', 'alice@example.com', 'x')`)
	// 边界：email 为 NULL 的多行允许（部分唯一索引 NULL 不参与）。
	execOK(t, conn, `INSERT INTO iam.users (id, username, name, role, password_hash)
		VALUES (gen_random_uuid(), 'email_u3', 'C', 'STUDENT', 'x')`)
	execOK(t, conn, `INSERT INTO iam.users (id, username, name, role, password_hash)
		VALUES (gen_random_uuid(), 'email_u4', 'D', 'STUDENT', 'x')`)
	// 正例：软删后同一邮箱释放（deleted_at IS NULL 谓词）。
	execOK(t, conn, `UPDATE iam.users SET deleted_at = now() WHERE lower(email) = 'alice@example.com'`)
	execOK(t, conn, `INSERT INTO iam.users (id, username, name, role, email, password_hash)
		VALUES (gen_random_uuid(), 'email_u5', 'E', 'STUDENT', 'ALICE@example.com', 'x')`)
	// 软删行仍在库里（不是物理删除），只是不参与唯一性。
	var rows int
	if err := conn.QueryRow(context.Background(),
		`SELECT count(*) FROM iam.users WHERE lower(email) = 'alice@example.com'`).Scan(&rows); err != nil {
		t.Fatalf("count email rows: %v", err)
	}
	if rows != 2 {
		t.Fatalf("lower(email) rows = %d, want 2 (one soft-deleted + one live)", rows)
	}
	// 再次撞唯一：两个活跃同邮箱（大小写不同）必须被拒绝。
	execViolates(t, conn, "uq_users_email_lower",
		`INSERT INTO iam.users (id, username, name, role, email, password_hash)
		VALUES (gen_random_uuid(), 'email_u6', 'F', 'STUDENT', 'alice@EXAMPLE.com', 'x')`)
}

// TestW7ContentCascadesG39 covers 07 §3.9 ON DELETE CASCADE：删除会话/群发后
// messages / broadcast_deliveries 子行级联删除（直撞 DB，不经过 API）。
func TestW7ContentCascadesG39(t *testing.T) {
	testutil.RequirePostgres(t, "DB 约束")
	conn := newSchemaDB(t)
	ctx := context.Background()

	userA := "00000000-0000-7000-8000-0000000000e1"
	userB := "00000000-0000-7000-8000-0000000000e2"
	var conversationID string
	if err := conn.QueryRow(ctx, `INSERT INTO content.conversations (id, user_a_id, user_b_id)
		VALUES (gen_random_uuid(), $1, $2) RETURNING id::text`, userA, userB).Scan(&conversationID); err != nil {
		t.Fatalf("insert conversation: %v", err)
	}
	execOK(t, conn, `INSERT INTO content.messages (id, conversation_id, sender_id, receiver_id, body)
		VALUES (gen_random_uuid(), $1, $2, $3, 'hi')`, conversationID, userA, userB)
	if _, err := conn.Exec(ctx, `DELETE FROM content.conversations WHERE id = $1`, conversationID); err != nil {
		t.Fatalf("delete conversation: %v", err)
	}
	var messages int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM content.messages WHERE conversation_id = $1`, conversationID).Scan(&messages); err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if messages != 0 {
		t.Fatalf("messages after conversation delete = %d, want 0 (ON DELETE CASCADE)", messages)
	}

	var broadcastID string
	if err := conn.QueryRow(ctx, `INSERT INTO content.broadcasts (id, author_id, title, body)
		VALUES (gen_random_uuid(), $1, '标题', '正文') RETURNING id::text`, userA).Scan(&broadcastID); err != nil {
		t.Fatalf("insert broadcast: %v", err)
	}
	execOK(t, conn, `INSERT INTO content.broadcast_deliveries (broadcast_id, user_id)
		VALUES ($1, $2)`, broadcastID, userB)
	if _, err := conn.Exec(ctx, `DELETE FROM content.broadcasts WHERE id = $1`, broadcastID); err != nil {
		t.Fatalf("delete broadcast: %v", err)
	}
	var deliveries int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM content.broadcast_deliveries WHERE broadcast_id = $1`, broadcastID).Scan(&deliveries); err != nil {
		t.Fatalf("count deliveries: %v", err)
	}
	if deliveries != 0 {
		t.Fatalf("deliveries after broadcast delete = %d, want 0 (ON DELETE CASCADE)", deliveries)
	}
}
