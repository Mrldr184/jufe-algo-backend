//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os/exec"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	admapp "jufe-algo/internal/adm/app"
	"jufe-algo/test/testutil"
)

const (
	prAdminUser     = "pr_report_admin"
	prAdminPassword = "report-admin-initial-2026"
	prAdminNewPass  = "report-admin-new-password-2026"
	prAnchor        = "2026-12-09"
)

// prFixture is a true-PostgreSQL, true-binary period report L3 fixture. The
// anchor is an already-complete week so every computed boundary is fixed while
// the real binary still runs its normal system clock and HTTP stack.
type prFixture struct {
	t       *testing.T
	ctx     context.Context
	pool    *pgxpool.Pool
	now     time.Time
	window  admapp.PeriodWindow
	baseURL string
	client  *http.Client
	csrf    string
	ids     map[string]string
}

func newPRFixture(t *testing.T) *prFixture {
	t.Helper()
	dsn := testutil.NewTestDatabase(t)
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	testutil.MigrateDatabase(t, bin, root, dsn)
	seed := testutil.Run(t, bin, root, testutil.EnvWith(
		"DATABASE_URL="+dsn,
		"BOOTSTRAP_ADMIN_USERNAME="+prAdminUser,
		"BOOTSTRAP_ADMIN_PASSWORD="+prAdminPassword,
		"BOOTSTRAP_ADMIN_NAME=管理员",
	), "seed")
	if seed.ExitCode != 0 {
		t.Fatalf("seed exit=%d stdout=%s stderr=%s", seed.ExitCode, seed.Stdout, seed.Stderr)
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect database: %v", err)
	}
	t.Cleanup(pool.Close)
	baseURL, client := prStartServer(t, bin, root, dsn)
	now := time.Now().UTC()
	anchor := prAnchor
	window, err := admapp.ResolvePeriodWindow("WEEK", &anchor, now)
	if err != nil {
		t.Fatal(err)
	}
	f := &prFixture{t: t, ctx: ctx, pool: pool, now: now, window: window,
		baseURL: baseURL, client: client, ids: map[string]string{}}
	f.csrf = f.loginAdmin()
	var adminID string
	if err := pool.QueryRow(ctx, "SELECT id::text FROM iam.users WHERE lower(username)=lower($1) AND deleted_at IS NULL", prAdminUser).Scan(&adminID); err != nil {
		t.Fatalf("find seed admin: %v", err)
	}
	f.ids["admin"] = adminID
	f.seedIdentity()
	f.seedActivity()
	f.seedExternal()
	return f
}

func prStartServer(t *testing.T, bin, root, dsn string) (string, *http.Client) {
	t.Helper()
	addrs := testutil.FreeAddrs(t, 2)
	httpAddr, metricsAddr := addrs[0], addrs[1]
	cmd := exec.Command(bin, "serve")
	cmd.Dir = root
	cmd.Env = testutil.EnvWith(
		"DATABASE_URL="+dsn,
		"HTTP_ADDR="+httpAddr,
		"METRICS_ADDR="+metricsAddr,
		"APP_ENV=dev",
		"DATA_DIR="+t.TempDir(),
		"LOG_LEVEL=error",
	)
	out := testutil.NewCappedBuffer(0)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start serve: %v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	baseURL := "http://" + httpAddr
	healthy := make(chan error, 1)
	go func() { healthy <- testutil.WaitForHTTP(baseURL+"/healthz", 200, 20*time.Second) }()
	select {
	case err := <-healthy:
		if err != nil {
			_ = cmd.Process.Kill()
			t.Fatalf("healthz never ready: %v\n%s", err, out.String())
		}
	case err := <-exited:
		t.Fatalf("serve exited before ready: %v\n%s", err, out.String())
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
		}
	})
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return baseURL, &http.Client{Jar: jar, Timeout: 30 * time.Second}
}

func (f *prFixture) do(method, path string, body any, csrf string) (*http.Response, []byte) {
	f.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, f.baseURL+path, reader)
	if err != nil {
		f.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		f.t.Fatal(err)
	}
	return resp, payload
}

func (f *prFixture) loginAdmin() string {
	f.t.Helper()
	resp, payload := f.do(http.MethodPost, "/api/auth/session", map[string]string{
		"username": prAdminUser, "password": prAdminPassword,
	}, "")
	if resp.StatusCode != http.StatusOK {
		f.t.Fatalf("admin login=%d %s", resp.StatusCode, payload)
	}
	var session struct {
		CSRFToken        string `json:"csrf_token"`
		MustChangePasswd bool   `json:"must_change_password"`
	}
	if err := json.Unmarshal(payload, &session); err != nil {
		f.t.Fatalf("decode login: %v", err)
	}
	if session.MustChangePasswd {
		resp, payload = f.do(http.MethodPatch, "/api/auth/password", map[string]string{
			"current_password": prAdminPassword, "new_password": prAdminNewPass,
		}, session.CSRFToken)
		if resp.StatusCode != http.StatusNoContent {
			f.t.Fatalf("unlock admin=%d %s", resp.StatusCode, payload)
		}
	}
	return session.CSRFToken
}

func prID() string { return uuid.NewString() }

func (f *prFixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, sql, args...); err != nil {
		f.t.Fatalf("seed SQL: %v\n%s", err, sql)
	}
}

func (f *prFixture) user(key, role, status string, test bool, student *string, created time.Time) string {
	f.t.Helper()
	id := prID()
	f.ids[key] = id
	f.exec(`INSERT INTO iam.users (id,username,name,role,status,student_id,is_test,password_hash,created_at)
		VALUES ($1::uuid,$2,'报告夹具',$3,$4,$5,$6,'x',$7)`, id, "pr_"+key, role, status, student, test, created)
	return id
}

func (f *prFixture) seedIdentity() {
	f.t.Helper()
	from := f.window.Start
	f.ids["alice"] = f.user("alice", "STUDENT", "ACTIVE", false, ptrStr("2026120001"), from.Add(time.Hour))
	f.ids["bob"] = f.user("bob", "STUDENT", "ACTIVE", false, nil, from.Add(time.Hour))
	f.ids["carol"] = f.user("carol", "STUDENT", "ACTIVE", false, ptrStr("2026120003"), from.Add(time.Hour))
	f.ids["teacher"] = f.user("teacher", "TEACHER", "ACTIVE", false, nil, from.Add(time.Hour))
	f.ids["test"] = f.user("test", "STUDENT", "ACTIVE", true, nil, from.Add(time.Hour))
	f.ids["disabled"] = f.user("disabled", "STUDENT", "DISABLED", false, nil, from.Add(time.Hour))
	deleted := f.user("deleted", "STUDENT", "ACTIVE", false, nil, from.Add(time.Hour))
	f.ids["deleted"] = deleted
	f.exec(`UPDATE iam.users SET deleted_at=$2 WHERE id=$1::uuid`, deleted, from.Add(2*time.Hour))
	adminClass := prID()
	f.ids["adminClass"] = adminClass
	devClass := prID()
	f.ids["devClass"] = devClass
	f.exec(`INSERT INTO org.classes (id,type,name,status,created_at) VALUES ($1::uuid,'ADMIN','报告行政班','ACTIVE',$2)`, adminClass, from.Add(time.Hour))
	f.exec(`INSERT INTO org.classes (id,type,name,status,created_at) VALUES ($1::uuid,'ELECTIVE','报告选修班','ACTIVE',$2)`, devClass, from.AddDate(0, 0, -20))
	f.exec(`INSERT INTO org.memberships (user_id,admin_class_id,elective_class_id) VALUES ($1::uuid,$2::uuid,$3::uuid)`, f.ids["alice"], adminClass, devClass)
	f.exec(`INSERT INTO org.memberships (user_id,admin_class_id) VALUES ($1::uuid,$2::uuid)`, f.ids["bob"], adminClass)
	f.exec(`INSERT INTO org.memberships (user_id,elective_class_id) VALUES ($1::uuid,$2::uuid)`, f.ids["carol"], devClass)
	f.exec(`INSERT INTO org.memberships (user_id,admin_class_id) VALUES ($1::uuid,$2::uuid)`, f.ids["teacher"], adminClass)
	f.exec(`INSERT INTO org.students (student_id,name,admin_class_id) VALUES ('2026120001','Alice',$1::uuid)`, adminClass)
	f.exec(`INSERT INTO org.students (student_id,name,admin_class_id) VALUES ('2026120002','Unclaimed',$1::uuid)`, adminClass)
	f.exec(`INSERT INTO org.roster_imports (id,kind,file_name,status,uploaded_by,created_at) VALUES ($1::uuid,'ADMIN','a.xlsx','SUCCEEDED',$2::uuid,$3)`, prID(), f.ids["admin"], from.Add(time.Hour))
	f.exec(`INSERT INTO org.roster_imports (id,kind,file_name,status,uploaded_by,created_at) VALUES ($1::uuid,'ADMIN','b.xlsx','FAILED',$2::uuid,$3)`, prID(), f.ids["admin"], from.Add(2*time.Hour))
}

func ptrStr(v string) *string { return &v }

func (f *prFixture) seedActivity() {
	f.t.Helper()
	from, to := f.window.Start, f.window.WindowEnd
	team := prID()
	f.ids["team"] = team
	f.exec(`INSERT INTO team.teams (id,name,leader_id,status,created_at) VALUES ($1::uuid,'报告队',$2::uuid,'ACTIVE',$3)`, team, f.ids["alice"], from.Add(time.Hour))
	f.exec(`INSERT INTO team.team_members (team_id,user_id,role,joined_at) VALUES ($1::uuid,$2::uuid,'LEADER',$3)`, team, f.ids["alice"], from.Add(2*time.Hour))
	f.exec(`INSERT INTO team.team_members (team_id,user_id,role,joined_at) VALUES ($1::uuid,$2::uuid,'MEMBER',$3)`, team, f.ids["bob"], from.Add(3*time.Hour))
	f.exec(`INSERT INTO team.team_applications (id,team_id,user_id,status,created_at,reviewed_at) VALUES ($1::uuid,$2::uuid,$3::uuid,'APPROVED',$4,$5)`, prID(), team, f.ids["bob"], from.Add(3*time.Hour), from.Add(4*time.Hour))
	taskID := prID()
	f.exec(`INSERT INTO task.tasks (id,title,creator_id,creator_role,start_at,due_at,status,created_at) VALUES ($1::uuid,'报告任务',$2::uuid,'ADMIN',$3,$4,'ACTIVE',$5)`, taskID, f.ids["admin"], from.Add(time.Hour), from.Add(2*time.Hour), from.Add(time.Hour))
	itemID := prID()
	f.exec(`INSERT INTO task.task_items (id,task_id,type,sort,manual_title) VALUES ($1::uuid,$2::uuid,'MANUAL',0,'人工确认')`, itemID, taskID)
	f.exec(`INSERT INTO task.task_targets (id,task_id,target_type,target_id) VALUES ($1::uuid,$2::uuid,'CLASS',$3::uuid)`, prID(), taskID, f.ids["adminClass"])
	prSubmission(f, f.ids["alice"], "CODEFORCES", "pr-1", "cf-a", "AC", "C++", from)
	prSubmission(f, f.ids["alice"], "ATCODER", "pr-2", "cf-a", "AC", "C++", from.Add(time.Hour))
	prSubmission(f, f.ids["alice"], "CODEFORCES", "pr-3", "cf-b", "WRONG_ANSWER", "Python", from.Add(2*time.Hour))
	prSubmission(f, f.ids["bob"], "CODEFORCES", "pr-4", "cf-b", "AC", "C++", to.Add(-time.Second))
	prSubmission(f, f.ids["bob"], "CODEFORCES", "pr-5", "cf-c", "AC", "C++", to)
	prSubmission(f, f.ids["bob"], "CODEFORCES", "pr-prev", "cf-prev", "AC", "C++", f.window.Comparison.StartsAt.Add(time.Hour))
	f.exec(`INSERT INTO ojdata.platform_snapshots (user_id,platform,observed_at,total_ac,ac_submits,total_submits) VALUES ($1::uuid,'LEETCODE',$2,5,5,5)`, f.ids["alice"], from.Add(-24*time.Hour))
	f.exec(`INSERT INTO ojdata.platform_snapshots (user_id,platform,observed_at,total_ac,ac_submits,total_submits) VALUES ($1::uuid,'LEETCODE',$2,8,8,8)`, f.ids["alice"], to.Add(-time.Hour))
	f.exec(`INSERT INTO ojdata.platform_snapshots (user_id,platform,observed_at,total_ac,ac_submits,total_submits) VALUES ($1::uuid,'LEETCODE',$2,2,2,2)`, f.ids["bob"], to.Add(-time.Hour))
	contest := prID()
	f.ids["contest"] = contest
	f.exec(`INSERT INTO ojdata.contests (id,platform,external_contest_id,name,start_at) VALUES ($1::uuid,'CODEFORCES','pr-contest','报告比赛',$2)`, contest, from.Add(time.Hour))
	f.exec(`INSERT INTO ojdata.contest_participations (contest_id,user_id,rank,ac_count,total_count) VALUES ($1::uuid,$2::uuid,1,3,5)`, contest, f.ids["alice"])
	f.exec(`INSERT INTO ojdata.contest_participations (contest_id,user_id,rank,ac_count,total_count) VALUES ($1::uuid,$2::uuid,2,1,5)`, contest, f.ids["bob"])
	for _, item := range []struct {
		user, key string
		at        time.Time
	}{
		{f.ids["alice"], "first-ac", from.Add(time.Hour)}, {f.ids["alice"], "first-try-soul", from.Add(time.Hour)},
		{f.ids["bob"], "ten-ac", to.Add(-time.Hour)},
	} {
		f.exec(`INSERT INTO ojdata.achievement_unlocks (user_id,achievement_key,unlocked_at) VALUES ($1::uuid,$2,$3)`, item.user, item.key, item.at)
	}
}

func prSubmission(f *prFixture, user, platform, ext, key, verdict, language string, at time.Time) {
	f.t.Helper()
	f.exec(`INSERT INTO ojdata.submissions (id,user_id,platform,external_submit_id,problem_key,problem_name,verdict,language,submitted_at) VALUES ($1::uuid,$2::uuid,$3,$4,$5,$5,$6,$7,$8)`,
		prID(), user, platform, ext, key, verdict, language, at)
}

func (f *prFixture) seedExternal() {
	f.t.Helper()
	from, to := f.window.Start, f.window.WindowEnd
	account := prID()
	f.exec(`INSERT INTO oj.platform_accounts (id,user_id,platform,username,bound_at) VALUES ($1::uuid,$2::uuid,'CODEFORCES','alice_cf',$3)`, account, f.ids["alice"], from.Add(10*time.Minute))
	f.exec(`INSERT INTO oj.platform_accounts (id,user_id,platform,username,bound_at) VALUES ($1::uuid,$2::uuid,'CODEFORCES','bob_cf',$3)`, prID(), f.ids["bob"], to.Add(-time.Hour))
	f.exec(`INSERT INTO oj.platform_accounts (id,user_id,platform,username,bound_at) VALUES ($1::uuid,$2::uuid,'ATCODER','bob_ac',$3)`, prID(), f.ids["bob"], from.Add(-48*time.Hour))
	auth := prID()
	f.exec(`INSERT INTO oj.plugin_authorizations (id,user_id,platform,status,expires_at) VALUES ($1::uuid,$2::uuid,'LUOGU','ACTIVE',$3)`, auth, f.ids["alice"], f.now.Add(24*time.Hour))
	f.exec(`INSERT INTO oj.sync_jobs (id,user_id,platform,kind,status,created_at) VALUES ($1::uuid,$2::uuid,'CODEFORCES','MANUAL','SUCCEEDED',$3)`, prID(), f.ids["alice"], from.Add(time.Hour))
	f.exec(`INSERT INTO oj.sync_jobs (id,user_id,platform,kind,status,created_at) VALUES ($1::uuid,$2::uuid,'ATCODER','MANUAL','FAILED',$3)`, prID(), f.ids["bob"], from.Add(2*time.Hour))
	f.exec(`INSERT INTO oj.plugin_sync_runs (id,authorization_id,user_id,platform,status,started_at) VALUES ($1::uuid,$2::uuid,$3::uuid,'LUOGU','SUCCEEDED',$4)`, prID(), auth, f.ids["alice"], from.Add(time.Hour))
	f.exec(`INSERT INTO oj.plugin_sync_runs (id,authorization_id,user_id,platform,status,started_at) VALUES ($1::uuid,$2::uuid,$3::uuid,'LUOGU','FAILED',$4)`, prID(), auth, f.ids["alice"], from.Add(2*time.Hour))
	f.exec(`INSERT INTO oj.source_health (platform,status,last_upstream_at,consecutive_empty,consecutive_failed) VALUES ('ATCODER','ok',$1,0,0)`, f.now.Add(-time.Hour))
	f.exec(`INSERT INTO oj.source_health (platform,status,last_upstream_at,consecutive_empty,consecutive_failed) VALUES ('LUOGU','stale',$1,2,1)`, f.now.Add(-48*time.Hour))
	article := prID()
	f.ids["article"] = article
	f.exec(`INSERT INTO culture.articles (id,category,status,title,author_id,author_name,published_at,created_at,view_count,like_count,favorite_count) VALUES ($1::uuid,'NOTE','PUBLISHED','报告文章',$2::uuid,'管理员',$3,$4,100,4,2)`, article, f.ids["admin"], from.Add(2*time.Hour), from.Add(time.Hour))
	f.exec(`INSERT INTO culture.likes (article_id,user_id,created_at) VALUES ($1::uuid,$2::uuid,$3)`, article, f.ids["alice"], from.Add(3*time.Hour))
	f.exec(`INSERT INTO culture.favorites (article_id,user_id,created_at) VALUES ($1::uuid,$2::uuid,$3)`, article, f.ids["bob"], from.Add(3*time.Hour))
	f.exec(`INSERT INTO culture.honors (id,contest_name,award_level,created_by,awarded_on) VALUES ($1::uuid,'报告赛','一等奖',$2::uuid,'2026-12-10')`, prID(), f.ids["admin"])
	f.exec(`INSERT INTO content.bulletins (id,title,content_md,author_id,author_name,created_at) VALUES ($1::uuid,'报告公告','内容',$2::uuid,'管理员',$3)`, prID(), f.ids["admin"], from.Add(time.Hour))
	f.exec(`INSERT INTO export.export_jobs (id,requester_id,target_type,format,package_format,status,rows,students,bytes,created_at) VALUES ($1::uuid,$2::uuid,'USER','CSV','SINGLE_FILE','SUCCEEDED',10,0,100,$3)`, prID(), f.ids["admin"], from.Add(time.Hour))
	f.exec(`INSERT INTO export.export_jobs (id,requester_id,target_type,format,package_format,status,rows,students,bytes,created_at) VALUES ($1::uuid,$2::uuid,'USER','CSV','SINGLE_FILE','FAILED',0,0,0,$3)`, prID(), f.ids["admin"], from.Add(2*time.Hour))
	f.exec(`INSERT INTO ops.operation_logs (id,actor_id,actor_name,actor_role,action,created_at) VALUES ($1::uuid,$2::uuid,'管理员','ADMIN','admin.test',$3)`, prID(), f.ids["admin"], from.Add(time.Hour))
	f.exec(`INSERT INTO ops.operation_logs (id,actor_id,actor_name,actor_role,action,created_at) VALUES ($1::uuid,$2::uuid,'Alice','STUDENT','admin.test',$3)`, prID(), f.ids["alice"], from.Add(2*time.Hour))
}
