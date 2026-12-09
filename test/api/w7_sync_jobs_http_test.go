package api_test

// G-14（P2，矩阵 E46）：GET /api/sync-jobs（列表/详情/权限/分页）HTTP 正例。
// G-29（P2，矩阵 E48）：sync_job EXPIRED 的 HTTP 投影与「过期释放活跃唯一键后可再建单」。
//
// 规范来源：private.yaml#getSyncJobs / #getSyncJob / #postSyncJob、08 §2.7-1/3、§3 状态机。
// 数据事实用 SQL 直接写 oj.sync_jobs（GET 是只读面；写路径的 CAS 由 repo 集成测试覆盖），
// 断言：200 的字段投影、学生只能看自己、ADMIN 可看任意、TEACHER 403、匿名 401、
// limit/cursor 分页、非法参数 400、EXPIRED 后 POST 202 而非 409。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"testing"
	"time"

	"github.com/google/uuid"
)

// w7SyncJob is one row of the SyncJob schema (only fields the assertions need).
type w7SyncJob struct {
	ID           string  `json:"id"`
	UserID       string  `json:"user_id"`
	Platform     *string `json:"platform"`
	Kind         string  `json:"kind"`
	Status       string  `json:"status"`
	ErrorCode    *string `json:"error_code"`
	ErrorMessage *string `json:"error_message"`
	CreatedAt    string  `json:"created_at"`
	StartedAt    *string `json:"started_at"`
	FinishedAt   *string `json:"finished_at"`
}

type w7SyncJobsPage struct {
	Items []w7SyncJob `json:"items"`
	Self  string      `json:"self"`
	First string      `json:"first"`
	Last  string      `json:"last"`
	Next  *string     `json:"next"`
}

// w7InsertSyncJob seeds one job row and returns its id.
func (f *w4PermFixture) w7InsertSyncJob(t *testing.T, userID, platform, kind, status string,
	createdAt time.Time, startedAt, finishedAt *time.Time, errorCode *string) string {
	t.Helper()
	id := uuid.NewString()
	var platformArg any
	if platform != "" {
		platformArg = platform
	}
	if _, err := f.conn.Exec(context.Background(), `
		INSERT INTO oj.sync_jobs (id, user_id, platform, kind, status, created_at, started_at, finished_at, error_code)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9)`,
		id, userID, platformArg, kind, status, createdAt, startedAt, finishedAt, errorCode); err != nil {
		t.Fatalf("seed sync job: %v", err)
	}
	return id
}

func (f *w4PermFixture) w7SyncJobs(t *testing.T, key, query string) w7SyncJobsPage {
	t.Helper()
	resp, payload := f.doAs(t, key, http.MethodGet, "/api/sync-jobs"+query, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var page w7SyncJobsPage
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatalf("decode sync jobs page: %v (%s)", err, payload)
	}
	if page.Items == nil {
		t.Fatalf("items must be [] (not null); body=%s", payload)
	}
	return page
}

func (f *w4PermFixture) w7SyncJobDetail(t *testing.T, key, id string) (int, []byte, w7SyncJob) {
	t.Helper()
	resp, payload := f.doAs(t, key, http.MethodGet, "/api/sync-jobs/"+id, nil)
	var job w7SyncJob
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(payload, &job); err != nil {
			t.Fatalf("decode sync job: %v (%s)", err, payload)
		}
	}
	return resp.StatusCode, payload, job
}

// TestW7SyncJobsReadG14 covers the list/detail HTTP surface with real authorization.
func TestW7SyncJobsReadG14(t *testing.T) {
	f := newW4PermFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	expiredCode := "SYNC_JOB_EXPIRED"
	finished := now.Add(-3 * time.Hour)
	started := now.Add(-4 * time.Hour)
	oldest := f.w7InsertSyncJob(t, f.users.leader, "CODEFORCES", "MANUAL", "EXPIRED",
		now.Add(-5*time.Hour), &started, &finished, &expiredCode)
	middle := f.w7InsertSyncJob(t, f.users.leader, "ATCODER", "CRON", "SUCCEEDED",
		now.Add(-2*time.Hour), &started, &finished, nil)
	newest := f.w7InsertSyncJob(t, f.users.leader, "QOJ", "MANUAL", "QUEUED",
		now.Add(-time.Hour), nil, nil, nil)
	memberJob := f.w7InsertSyncJob(t, f.users.member, "LUOGU", "CRON", "RUNNING",
		now.Add(-30*time.Minute), &started, nil, nil)

	t.Run("list scoped to owner and ordered", func(t *testing.T) {
		page := f.w7SyncJobs(t, "leader", "")
		if len(page.Items) != 3 {
			t.Fatalf("leader list = %d items, want 3: %+v", len(page.Items), page.Items)
		}
		if page.Items[0].ID != newest || page.Items[1].ID != middle || page.Items[2].ID != oldest {
			t.Fatalf("list order = %s/%s/%s, want created_at DESC %s/%s/%s",
				page.Items[0].ID, page.Items[1].ID, page.Items[2].ID, newest, middle, oldest)
		}
		for _, job := range page.Items {
			if job.UserID != f.users.leader {
				t.Fatalf("leader list leaks another user's job: %+v", job)
			}
		}
		if page.Self == "" || page.First == "" || page.Last == "" {
			t.Fatalf("page links missing: %+v", page)
		}
	})

	t.Run("status filter and expired projection", func(t *testing.T) {
		expiredPage := f.w7SyncJobs(t, "leader", "?status=EXPIRED")
		if len(expiredPage.Items) != 1 || expiredPage.Items[0].ID != oldest {
			t.Fatalf("status=EXPIRED page = %+v, want only %s", expiredPage.Items, oldest)
		}
		if expiredPage.Items[0].Status != "EXPIRED" || expiredPage.Items[0].ErrorCode == nil ||
			*expiredPage.Items[0].ErrorCode != expiredCode || expiredPage.Items[0].FinishedAt == nil {
			t.Fatalf("EXPIRED projection = %+v, want EXPIRED/%s/finished_at", expiredPage.Items[0], expiredCode)
		}
	})

	t.Run("detail authorization", func(t *testing.T) {
		status, detailPayload, detail := f.w7SyncJobDetail(t, "leader", oldest)
		if status != http.StatusOK || detail.ID != oldest || detail.Status != "EXPIRED" ||
			detail.UserID != f.users.leader || detail.ErrorCode == nil || *detail.ErrorCode != expiredCode {
			t.Fatalf("own detail = %d %+v (%s)", status, detail, detailPayload)
		}
		if status, payload, _ := f.w7SyncJobDetail(t, "leader", memberJob); status != http.StatusNotFound {
			t.Fatalf("other user's job detail = %d, want 404; body=%s", status, payload)
		}
		if status, payload, adminDetail := f.w7SyncJobDetail(t, "admin", memberJob); status != http.StatusOK || adminDetail.UserID != f.users.member {
			t.Fatalf("ADMIN reading another user's job = %d %+v (%s)", status, adminDetail, payload)
		}
		resp, payload := f.doAs(t, "teacher", http.MethodGet, "/api/sync-jobs/"+oldest, nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAs(t, "teacher", http.MethodGet, "/api/sync-jobs", nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	})

	t.Run("admin scope and filters", func(t *testing.T) {
		adminPage := f.w7SyncJobs(t, "admin", "?limit=100")
		if len(adminPage.Items) != 4 {
			t.Fatalf("ADMIN list = %d items, want 4 (all users): %+v", len(adminPage.Items), adminPage.Items)
		}
		memberPage := f.w7SyncJobs(t, "admin", "?user_id="+f.users.member)
		if len(memberPage.Items) != 1 || memberPage.Items[0].ID != memberJob {
			t.Fatalf("ADMIN user_id filter = %+v, want only %s", memberPage.Items, memberJob)
		}
		resp, payload := f.doAs(t, "leader", http.MethodGet, "/api/sync-jobs?user_id="+f.users.member, nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	})

	t.Run("invalid parameters", func(t *testing.T) {
		for _, query := range []string{"?limit=0", "?limit=101", "?cursor=not-base64"} {
			resp, payload := f.doAs(t, "leader", http.MethodGet, "/api/sync-jobs"+query, nil)
			requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
		}
		if maxPage := f.w7SyncJobs(t, "leader", "?limit=100"); len(maxPage.Items) != 3 {
			t.Fatalf("limit=100 page = %d items, want 3", len(maxPage.Items))
		}
	})

	t.Run("keyset follows cursor", func(t *testing.T) {
		firstPage := f.w7SyncJobs(t, "leader", "?limit=2")
		if len(firstPage.Items) != 2 || firstPage.Next == nil {
			t.Fatalf("limit=2 page = %d items next=%v, want 2 + next", len(firstPage.Items), firstPage.Next)
		}
		if firstPage.Items[0].ID != newest || firstPage.Items[1].ID != middle {
			t.Fatalf("first page ids = %s/%s, want %s/%s", firstPage.Items[0].ID, firstPage.Items[1].ID, newest, middle)
		}
		secondPage := f.w7SyncJobs(t, "leader", "?limit=2&cursor="+*firstPage.Next)
		if len(secondPage.Items) != 1 || secondPage.Items[0].ID != oldest {
			t.Fatalf("second page = %+v, want only %s", secondPage, oldest)
		}
		if secondPage.Next == nil || *secondPage.Next == "" {
			t.Fatalf("second page must expose the next cursor for the exhausted boundary check")
		}
	})

	// 边界：越过末条后继续翻页 → 空数组（不是错误、不重复旧行）。
	t.Run("cursor beyond end is empty page", func(t *testing.T) {
		firstPage := f.w7SyncJobs(t, "leader", "?limit=2")
		if firstPage.Next == nil {
			t.Fatalf("limit=2 page must expose a next cursor")
		}
		secondPage := f.w7SyncJobs(t, "leader", "?limit=2&cursor="+*firstPage.Next)
		if secondPage.Next == nil {
			t.Fatalf("second page must expose a next cursor")
		}
		thirdPage := f.w7SyncJobs(t, "leader", "?limit=2&cursor="+*secondPage.Next)
		if len(thirdPage.Items) != 0 {
			t.Fatalf("beyond-end page = %+v, want an empty items array", thirdPage.Items)
		}
	})

	t.Run("anonymous 401", func(t *testing.T) {
		anonJar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatalf("cookie jar: %v", err)
		}
		previous := f.st.client.Jar
		f.st.client.Jar = anonJar
		defer func() { f.st.client.Jar = previous }()
		resp, payload := f.st.do(t, http.MethodGet, "/api/sync-jobs", nil, "anonymous-request")
		requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")
	})
}

// TestW7SyncJobExpiredAllowsRecreateG29 covers 08 §2.7-3 / §3: an EXPIRED row does
// not hold the active unique key, so a new MANUAL job is accepted (202), while a real
// QUEUED row still yields the contract's 409 ALREADY_EXISTS.
func TestW7SyncJobExpiredAllowsRecreateG29(t *testing.T) {
	f := newW4PermFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	expiredCode := "SYNC_JOB_EXPIRED"
	finished := now.Add(-3 * time.Hour)
	f.w7InsertSyncJob(t, f.users.leader, "CODEFORCES", "MANUAL", "EXPIRED",
		now.Add(-5*time.Hour), nil, &finished, &expiredCode)

	// EXPIRED 释放活跃唯一键 → 202 + Location + Retry-After + 新行。
	resp, payload := f.doAs(t, "leader", http.MethodPost, "/api/sync-jobs", map[string]any{
		"kind": "MANUAL", "platform": "CODEFORCES",
	})
	requireW4Status(t, resp, payload, http.StatusAccepted)
	location := resp.Header.Get("Location")
	if location == "" || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("202 must carry Location + Retry-After; headers=%v", resp.Header)
	}
	var created w7SyncJob
	if err := json.Unmarshal(payload, &created); err != nil {
		t.Fatalf("decode created job: %v (%s)", err, payload)
	}
	if created.ID == "" || created.Status != "QUEUED" || location != "/api/sync-jobs/"+created.ID {
		t.Fatalf("created = %+v Location=%q, want QUEUED + self Location", created, location)
	}
	var dbStatus, dbKind string
	var dbPlatform string
	if err := f.conn.QueryRow(context.Background(), `
		SELECT status, kind, platform FROM oj.sync_jobs WHERE id = $1::uuid`,
		created.ID).Scan(&dbStatus, &dbKind, &dbPlatform); err != nil {
		t.Fatalf("read created job: %v", err)
	}
	if dbKind != "MANUAL" || dbPlatform != "CODEFORCES" {
		t.Fatalf("created row = %s/%s/%s, want MANUAL/CODEFORCES", dbStatus, dbKind, dbPlatform)
	}
	// 轮询详情可读（worker 可能已推进，状态必须是合法枚举且 id 一致）。
	pollStatus, pollPayload, polled := f.w7SyncJobDetail(t, "leader", created.ID)
	if pollStatus != http.StatusOK || polled.ID != created.ID {
		t.Fatalf("poll detail = %d %+v (%s)", pollStatus, polled, pollPayload)
	}
	switch polled.Status {
	case "QUEUED", "RUNNING", "SUCCEEDED", "FAILED", "EXPIRED":
	default:
		t.Fatalf("poll status = %q, not a contract enum", polled.Status)
	}

	// 活跃行（QUEUED）存在时同 (user, platform, kind) → 409 ALREADY_EXISTS，且不新增行。
	activeID := f.w7InsertSyncJob(t, f.users.leader, "ATCODER", "BIND", "QUEUED",
		now, nil, nil, nil)
	resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/sync-jobs", map[string]any{
		"kind": "BIND", "platform": "ATCODER",
	})
	requireW4Problem(t, resp, payload, http.StatusConflict, "ALREADY_EXISTS")
	var count int
	if err := f.conn.QueryRow(context.Background(),
		"SELECT count(*) FROM oj.sync_jobs WHERE user_id = $1::uuid AND platform = 'ATCODER' AND kind = 'BIND'",
		f.users.leader).Scan(&count); err != nil {
		t.Fatalf("count BIND rows: %v", err)
	}
	if count != 1 {
		t.Fatalf("BIND rows = %d, want 1 (409 must not insert); seeded=%s", count, activeID)
	}
}
