package contract_test

// L4: 同步作业契约——user 姓名/用户名筛选、username/name 响应字段与完整分页 URL。

import (
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

const syncJobsPageExample = `{
  "items": [{
    "id": "0192f0c4-7a3b-7c4d-8e9f-000000000101",
    "user_id": "0192f0c4-7a3b-7c4d-8e9f-000000000001",
    "username": "alice",
    "name": "张三",
    "platform": "CODEFORCES",
    "kind": "MANUAL",
    "status": "FAILED",
    "error_code": "FETCH_TIMEOUT",
    "error_message": "timeout",
    "created_at": "2026-12-09T01:00:00Z",
    "started_at": "2026-12-09T01:00:01Z",
    "finished_at": "2026-12-09T01:00:31Z"
  }],
  "self": "/api/sync-jobs?limit=20",
  "first": "/api/sync-jobs?limit=20",
  "prev": null,
  "next": "/api/sync-jobs?cursor=ZXhwaXJlZC1uZXh0&limit=20&user=%E5%BC%A0%E4%B8%89",
  "last": null
}`

func TestSyncJobsQueryContractDeclaresUserFilter(t *testing.T) {
	doc := privateSpec(t)
	pathItem := doc.Paths.Find("/api/sync-jobs")
	if pathItem == nil || pathItem.Get == nil {
		t.Fatal("GET /api/sync-jobs missing")
	}
	params := make(map[string]*openapi3.Parameter, len(pathItem.Get.Parameters))
	for _, ref := range pathItem.Get.Parameters {
		if ref.Value != nil {
			params[ref.Value.Name] = ref.Value
		}
	}
	for _, name := range []string{"limit", "cursor", "user_id", "user", "status"} {
		if params[name] == nil {
			t.Fatalf("GET /api/sync-jobs missing query parameter %q", name)
		}
	}
	user := params["user"].Schema.Value
	if user == nil || user.Type == nil || !user.Type.Is("string") {
		t.Fatal("user filter must be a string")
	}
	if user.MaxLength == nil || *user.MaxLength != 64 {
		t.Fatal("user filter must declare maxLength 64")
	}
	description := params["user"].Description
	for _, needle := range []string{"姓名或用户名", "不区分大小写", "包含匹配", "400"} {
		if !strings.Contains(description, needle) {
			t.Fatalf("user filter description missing %q: %s", needle, description)
		}
	}
	if !strings.Contains(pathItem.Get.Description, "可直接请求的相对 URL") || !strings.Contains(pathItem.Get.Description, "next") {
		t.Fatalf("getSyncJobs description must document next as a full request URL: %s", pathItem.Get.Description)
	}
}

func TestSyncJobsSchemasDeclareIdentity(t *testing.T) {
	doc := privateSpec(t)
	job := schemaOf(t, doc, "SyncJob")
	requireRequired(t, job, "SyncJob", []string{"id", "user_id", "username", "name", "kind", "status", "created_at"})
	requireProperties(t, job, "SyncJob", []string{"username", "name"})
	if job.AdditionalProperties.Has != nil && *job.AdditionalProperties.Has {
		t.Fatal("SyncJob must forbid additional properties")
	}
	for _, field := range []string{"username", "name"} {
		schema := job.Properties[field].Value
		if schema == nil || schema.Type == nil || !schema.Type.Is("string") {
			t.Fatalf("SyncJob.%s must be a string", field)
		}
	}
	if job.Properties["username"].Value.MaxLength == nil || *job.Properties["username"].Value.MaxLength != 32 {
		t.Fatal("SyncJob.username must declare maxLength 32")
	}
	if job.Properties["name"].Value.MaxLength == nil || *job.Properties["name"].Value.MaxLength != 64 {
		t.Fatal("SyncJob.name must declare maxLength 64")
	}
	page := schemaOf(t, doc, "SyncJobsPage")
	if !strings.Contains(page.Description, "next") || !strings.Contains(page.Description, "URL") {
		t.Fatalf("SyncJobsPage description must document URL links: %s", page.Description)
	}
}

func TestSyncJobsResponsesMatchSchema(t *testing.T) {
	doc := privateSpec(t)
	if err := checkBody(doc, "getSyncJobs", syncJobsPageExample); err != nil {
		t.Fatalf("valid sync jobs page rejected: %v", err)
	}
	lastPage := strings.Replace(syncJobsPageExample,
		`"next": "/api/sync-jobs?cursor=ZXhwaXJlZC1uZXh0&limit=20&user=%E5%BC%A0%E4%B8%89"`,
		`"next": null`, 1)
	if err := checkBody(doc, "getSyncJobs", lastPage); err != nil {
		t.Fatalf("last page with next=null rejected: %v", err)
	}
	mutations := []struct{ name, body string }{
		{"missing username", strings.Replace(syncJobsPageExample, `"username": "alice",`, "", 1)},
		{"missing name", strings.Replace(syncJobsPageExample, `"name": "张三",`, "", 1)},
		{"numeric username", strings.Replace(syncJobsPageExample, `"username": "alice"`, `"username": 7`, 1)},
		{"extra sensitive field", strings.Replace(syncJobsPageExample, `"username": "alice",`, `"username": "alice", "student_id": "2023123456",`, 1)},
		{"numeric next", strings.Replace(syncJobsPageExample, `"next": "/api/sync-jobs?cursor=ZXhwaXJlZC1uZXh0&limit=20&user=%E5%BC%A0%E4%B8%89"`, `"next": 1`, 1)},
	}
	for _, mutation := range mutations {
		if err := checkBody(doc, "getSyncJobs", mutation.body); err == nil {
			t.Errorf("sync jobs page mutation %q must be rejected", mutation.name)
		}
	}
	// Detail responses share the same SyncJob schema.
	jobExample := `{
    "id": "0192f0c4-7a3b-7c4d-8e9f-000000000101",
    "user_id": "0192f0c4-7a3b-7c4d-8e9f-000000000001",
    "username": "",
    "name": "",
    "platform": null,
    "kind": "CRON",
    "status": "SUCCEEDED",
    "error_code": null,
    "error_message": null,
    "created_at": "2026-12-09T01:00:00Z",
    "started_at": null,
    "finished_at": null
  }`
	if err := checkBody(doc, "getSyncJob", jobExample); err != nil {
		t.Fatalf("detail with empty identity for a missing user rejected: %v", err)
	}
}
