//go:build integration

package main

// G-01（P0）：删号 8 域 Purger 编排端到端（08 §2.18 / §6-12）。
//
// 本用例走**真实组合根** newDomains + attachW5Domains（含全部 8 个域 Purger 的真实
// 实现与 IAM DeleteService），连**真实 PostgreSQL**，再由真实路由 + 真实 session
// 中间件验证旧会话 401。契约里没有 DELETE /api/users/{id} operation（08 §4 也没有），
// 所以删除动作在 use case 层触发；这是当前契约下能表达的最强端到端。
//
// 断言：IAM 软删/session_version+1；ORG/TEAM/OJI/OJD/CUL/CNT/EXP/TASK 八域清空；
// 审计保留（历史 actor_name 快照）+ 删号动作落审计；EXP 文件 AfterCommit 异步删除；
// 旧会话 401。

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/config"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/metrics"
	"jufe-algo/internal/platform/session"
	"jufe-algo/test/testutil"
)

// TestIntegrationDeleteChainPurgesEightDomains is the G-01 end-to-end.
func TestIntegrationDeleteChainPurgesEightDomains(t *testing.T) {
	_ = testutil.RequirePostgres(t, "删号 8 域 Purger 编排")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("db.New: %v", err)
	}
	t.Cleanup(database.Close)

	cfg := config.Config{
		DatabaseURL: dsn, AppEnv: "dev", SessionCookieName: "jufe_sid",
		UploadDir: filepath.Join(t.TempDir(), "uploads"),
		ExportDir: filepath.Join(t.TempDir(), "exports"),
	}
	sessions := session.NewManager(session.NewStore(database.Pool()), session.Options{
		CookieName: "jufe_sid", Logger: logger,
	})
	modules := newDomains(database, logger, sessions)
	if err := attachW5Domains(cfg, database, logger, sessions, modules); err != nil {
		t.Fatalf("attachW5Domains: %v", err)
	}
	if modules.late.culture == nil || modules.late.content == nil || modules.late.export == nil {
		t.Fatal("W5 deletion hooks are not bound")
	}

	seed := seedDeleteChain(t, database.Pool(), cfg.ExportDir)

	// 旧会话：通过真实 session manager 建会话，再经真实路由访问私有接口。
	sessionToken := loginSession(t, sessions, seed.studentID)
	router := newRouter(ctx, cfg, database, logger, metrics.New(), sessions, modules)
	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)
	if status := getWithSession(t, ts.URL, sessionToken, "/api/users/"+seed.studentID); status != http.StatusOK {
		t.Fatalf("before delete GET /api/users/{self} = %d, want 200 (会话必须可用)", status)
	}

	// 真正触发删号：ADMIN 删除学生。
	if err := modules.iam.Deletion.DeleteUser(ctx, authz.Principal{UserID: seed.adminID, Role: authz.RoleAdmin}, seed.studentID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}

	// ① IAM 软删 + session_version+1。
	var deletedAt *time.Time
	var version int
	if err := database.Pool().QueryRow(ctx,
		"SELECT deleted_at, session_version FROM iam.users WHERE id=$1::uuid", seed.studentID).
		Scan(&deletedAt, &version); err != nil {
		t.Fatalf("read deleted user: %v", err)
	}
	if deletedAt == nil {
		t.Fatal("IAM users.deleted_at is NULL after deletion (08 §2.18-1)")
	}
	if version != 2 {
		t.Fatalf("IAM session_version = %d, want 2 (soft delete must bump it)", version)
	}

	// ② 八个业务域全部清空（OJD 读模型含 achievement_unlocks）。
	checks := []struct {
		name string
		sql  string
		args []any
	}{
		{"ORG memberships", "SELECT count(*) FROM org.memberships WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"TEAM members", "SELECT count(*) FROM team.team_members WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"TEAM applications", "SELECT count(*) FROM team.team_applications WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"OJI accounts", "SELECT count(*) FROM oj.platform_accounts WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"OJI sync states", "SELECT count(*) FROM oj.sync_states WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"OJI sync jobs", "SELECT count(*) FROM oj.sync_jobs WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"OJI authorizations", "SELECT count(*) FROM oj.plugin_authorizations WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"OJI plugin sessions", "SELECT count(*) FROM oj.plugin_sync_sessions WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"OJI plugin runs", "SELECT count(*) FROM oj.plugin_sync_runs WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"OJI plugin pages", "SELECT count(*) FROM oj.plugin_sync_pages WHERE run_id=$1::uuid", []any{seed.runID}},
		{"OJD submissions", "SELECT count(*) FROM ojdata.submissions WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"OJD solved", "SELECT count(*) FROM ojdata.solved_problems WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"OJD platform stats", "SELECT count(*) FROM ojdata.platform_stats WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"OJD daily stats", "SELECT count(*) FROM ojdata.platform_daily_stats WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"OJD participations", "SELECT count(*) FROM ojdata.contest_participations WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"OJD achievements", "SELECT count(*) FROM ojdata.achievement_unlocks WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"CUL likes", "SELECT count(*) FROM culture.likes WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"CUL favorites", "SELECT count(*) FROM culture.favorites WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"CNT conversations", "SELECT count(*) FROM content.conversations WHERE user_a_id=$1::uuid OR user_b_id=$1::uuid", []any{seed.studentID}},
		{"CNT messages", "SELECT count(*) FROM content.messages WHERE sender_id=$1::uuid OR receiver_id=$1::uuid", []any{seed.studentID}},
		{"CNT broadcast deliveries", "SELECT count(*) FROM content.broadcast_deliveries WHERE user_id=$1::uuid", []any{seed.studentID}},
		{"EXP jobs", "SELECT count(*) FROM export.export_jobs WHERE requester_id=$1::uuid", []any{seed.studentID}},
		{"TASK checks", "SELECT count(*) FROM task.task_checks WHERE user_id=$1::uuid", []any{seed.studentID}},
	}
	for _, check := range checks {
		var count int
		if err := database.Pool().QueryRow(ctx, check.sql, check.args...).Scan(&count); err != nil {
			t.Fatalf("%s count: %v", check.name, err)
		}
		if count != 0 {
			t.Errorf("%s = %d rows after delete, want 0 (08 §2.18)", check.name, count)
		}
	}

	// ③ 保留语义：team 解散、文章/公告/广播/任务保留且 author_name 快照不变。
	var teamStatus string
	if err := database.Pool().QueryRow(ctx, "SELECT status FROM team.teams WHERE id=$1::uuid", seed.teamID).Scan(&teamStatus); err != nil {
		t.Fatalf("read team: %v", err)
	}
	if teamStatus != "DISBANDED" {
		t.Errorf("led team status = %q, want DISBANDED", teamStatus)
	}
	var articleAuthor string
	if err := database.Pool().QueryRow(ctx, "SELECT author_name FROM culture.articles WHERE id=$1::uuid", seed.articleByStudent).Scan(&articleAuthor); err != nil {
		t.Errorf("article authored by the deleted user must be retained: %v", err)
	} else if articleAuthor != "学生甲" {
		t.Errorf("article author_name = %q, want snapshot 学生甲", articleAuthor)
	}
	var broadcastCount, taskCount int
	_ = database.Pool().QueryRow(ctx, "SELECT count(*) FROM content.broadcasts WHERE id=$1::uuid", seed.broadcastID).Scan(&broadcastCount)
	_ = database.Pool().QueryRow(ctx, "SELECT count(*) FROM task.tasks WHERE id=$1::uuid", seed.taskID).Scan(&taskCount)
	if broadcastCount != 1 || taskCount != 1 {
		t.Errorf("broadcast/task must be retained: broadcast=%d task=%d", broadcastCount, taskCount)
	}

	// ④ 审计保留：删号前写入的历史行 actor_name 快照不变；删号动作本身落一行。
	var historicalName string
	if err := database.Pool().QueryRow(ctx,
		"SELECT actor_name FROM ops.operation_logs WHERE id=$1::uuid", seed.auditID).Scan(&historicalName); err != nil {
		t.Fatalf("historical audit row must be retained: %v", err)
	}
	if historicalName != "历史管理员" {
		t.Errorf("historical actor_name = %q, want 历史管理员 snapshot", historicalName)
	}
	var deleteAudits int
	if err := database.Pool().QueryRow(ctx,
		"SELECT count(*) FROM ops.operation_logs WHERE action='iam.user.delete' AND target_id=$1", seed.studentID).
		Scan(&deleteAudits); err != nil {
		t.Fatalf("count delete audit: %v", err)
	}
	if deleteAudits != 1 {
		t.Errorf("iam.user.delete audit rows = %d, want 1 (审计保留)", deleteAudits)
	}

	// ⑤ EXP 文件 AfterCommit 异步删除。
	waitForPathGone(t, filepath.Join(cfg.ExportDir, seed.studentID), 5*time.Second)

	// ⑥ 旧会话 401（session_version+1 生效，08 §2.18-3）。
	if status := getWithSession(t, ts.URL, sessionToken, "/api/users/"+seed.studentID); status != http.StatusUnauthorized {
		t.Fatalf("after delete old session GET /api/users/{id} = %d, want 401 (旧会话必须失效)", status)
	}
}

// deleteChainSeed holds the ids the assertions need.
type deleteChainSeed struct {
	adminID, studentID, otherID string
	classID, electiveID         string
	teamID, applicationID       string
	accountID, authorizationID  string
	runID, contestID            string
	articleByStudent, articleID string
	broadcastID                 string
	taskID, itemID              string
	auditID, exportJobID        string
}

// seedDeleteChain inserts one user's data in all eight domains plus retention rows.
func seedDeleteChain(t *testing.T, pool *pgxpool.Pool, exportDir string) deleteChainSeed {
	t.Helper()
	s := deleteChainSeed{
		adminID: uuid.NewString(), studentID: uuid.NewString(), otherID: uuid.NewString(),
		classID: uuid.NewString(), electiveID: uuid.NewString(),
		teamID: uuid.NewString(), applicationID: uuid.NewString(),
		accountID: uuid.NewString(), authorizationID: uuid.NewString(),
		runID: uuid.NewString(), contestID: uuid.NewString(),
		articleByStudent: uuid.NewString(), articleID: uuid.NewString(),
		broadcastID: uuid.NewString(),
		taskID:      uuid.NewString(), itemID: uuid.NewString(),
		auditID: uuid.NewString(), exportJobID: uuid.NewString(),
	}
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed %q: %v", sql, err)
		}
	}
	// IAM：学生 session_version=1，删号后必须 +1 到 2。
	exec("INSERT INTO iam.users (id, username, name, role, status, student_id, password_hash, session_version, password_changed_at) VALUES ($1::uuid,'w7_del_admin','删号管理员','ADMIN','ACTIVE',NULL,'x',0,now())", s.adminID)
	exec("INSERT INTO iam.users (id, username, name, role, status, student_id, password_hash, session_version, password_changed_at) VALUES ($1::uuid,'w7_del_student','学生甲','STUDENT','ACTIVE','2202506853','x',1,now())", s.studentID)
	exec("INSERT INTO iam.users (id, username, name, role, status, student_id, password_hash, session_version, password_changed_at) VALUES ($1::uuid,'w7_del_other','学生乙','STUDENT','ACTIVE','2202506854','x',0,now())", s.otherID)
	// ORG：行政班 + 选班，membership 一行两列。
	exec("INSERT INTO org.classes (id, type, name) VALUES ($1::uuid,'ADMIN','W7 删号行政班'), ($2::uuid,'ELECTIVE','W7 删号选班')", s.classID, s.electiveID)
	exec("INSERT INTO org.memberships (user_id, admin_class_id, elective_class_id) VALUES ($1::uuid,$2::uuid,$3::uuid)", s.studentID, s.classID, s.electiveID)
	// TEAM：学生自建并任 LEADER（删号应解散），另有 pending 申请（应删除）。
	exec("INSERT INTO team.teams (id, name, leader_id, status) VALUES ($1::uuid,'W7 删号队',$2::uuid,'ACTIVE')", s.teamID, s.studentID)
	exec("INSERT INTO team.team_members (team_id, user_id, role) VALUES ($1::uuid,$2::uuid,'LEADER')", s.teamID, s.studentID)
	exec("INSERT INTO team.team_applications (id, team_id, user_id, status, reason) VALUES ($1::uuid,$2::uuid,$3::uuid,'PENDING','想加入')", s.applicationID, s.teamID, s.otherID)
	// OJI：绑定 + 同步状态/作业 + 插件授权/会话/运行/回执。
	exec("INSERT INTO oj.platform_accounts (id, user_id, platform, username) VALUES ($1::uuid,$2::uuid,'CODEFORCES','w7_cf_student')", s.accountID, s.studentID)
	exec("INSERT INTO oj.sync_states (user_id, platform, mode, status) VALUES ($1::uuid,'CODEFORCES','SERVER','IDLE')", s.studentID)
	exec("INSERT INTO oj.sync_jobs (id, user_id, platform, kind, status) VALUES ($1::uuid,$2::uuid,'CODEFORCES','MANUAL','QUEUED')", uuid.NewString(), s.studentID)
	exec("INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, token_hash, expires_at) VALUES ($1::uuid,$2::uuid,'LUOGU','ACTIVE','w7-token-hash',now()+interval '90 days')", s.authorizationID, s.studentID)
	exec("INSERT INTO oj.plugin_sync_sessions (id, authorization_id, user_id, platform, request_id_hash, per_page, status, expires_at) VALUES ($1::uuid,$2::uuid,$3::uuid,'LUOGU','w7-req-hash',20,'ACTIVE',now()+interval '30 minutes')", uuid.NewString(), s.authorizationID, s.studentID)
	exec("INSERT INTO oj.plugin_sync_runs (id, authorization_id, user_id, platform, status) VALUES ($1::uuid,$2::uuid,$3::uuid,'LUOGU','RUNNING')", s.runID, s.authorizationID, s.studentID)
	exec("INSERT INTO oj.plugin_sync_pages (run_id, restart, page, digest) VALUES ($1::uuid,0,1,'w7-digest')", s.runID)
	// OJD：提交/过题/平台汇总/日汇总/参赛/成就读模型。
	exec("INSERT INTO ojdata.contests (id, platform, external_contest_id, name, start_at) VALUES ($1::uuid,'CODEFORCES','w7-contest','W7 Contest',now())", s.contestID)
	exec("INSERT INTO ojdata.contest_participations (contest_id, user_id, rank, ac_count, total_count) VALUES ($1::uuid,$2::uuid,1,1,3)", s.contestID, s.studentID)
	exec("INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at) VALUES ($1::uuid,$2::uuid,'CODEFORCES','w7-sub-1','1-A','AC',now())", uuid.NewString(), s.studentID)
	exec("INSERT INTO ojdata.solved_problems (user_id, platform, problem_key, first_ac_at) VALUES ($1::uuid,'CODEFORCES','1-A',now())", s.studentID)
	exec("INSERT INTO ojdata.platform_stats (user_id, platform, total_ac, total_submits, ac_submits) VALUES ($1::uuid,'CODEFORCES',1,1,1)", s.studentID)
	exec("INSERT INTO ojdata.platform_daily_stats (user_id, platform, stat_date, submits) VALUES ($1::uuid,'CODEFORCES',current_date,1)", s.studentID)
	exec("INSERT INTO ojdata.achievement_unlocks (user_id, achievement_key, unlocked_at, progress) VALUES ($1::uuid,'first-ac',now(),1)", s.studentID)
	// CUL：他人文章的点赞/收藏；本人文章保留 + author_name 快照。
	exec("INSERT INTO culture.articles (id, category, status, title, author_id, author_name, published_at) VALUES ($1::uuid,'NOTE','PUBLISHED','保留文章',$2::uuid,'学生乙',now())", s.articleID, s.otherID)
	exec("INSERT INTO culture.articles (id, category, status, title, author_id, author_name, published_at) VALUES ($1::uuid,'NOTE','PUBLISHED','学生甲的文章',$2::uuid,'学生甲',now())", s.articleByStudent, s.studentID)
	exec("INSERT INTO culture.likes (article_id, user_id) VALUES ($1::uuid,$2::uuid)", s.articleID, s.studentID)
	exec("INSERT INTO culture.favorites (article_id, user_id) VALUES ($1::uuid,$2::uuid)", s.articleID, s.studentID)
	// CNT：会话 + 消息 + 群发投递；广播主体保留。
	convID := uuid.NewString()
	low, high := s.studentID, s.otherID
	if low > high {
		low, high = high, low
	}
	exec("INSERT INTO content.conversations (id, user_a_id, user_b_id) VALUES ($1::uuid,$2::uuid,$3::uuid)", convID, low, high)
	exec("INSERT INTO content.messages (id, conversation_id, sender_id, receiver_id, body) VALUES ($1::uuid,$2::uuid,$3::uuid,$4::uuid,'你好')", uuid.NewString(), convID, s.studentID, s.otherID)
	exec("INSERT INTO content.broadcasts (id, author_id, author_name, title, body) VALUES ($1::uuid,$2::uuid,'学生乙','W7 公告','内容')", s.broadcastID, s.otherID)
	exec("INSERT INTO content.broadcast_deliveries (broadcast_id, user_id) VALUES ($1::uuid,$2::uuid)", s.broadcastID, s.studentID)
	// EXP：作业行 + 真实文件（AfterCommit 必须清目录）。
	relPath := filepath.ToSlash(filepath.Join(s.studentID, s.exportJobID, "history.csv"))
	exec("INSERT INTO export.export_jobs (id, requester_id, target_type, format, package_format, status, file_path, finished_at, expires_at) VALUES ($1::uuid,$2::uuid,'USER','CSV','SINGLE_FILE','SUCCEEDED',$3,now(),now()+interval '24 hours')", s.exportJobID, s.studentID, relPath)
	fileDir := filepath.Join(exportDir, s.studentID, s.exportJobID)
	if err := os.MkdirAll(fileDir, 0o700); err != nil {
		t.Fatalf("create export dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(fileDir, "history.csv"), []byte("time,platform\n"), 0o600); err != nil {
		t.Fatalf("write export file: %v", err)
	}
	// TASK：他人建的任务 + MANUAL 项 + 学生的人工确认（只删 check，任务保留）。
	exec("INSERT INTO task.tasks (id, title, creator_id, creator_role, start_at, due_at, status) VALUES ($1::uuid,'W7 保留任务',$2::uuid,'STUDENT',now(),now()+interval '7 days','ACTIVE')", s.taskID, s.otherID)
	exec("INSERT INTO task.task_items (id, task_id, type, sort, manual_title) VALUES ($1::uuid,$2::uuid,'MANUAL',0,'签到')", s.itemID, s.taskID)
	exec("INSERT INTO task.task_checks (task_id, item_id, user_id, checked_by) VALUES ($1::uuid,$2::uuid,$3::uuid,$4::uuid)", s.taskID, s.itemID, s.studentID, s.otherID)
	// 审计：历史行必须原样保留（actor_name 快照）。
	exec("INSERT INTO ops.operation_logs (id, actor_id, actor_name, actor_role, action, target_type, target_id) VALUES ($1::uuid,$2::uuid,'历史管理员','ADMIN','admin.class.create','class',$3)", s.auditID, s.otherID, s.classID)
	return s
}

// loginSession creates a real PG session and returns its cookie token.
func loginSession(t *testing.T, sessions *session.Manager, userID string) string {
	t.Helper()
	ctx := context.Background()
	base, err := sessions.Load(ctx, "")
	if err != nil {
		t.Fatalf("session load: %v", err)
	}
	if _, err := sessions.Login(base, userID, 1); err != nil {
		t.Fatalf("session login: %v", err)
	}
	token, _, err := sessions.Commit(base)
	if err != nil {
		t.Fatalf("session commit: %v", err)
	}
	return token
}

// getWithSession performs a GET carrying the raw session cookie.
func getWithSession(t *testing.T, baseURL, token, path string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, baseURL+path, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.AddCookie(&http.Cookie{Name: "jufe_sid", Value: token})
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// waitForPathGone polls (bounded, no blind sleep) until path no longer exists.
func waitForPathGone(t *testing.T, path string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("path %s still exists after %s (EXP file AfterCommit purge failed)", path, within)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
