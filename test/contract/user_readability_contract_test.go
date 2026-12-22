package contract_test

// L4: 相邻用户可读性字段契约——Task.creator_name、OperationLog.target_name /
// getOperationLogs.actor 姓名关键词、SystemConfig(K).updated_by_name/username。

import (
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestTaskCreatorNameContract(t *testing.T) {
	doc := privateSpec(t)
	task := schemaOf(t, doc, "Task")
	requireProperties(t, task, "Task", []string{"creator_id", "creator_name"})
	for _, field := range task.Required {
		if field == "creator_name" {
			t.Fatal("creator_name must stay optional for rolling compatibility")
		}
	}
	schema := task.Properties["creator_name"].Value
	if schema == nil || schema.Type == nil || !schema.Type.Is("string") {
		t.Fatal("Task.creator_name must be a string")
	}
	if schema.MaxLength == nil || *schema.MaxLength != 64 {
		t.Fatal("Task.creator_name must declare maxLength 64")
	}
	if task.AdditionalProperties.Has != nil && *task.AdditionalProperties.Has {
		t.Fatal("Task must keep additionalProperties: false")
	}
}

func TestOperationLogUserReadabilityContract(t *testing.T) {
	doc := privateSpec(t)
	log := schemaOf(t, doc, "OperationLog")
	requireRequired(t, log, "OperationLog", []string{"actor_id", "actor_name", "target_type", "target_id"})
	requireProperties(t, log, "OperationLog", []string{"actor_name", "target_id", "target_name"})
	schema := log.Properties["target_name"].Value
	if !schemaHasTypes(schema, "string", "null") {
		t.Fatal("OperationLog.target_name must be string|null")
	}
	if schema.MaxLength == nil || *schema.MaxLength != 64 {
		t.Fatal("OperationLog.target_name must declare maxLength 64")
	}

	pathItem := doc.Paths.Find("/api/operation-logs")
	if pathItem == nil || pathItem.Get == nil {
		t.Fatal("GET /api/operation-logs missing")
	}
	params := map[string]*openapi3.Parameter{}
	for _, ref := range pathItem.Get.Parameters {
		if ref.Value != nil {
			params[ref.Value.Name] = ref.Value
		}
	}
	for _, name := range []string{"actor_id", "actor"} {
		if params[name] == nil {
			t.Fatalf("getOperationLogs missing query parameter %q", name)
		}
	}
	actor := params["actor"].Schema.Value
	if actor == nil || actor.MaxLength == nil || *actor.MaxLength != 64 {
		t.Fatal("actor keyword filter must declare maxLength 64")
	}
	for _, needle := range []string{"姓名或用户名", "不区分大小写", "包含匹配", "400"} {
		if !strings.Contains(params["actor"].Description, needle) {
			t.Fatalf("actor filter description missing %q: %s", needle, params["actor"].Description)
		}
	}
	if !strings.Contains(pathItem.Get.Description, "target_name") {
		t.Fatal("getOperationLogs description must document target_name")
	}
}

func TestSystemConfigIdentityContract(t *testing.T) {
	doc := privateSpec(t)
	for _, name := range []string{"SystemConfigKey", "SystemConfig"} {
		schema := schemaOf(t, doc, name)
		requireProperties(t, schema, name, []string{"updated_by", "updated_by_name", "updated_by_username"})
		for _, field := range []string{"updated_by_name", "updated_by_username"} {
			prop := schema.Properties[field].Value
			if !schemaHasTypes(prop, "string", "null") {
				t.Fatalf("%s.%s must be string|null", name, field)
			}
			for _, required := range schema.Required {
				if required == field {
					t.Fatalf("%s.%s must stay optional", name, field)
				}
			}
		}
	}
	if doc.Paths.Find("/api/system-configs") == nil || doc.Paths.Find("/api/system-configs/{key}") == nil {
		t.Fatal("system config paths missing")
	}
}

func TestUserReadabilityResponseExamplesMatchSchema(t *testing.T) {
	doc := privateSpec(t)
	logPage := `{
  "items": [{
    "id": "0192f0c4-7a3b-7c4d-8e9f-000000000101",
    "actor_id": "0192f0c4-7a3b-7c4d-8e9f-000000000001",
    "actor_name": "旧快照",
    "actor_role": "ADMIN",
    "action": "iam.profile.update",
    "target_type": "user",
    "target_id": "0192f0c4-7a3b-7c4d-8e9f-000000000002",
    "target_name": "李四",
    "detail": {},
    "request_id": "req-1",
    "created_at": "2026-12-09T01:00:00Z"
  }],
  "self": "/api/operation-logs?limit=20",
  "first": "/api/operation-logs?limit=20",
  "prev": null,
  "next": "/api/operation-logs?limit=20&cursor=abc",
  "last": null
}`
	if err := checkBody(doc, "getOperationLogs", logPage); err != nil {
		t.Fatalf("valid operation log page rejected: %v", err)
	}
	withoutTargetName := strings.Replace(logPage, `"target_name": "李四",`, "", 1)
	if err := checkBody(doc, "getOperationLogs", withoutTargetName); err != nil {
		t.Fatalf("optional target_name omitted must stay valid: %v", err)
	}
	extra := strings.Replace(logPage, `"target_name": "李四",`, `"target_name": "李四", "extra": 1,`, 1)
	if err := checkBody(doc, "getOperationLogs", extra); err == nil {
		t.Fatal("operation log extra property must be rejected")
	}

	configList := `[{
  "key": "feature.demo.flag",
  "updated_at": "2026-12-09T01:00:00Z",
  "updated_by": "0192f0c4-7a3b-7c4d-8e9f-000000000001",
  "updated_by_name": "管理员甲",
  "updated_by_username": "admin_a"
}]`
	if err := checkBody(doc, "getSystemConfigs", configList); err != nil {
		t.Fatalf("valid system config list rejected: %v", err)
	}
	systemRow := `[{"key":"feature.demo.flag","updated_at":"2026-12-09T01:00:00Z","updated_by":null,"updated_by_name":null,"updated_by_username":null}]`
	if err := checkBody(doc, "getSystemConfigs", systemRow); err != nil {
		t.Fatalf("system-written config with null identity rejected: %v", err)
	}
	configDetail := `{
  "key": "feature.demo.flag",
  "value": {"enabled": true},
  "updated_at": "2026-12-09T01:00:00Z",
  "updated_by": "0192f0c4-7a3b-7c4d-8e9f-000000000001",
  "updated_by_name": "管理员甲",
  "updated_by_username": "admin_a"
}`
	if err := checkBody(doc, "getSystemConfig", configDetail); err != nil {
		t.Fatalf("valid system config detail rejected: %v", err)
	}
	badType := strings.Replace(configList, `"updated_by_name": "管理员甲"`, `"updated_by_name": 7`, 1)
	if err := checkBody(doc, "getSystemConfigs", badType); err == nil {
		t.Fatal("numeric updated_by_name must be rejected")
	}
}

// schemaHasTypes checks the OpenAPI 3.1 type array (kin-openapi Types.Is only
// matches single-type schemas).
func schemaHasTypes(schema *openapi3.Schema, want ...string) bool {
	if schema == nil || schema.Type == nil {
		return false
	}
	have := schema.Type.Slice()
	for _, typ := range want {
		if !slices.Contains(have, typ) {
			return false
		}
	}
	return true
}
