package http

// 同步作业列表分页链接与用户筛选（L4 HTTP 适配层）：next 必须是保留筛选的完整
// 可请求 URL（不是裸游标），末页为 null；user 关键词校验失败返回 400。

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/problem"
)

func intPtr(value int) *int       { return &value }
func strPtr(value string) *string { return &value }

func TestGetSyncJobsNextIsFullURLWithFilters(t *testing.T) {
	userID := uuid.MustParse(syncJobTestUserID)
	status := privateapi.SyncJobStatusFAILED
	lastCreated := time.Date(2026, 12, 9, 1, 2, 3, 456, time.UTC)
	jobs := &stubSyncJobs{listPage: app.SyncJobPage{Items: []app.SyncJob{
		{ID: syncJobTestJobID, UserID: syncJobTestUserID, Username: "alice", Name: "张三",
			Kind: "MANUAL", Status: "FAILED", CreatedAt: lastCreated},
	}, HasMore: true}}
	params := privateapi.GetSyncJobsParams{
		Limit: intPtr(2), Status: &status, UserId: &userID, User: strPtr(" 张三 "),
	}
	response, err := newSyncJobHandler(jobs).GetSyncJobs(studentContext(syncJobTestUserID),
		privateapi.GetSyncJobsRequestObject{Params: params})
	if err != nil {
		t.Fatalf("GetSyncJobs: %v", err)
	}
	body, ok := response.(privateapi.GetSyncJobs200JSONResponse)
	if !ok {
		t.Fatalf("response = %T, want GetSyncJobs200JSONResponse", response)
	}
	page := privateapi.SyncJobsPage(body)
	if len(page.Items) != 1 || page.Items[0].Username != "alice" || page.Items[0].Name != "张三" {
		t.Fatalf("items = %+v, want enriched identity", page.Items)
	}
	if page.Next == nil {
		t.Fatal("next = nil, want a continuation URL")
	}
	parsed, err := url.Parse(*page.Next)
	if err != nil {
		t.Fatalf("next %q is not a URL: %v", *page.Next, err)
	}
	if parsed.Path != "/api/sync-jobs" {
		t.Fatalf("next path = %q, want /api/sync-jobs", parsed.Path)
	}
	query := parsed.Query()
	wants := map[string]string{
		"limit": "2", "status": "FAILED", "user_id": syncJobTestUserID, "user": "张三",
	}
	for key, want := range wants {
		if got := query.Get(key); got != want {
			t.Errorf("next %s = %q, want %q (next=%s)", key, got, want, *page.Next)
		}
	}
	rawCursor := query.Get("cursor")
	if rawCursor == "" {
		t.Fatalf("next has no cursor parameter: %s", *page.Next)
	}
	decoded, err := decodeCursor(rawCursor)
	if err != nil {
		t.Fatalf("next cursor %q does not decode: %v", rawCursor, err)
	}
	if decoded.ID != syncJobTestJobID || !decoded.CreatedAt.Equal(lastCreated) {
		t.Fatalf("next cursor = %+v, want last item %s/%v", decoded, syncJobTestJobID, lastCreated)
	}
	// The next URL must be requestable as-is: its cursor + filters decode back.
	nextParams := params
	nextParams.Cursor = strPtr(rawCursor)
	filter, err := listFilter(nextParams)
	if err != nil {
		t.Fatalf("listFilter(next): %v", err)
	}
	if filter.UserKeyword == nil || *filter.UserKeyword != "张三" || filter.Status == nil ||
		*filter.Status != "FAILED" || filter.UserID == nil || *filter.UserID != syncJobTestUserID ||
		filter.CursorID == nil || *filter.CursorID != syncJobTestJobID {
		t.Fatalf("next filter = %+v, want all filters and cursor preserved", filter)
	}
	if !strings.Contains(page.First, "user=") || strings.Contains(page.First, "cursor=") {
		t.Fatalf("first = %q, want filters without cursor", page.First)
	}
	if !strings.Contains(page.Self, "user=") || strings.Contains(page.Self, "cursor=") {
		t.Fatalf("self = %q, want current filters and no cursor on the first page", page.Self)
	}
}

func TestGetSyncJobsLastPageHasNoNext(t *testing.T) {
	for _, tc := range []struct {
		name string
		page app.SyncJobPage
	}{
		{name: "non-empty last page", page: app.SyncJobPage{Items: []app.SyncJob{
			{ID: syncJobTestJobID, UserID: syncJobTestUserID, Kind: "MANUAL", Status: "SUCCEEDED"},
		}}},
		{name: "empty page", page: app.SyncJobPage{Items: []app.SyncJob{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, err := newSyncJobHandler(&stubSyncJobs{listPage: tc.page}).GetSyncJobs(
				studentContext(syncJobTestUserID), privateapi.GetSyncJobsRequestObject{})
			if err != nil {
				t.Fatalf("GetSyncJobs: %v", err)
			}
			body, ok := response.(privateapi.GetSyncJobs200JSONResponse)
			if !ok {
				t.Fatalf("response = %T, want GetSyncJobs200JSONResponse", response)
			}
			if privateapi.SyncJobsPage(body).Next != nil {
				t.Fatalf("next = %q, want nil on the last page", *privateapi.SyncJobsPage(body).Next)
			}
		})
	}
}

func TestGetSyncJobsSelfKeepsCurrentCursor(t *testing.T) {
	firstCreated := time.Date(2026, 12, 9, 1, 2, 3, 0, time.UTC)
	jobs := &stubSyncJobs{listPage: app.SyncJobPage{Items: []app.SyncJob{
		{ID: syncJobTestJobID, UserID: syncJobTestUserID, Kind: "MANUAL", Status: "SUCCEEDED", CreatedAt: firstCreated},
	}, HasMore: true}}
	params := privateapi.GetSyncJobsParams{Limit: intPtr(1), Cursor: strPtr(encodeCursor(app.SyncJob{
		ID: syncJobTestJobID, CreatedAt: firstCreated.Add(-time.Hour)}))}
	response, err := newSyncJobHandler(jobs).GetSyncJobs(studentContext(syncJobTestUserID),
		privateapi.GetSyncJobsRequestObject{Params: params})
	if err != nil {
		t.Fatalf("GetSyncJobs: %v", err)
	}
	page := privateapi.SyncJobsPage(response.(privateapi.GetSyncJobs200JSONResponse))
	self, err := url.Parse(page.Self)
	if err != nil || self.Query().Get("cursor") != *params.Cursor {
		t.Fatalf("self = %q, want the current cursor echoed", page.Self)
	}
	if page.Next == nil {
		t.Fatal("next = nil, want a continuation URL")
	}
	next, err := url.Parse(*page.Next)
	if err != nil {
		t.Fatalf("next = %q: %v", *page.Next, err)
	}
	nextCursor, err := decodeCursor(next.Query().Get("cursor"))
	if err != nil || nextCursor.ID != syncJobTestJobID {
		t.Fatalf("next cursor = %+v (%v), want the last row of this page", nextCursor, err)
	}
}

func TestListFilterValidatesUserKeyword(t *testing.T) {
	if _, err := listFilter(privateapi.GetSyncJobsParams{User: strPtr(strings.Repeat("张", 65))}); err == nil {
		t.Fatal("overlong user keyword must be rejected")
	} else if payload := problem.FromError(err); payload.Status != 400 || payload.Code != problem.InvalidArgument {
		t.Fatalf("overlong keyword error = %d/%s, want 400/INVALID_ARGUMENT", payload.Status, payload.Code)
	}
	if _, err := listFilter(privateapi.GetSyncJobsParams{User: strPtr("张\n三")}); err == nil {
		t.Fatal("control character in user keyword must be rejected")
	}
	filter, err := listFilter(privateapi.GetSyncJobsParams{User: strPtr("  张三  ")})
	if err != nil || filter.UserKeyword == nil || *filter.UserKeyword != "张三" {
		t.Fatalf("trimmed keyword filter = %+v (%v), want 张三", filter, err)
	}
	filter, err = listFilter(privateapi.GetSyncJobsParams{User: strPtr("   ")})
	if err != nil || filter.UserKeyword != nil {
		t.Fatalf("blank keyword filter = %+v (%v), want no keyword", filter, err)
	}
	if _, err := listFilter(privateapi.GetSyncJobsParams{Cursor: strPtr(strings.Repeat("a", 513))}); err == nil {
		t.Fatal("overlong cursor must be rejected")
	}
}

func TestSyncJobDTOIncludesIdentity(t *testing.T) {
	job := app.SyncJob{ID: syncJobTestJobID, UserID: syncJobTestUserID, Username: "alice", Name: "张三",
		Kind: "MANUAL", Status: "SUCCEEDED"}
	dto := syncJobDTO(job)
	if dto.Username != "alice" || dto.Name != "张三" {
		t.Fatalf("dto identity = %q/%q, want alice/张三", dto.Username, dto.Name)
	}
	if dto.UserId != openapi_types.UUID(uuid.MustParse(syncJobTestUserID)) {
		t.Fatalf("dto user_id = %v", dto.UserId)
	}
}

// TestGetSyncJobsNextKeepsRequestedKeyword pins the filter value in next: the
// trimmed request keyword (a substring match), not the resolved user's full name.
func TestGetSyncJobsNextKeepsRequestedKeyword(t *testing.T) {
	created := time.Date(2026, 12, 9, 1, 2, 3, 0, time.UTC)
	jobs := &stubSyncJobs{listPage: app.SyncJobPage{Items: []app.SyncJob{
		{ID: syncJobTestJobID, UserID: syncJobTestUserID, Kind: "MANUAL", Status: "FAILED", CreatedAt: created},
	}, HasMore: true}}
	status := privateapi.SyncJobStatusFAILED
	response, err := newSyncJobHandler(jobs).GetSyncJobs(studentContext(syncJobTestUserID),
		privateapi.GetSyncJobsRequestObject{Params: privateapi.GetSyncJobsParams{
			Limit: intPtr(1), Status: &status, User: strPtr(" 无关学生 "),
		}})
	if err != nil {
		t.Fatalf("GetSyncJobs: %v", err)
	}
	page := privateapi.SyncJobsPage(response.(privateapi.GetSyncJobs200JSONResponse))
	if page.Next == nil {
		t.Fatal("next = nil, want a continuation URL")
	}
	parsed, err := url.Parse(*page.Next)
	if err != nil {
		t.Fatalf("next = %q: %v", *page.Next, err)
	}
	if got := parsed.Query().Get("user"); got != "无关学生" {
		t.Fatalf("next user = %q, want the trimmed requested keyword 无关学生 (next=%s)", got, *page.Next)
	}
}
