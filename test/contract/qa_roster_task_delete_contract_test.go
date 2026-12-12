package contract_test

// 独立验证（t5）· 名单管理（A 包）与任务硬删除（B 包）的契约门禁，不需要 PostgreSQL。
//
// 期望来源（只读契约，不 import 任何产品代码、不按实现猜）：
//   - api/openapi/private.yaml 的 operationId：getRosterStudents / putRosterStudent /
//     deleteRosterStudent / postRosterClear / deleteTask；
//   - 00 §5.1（problem+json 与游标页六字段）、§5.3（错误码字典）；
//   - 08 §2.4（名单管理：400 缺字段/未知字段、404 学号或班级不存在、409 归档班、422 数据矛盾）；
//   - 01b §6/§7（删除=硬删除：创建者本人或 ADMIN、confirm_title 不符 422、重复删 404、**无 409**）。
//
// 每条断言都双向验证：合法样本必须过 schema；反向变异（缺必填 / 多字段 / 错枚举）必须被拒。
// problem+json 的校验走 contractkit.CheckProblem（RFC 9457 成员 + components/problem.yaml）。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"jufe-algo/test/contractkit"
)

// qaOperation resolves one operationId and pins its method + path.
func qaOperation(t *testing.T, doc *openapi3.T, operationID, method, path string) *openapi3.Operation {
	t.Helper()
	ref, err := contractkit.FindOperation(doc, operationID)
	if err != nil {
		t.Fatalf("operationId %q: %v", operationID, err)
	}
	if ref.Method != method || ref.Path != path {
		t.Fatalf("%s = %s %s, want %s %s", operationID, ref.Method, ref.Path, method, path)
	}
	return ref.Operation
}

// qaRequireStatuses asserts the complete declared status set (order-insensitive).
// A missing status is a contract gap; an extra status is undeclared behaviour.
func qaRequireStatuses(t *testing.T, operationID string, op *openapi3.Operation, want ...string) {
	t.Helper()
	got := make([]string, 0, len(op.Responses.Map()))
	present := make(map[string]bool, len(op.Responses.Map()))
	for status := range op.Responses.Map() {
		got = append(got, status)
		present[status] = true
	}
	expected := make(map[string]bool, len(want))
	for _, status := range want {
		expected[status] = true
		if !present[status] {
			t.Errorf("%s does not declare status %s (declared: %v)", operationID, status, got)
		}
	}
	for _, status := range got {
		if !expected[status] {
			t.Errorf("%s declares an unexpected status %s (declared: %v)", operationID, status, got)
		}
	}
}

// qaPathItem returns the path item for one concrete path (path-level parameters).
func qaPathItem(t *testing.T, doc *openapi3.T, path string) *openapi3.PathItem {
	t.Helper()
	item, ok := doc.Paths.Map()[path]
	if !ok || item == nil {
		t.Fatalf("path %q missing from the contract", path)
	}
	return item
}

// qaParameter resolves one parameter from the operation or its path item.
func qaParameter(t *testing.T, doc *openapi3.T, operationID, in, name string) *openapi3.Parameter {
	t.Helper()
	ref, err := contractkit.FindOperation(doc, operationID)
	if err != nil {
		t.Fatalf("operationId %q: %v", operationID, err)
	}
	match := func(params openapi3.Parameters) *openapi3.Parameter {
		for _, param := range params {
			if param != nil && param.Value != nil && param.Value.In == in && param.Value.Name == name {
				return param.Value
			}
		}
		return nil
	}
	if param := match(ref.Operation.Parameters); param != nil {
		return param
	}
	if param := match(qaPathItem(t, doc, ref.Path).Parameters); param != nil {
		return param
	}
	t.Fatalf("%s does not declare the %s parameter %q", operationID, in, name)
	return nil
}

// qaJSONRequestSchema returns the resolved request body schema of an operation.
func qaJSONRequestSchema(t *testing.T, operationID string, op *openapi3.Operation) *openapi3.Schema {
	t.Helper()
	if op.RequestBody == nil || op.RequestBody.Value == nil {
		t.Fatalf("%s declares no request body", operationID)
	}
	media, ok := op.RequestBody.Value.Content["application/json"]
	if !ok || media.Schema == nil || media.Schema.Value == nil {
		t.Fatalf("%s request body has no application/json schema", operationID)
	}
	return media.Schema.Value
}

// qaVisit validates one raw JSON document against a schema (numbers stay lexemes).
func qaVisit(t *testing.T, schema *openapi3.Schema, raw string) error {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("sample body is not JSON: %v (%s)", err, raw)
	}
	return schema.VisitJSON(value, openapi3.MultiErrors())
}

// qaRequireSchemaAccepts / qaRequireSchemaRejects are the bidirectional gate.
func qaRequireSchemaAccepts(t *testing.T, schema *openapi3.Schema, what, raw string) {
	t.Helper()
	if err := qaVisit(t, schema, raw); err != nil {
		t.Fatalf("%s must be schema-valid: %v (%s)", what, err, raw)
	}
}

func qaRequireSchemaRejects(t *testing.T, schema *openapi3.Schema, what, raw string) {
	t.Helper()
	if err := qaVisit(t, schema, raw); err == nil {
		t.Fatalf("%s must be rejected by the schema: %s", what, raw)
	}
}

// qaProblem builds a conforming RFC 9457 problem body (components/problem.yaml).
func qaProblem(status int, code, detail string) []byte {
	return []byte(fmt.Sprintf(
		`{"type":"about:blank","title":"Problem","status":%d,"detail":%q,"instance":"/api/qa","code":%q,"trace_id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab"}`,
		status, detail, code))
}

// qaRequireProblemSample asserts the operation declares the status with a
// problem+json body and that the body is a conforming RFC 9457 problem.
func qaRequireProblemSample(t *testing.T, doc *openapi3.T, operationID string, status int, code string) {
	t.Helper()
	body := qaProblem(status, code, "detail")
	header := http.Header{"Content-Type": []string{"application/problem+json"}}
	if err := contractkit.CheckResponse(doc, operationID, status, header, body); err != nil {
		t.Fatalf("%s %d sample violates the declared response: %v", operationID, status, err)
	}
	if err := contractkit.CheckProblem(doc, operationID, status, header, body, code); err != nil {
		t.Fatalf("%s %d sample violates RFC 9457: %v", operationID, status, err)
	}
}

// qaRequireNoContent asserts a status is declared without a response body.
func qaRequireNoContent(t *testing.T, operationID string, op *openapi3.Operation, status int) {
	t.Helper()
	response := op.Responses.Status(status)
	if response == nil || response.Value == nil {
		t.Fatalf("%s does not declare status %d", operationID, status)
	}
	if len(response.Value.Content) != 0 {
		t.Fatalf("%s %d must declare no body, got content types %v", operationID, status, response.Value.Content)
	}
}

// qaRequireEnumContains asserts an enum-typed schema accepts the given values.
func qaRequireEnumContains(t *testing.T, label string, schema *openapi3.Schema, want ...string) {
	t.Helper()
	got := make(map[string]bool, len(schema.Enum))
	for _, value := range schema.Enum {
		if text, ok := value.(string); ok {
			got[text] = true
		}
	}
	for _, value := range want {
		if !got[value] {
			t.Errorf("%s enum does not accept %q (enum: %v)", label, value, schema.Enum)
		}
	}
}

// qaRequireCSRF asserts the operation requires the double-submit CSRF header.
func qaRequireCSRF(t *testing.T, doc *openapi3.T, operationID string) {
	t.Helper()
	param := qaParameter(t, doc, operationID, "header", "X-CSRF-Token")
	if !param.Required {
		t.Errorf("%s: X-CSRF-Token must be required (unsafe method, ADR-001)", operationID)
	}
}

// qaRequireStringLimits asserts minLength/maxLength of one parameter schema.
func qaRequireStringLimits(t *testing.T, operationID, paramName string, param *openapi3.Parameter, minLen, maxLen uint64) {
	t.Helper()
	if param.Schema == nil || param.Schema.Value == nil {
		t.Fatalf("%s.%s has no schema", operationID, paramName)
	}
	gotMax := uint64(0)
	if param.Schema.Value.MaxLength != nil {
		gotMax = *param.Schema.Value.MaxLength
	}
	if param.Schema.Value.MinLength != minLen || gotMax != maxLen {
		t.Errorf("%s.%s length limits = %d..%d, want %d..%d",
			operationID, paramName, param.Schema.Value.MinLength, gotMax, minLen, maxLen)
	}
}

// qaDropMember removes one top-level JSON member (reverse verification fixture).
func qaDropMember(t *testing.T, raw, member string) []byte {
	t.Helper()
	var document map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &document); err != nil {
		t.Fatalf("decode sample: %v", err)
	}
	if _, ok := document[member]; !ok {
		t.Fatalf("sample drift: member %q not found", member)
	}
	delete(document, member)
	mutated, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("marshal mutated sample: %v", err)
	}
	return mutated
}

// rosterStudentSample is a contract-shaped roster row (private.yaml#RosterStudent).
const rosterStudentSample = `{
  "student_id": "2205900001",
  "name": "张三",
  "college": "信息学院",
  "major": "计算机科学与技术",
  "admin_class": {"id": "0192f0c4-7a3b-7c4d-8e9f-00000000c001", "name": "软件工程251"},
  "elective_class": null,
  "claimed": true,
  "account": {"id": "0192f0c4-7a3b-7c4d-8e9f-00000000a001", "username": "s20230001"},
  "created_at": "2026-12-01T00:00:00Z",
  "updated_at": "2026-12-02T00:00:00Z"
}`

// rosterPageSample is a cursor page of roster rows (components/page.yaml#Page).
const rosterPageSample = `{
  "items": [` + rosterStudentSample + `],
  "self": "/api/roster-students?limit=20",
  "first": "/api/roster-students?limit=20",
  "prev": null,
  "next": "/api/roster-students?limit=20&cursor=MjIwNTkwMDAwMQ",
  "last": "/api/roster-students?limit=20"
}`

// rosterClearResultSample is one cleanup count set (private.yaml#RosterClearResult).
const rosterClearResultSample = `{
  "scope": {"kind": "ADMIN", "class_id": null, "keyword": "张"},
  "dry_run": false,
  "matched_rows": 3,
  "detached_rows": 2,
  "deleted_rows": 1,
  "memberships_cleared": 2,
  "claimed_rows": 1
}`

// TestQANewOperationsReachableFromRoot pins that the five new operations are part of
// the merged document root.yaml serves (a path added to private.yaml but forgotten in
// root.yaml would silently vanish from the generated server).
func TestQANewOperationsReachableFromRoot(t *testing.T) {
	doc := spec(t)
	for _, operationID := range []string{
		"getRosterStudents", "putRosterStudent", "deleteRosterStudent", "postRosterClear", "deleteTask",
	} {
		if _, err := contractkit.FindOperation(doc, operationID); err != nil {
			t.Errorf("root contract does not expose %s: %v", operationID, err)
		}
	}
}

// TestQADeleteTaskContract pins DELETE /api/tasks/{id} (01b §7).
func TestQADeleteTaskContract(t *testing.T) {
	doc := privateSpec(t)
	op := qaOperation(t, doc, "deleteTask", http.MethodDelete, "/api/tasks/{id}")

	// 闭集：204 成功 + 400/401/403/404/422；**不得声明 409**
	// （01b §7.5：状态、人工确认、进行中导出都不阻塞删除）。
	qaRequireStatuses(t, "deleteTask", op, "204", "400", "401", "403", "404", "422")
	qaRequireNoContent(t, "deleteTask", op, http.StatusNoContent)

	// confirm_title 必填：去首尾空白后必须与标题完全一致（422 由业务规则产生）。
	confirm := qaParameter(t, doc, "deleteTask", "query", "confirm_title")
	if !confirm.Required {
		t.Error("deleteTask.confirm_title must be required (防误触，与解散团队 confirm_name 同口径)")
	}
	qaRequireStringLimits(t, "deleteTask", "confirm_title", confirm, 1, 200)
	qaRequireCSRF(t, doc, "deleteTask")

	// 错误码与 problem+json：403 不泄露标题、404 重复删除、422 标题不符、400 缺参数。
	qaRequireProblemSample(t, doc, "deleteTask", http.StatusForbidden, "PERMISSION_DENIED")
	qaRequireProblemSample(t, doc, "deleteTask", http.StatusNotFound, "NOT_FOUND")
	qaRequireProblemSample(t, doc, "deleteTask", http.StatusUnprocessableEntity, "UNPROCESSABLE")
	qaRequireProblemSample(t, doc, "deleteTask", http.StatusBadRequest, "INVALID_ARGUMENT")

	// 反向：200 未声明（硬删除不返回被删对象）；缺 trace_id 的 problem 必须被拒。
	jsonHeader := http.Header{"Content-Type": []string{"application/json"}}
	if err := contractkit.CheckResponse(doc, "deleteTask", http.StatusOK, jsonHeader, []byte(`{"id":"x"}`)); err == nil {
		t.Error("deleteTask must not declare a 200 response")
	}
	broken := []byte(`{"type":"about:blank","title":"Problem","status":404,"detail":"d","instance":"/api/qa","code":"NOT_FOUND"}`)
	if err := contractkit.CheckProblem(doc, "deleteTask", http.StatusNotFound,
		http.Header{"Content-Type": []string{"application/problem+json"}}, broken, "NOT_FOUND"); err == nil {
		t.Error("a problem body without trace_id must be rejected (00 §5.1 #2)")
	}
}

// TestQAPutRosterStudentContract pins the whole-row replacement body (08 §2.4).
func TestQAPutRosterStudentContract(t *testing.T) {
	doc := privateSpec(t)
	op := qaOperation(t, doc, "putRosterStudent", http.MethodPut, "/api/roster-students/{studentId}")
	qaRequireStatuses(t, "putRosterStudent", op, "200", "400", "401", "403", "404", "422")
	qaRequireCSRF(t, doc, "putRosterStudent")

	// 学号是主键、不可改：路径参数是 10 位数字，请求体里没有 student_id。
	studentID := qaParameter(t, doc, "putRosterStudent", "path", "studentId")
	if !studentID.Required {
		t.Error("putRosterStudent.studentId must be required")
	}
	if studentID.Schema == nil || studentID.Schema.Value == nil || studentID.Schema.Value.Pattern != `^[0-9]{10}$` {
		t.Error("putRosterStudent.studentId must declare the 10-digit pattern")
	}

	schema := qaJSONRequestSchema(t, "putRosterStudent", op)
	for _, member := range []string{"name", "college", "major", "admin_class_id", "elective_class_id"} {
		if _, ok := schema.Properties[member]; !ok {
			t.Errorf("RosterStudentUpdateRequest.%s missing", member)
		}
	}
	if _, ok := schema.Properties["student_id"]; ok {
		t.Error("RosterStudentUpdateRequest must not accept student_id (学号不可改, 08 §2.19-2)")
	}

	valid := `{"name":"张三","college":"信息学院","major":"计算机科学与技术","admin_class_id":"0192f0c4-7a3b-7c4d-8e9f-00000000c001","elective_class_id":null}`
	qaRequireSchemaAccepts(t, schema, "a whole-row replacement body", valid)
	// 两列同为 null 是 **schema 合法 / 业务 422**：契约不能靠 schema 挡住这条规则。
	qaRequireSchemaAccepts(t, schema, "both class columns null (422 comes from the rule, not the schema)",
		`{"name":"张三","college":"","major":"","admin_class_id":null,"elective_class_id":null}`)
	// 反向：学号不可改、必填缺失、空姓名、未知成员都必须被拒。
	qaRequireSchemaRejects(t, schema, "a body carrying student_id",
		`{"name":"张三","college":"","major":"","admin_class_id":"0192f0c4-7a3b-7c4d-8e9f-00000000c001","elective_class_id":null,"student_id":"2205900002"}`)
	qaRequireSchemaRejects(t, schema, "a body missing admin_class_id",
		`{"name":"张三","college":"","major":"","elective_class_id":"0192f0c4-7a3b-7c4d-8e9f-00000000c002"}`)
	qaRequireSchemaRejects(t, schema, "a body with an empty name",
		`{"name":"","college":"","major":"","admin_class_id":null,"elective_class_id":"0192f0c4-7a3b-7c4d-8e9f-00000000c002"}`)
	qaRequireSchemaRejects(t, schema, "a body with an undeclared member",
		`{"name":"张三","college":"","major":"","admin_class_id":null,"elective_class_id":"0192f0c4-7a3b-7c4d-8e9f-00000000c002","claimed":true}`)

	// 200 响应：RosterStudent（含 claimed/account），缺必填必须被拒。
	jsonHeader := http.Header{"Content-Type": []string{"application/json"}}
	if err := contractkit.CheckResponse(doc, "putRosterStudent", http.StatusOK, jsonHeader, []byte(rosterStudentSample)); err != nil {
		t.Fatalf("putRosterStudent 200 sample violates RosterStudent: %v", err)
	}
	if err := contractkit.CheckResponse(doc, "putRosterStudent", http.StatusOK, jsonHeader, qaDropMember(t, rosterStudentSample, "claimed")); err == nil {
		t.Error("RosterStudent without claimed must be rejected (required member)")
	}
	qaRequireProblemSample(t, doc, "putRosterStudent", http.StatusNotFound, "NOT_FOUND")
	qaRequireProblemSample(t, doc, "putRosterStudent", http.StatusUnprocessableEntity, "UNPROCESSABLE")
}

// TestQADeleteRosterStudentContract pins the destructive single-row delete.
func TestQADeleteRosterStudentContract(t *testing.T) {
	doc := privateSpec(t)
	op := qaOperation(t, doc, "deleteRosterStudent", http.MethodDelete, "/api/roster-students/{studentId}")
	qaRequireStatuses(t, "deleteRosterStudent", op, "204", "400", "401", "403", "404")
	qaRequireNoContent(t, "deleteRosterStudent", op, http.StatusNoContent)
	qaRequireCSRF(t, doc, "deleteRosterStudent")
	qaRequireProblemSample(t, doc, "deleteRosterStudent", http.StatusNotFound, "NOT_FOUND")
	qaRequireProblemSample(t, doc, "deleteRosterStudent", http.StatusForbidden, "PERMISSION_DENIED")
}

// TestQAGetRosterStudentsContract pins the admin browse page (08 §2.4).
func TestQAGetRosterStudentsContract(t *testing.T) {
	doc := privateSpec(t)
	op := qaOperation(t, doc, "getRosterStudents", http.MethodGet, "/api/roster-students")
	qaRequireStatuses(t, "getRosterStudents", op, "200", "400", "401", "403", "404", "422")

	kind := qaParameter(t, doc, "getRosterStudents", "query", "kind")
	if kind.Schema == nil || kind.Schema.Value == nil {
		t.Fatal("getRosterStudents.kind has no schema")
	}
	qaRequireEnumContains(t, "getRosterStudents.kind", kind.Schema.Value, "ADMIN", "ELECTIVE")
	classID := qaParameter(t, doc, "getRosterStudents", "query", "class_id")
	if classID.Schema == nil || classID.Schema.Value == nil || classID.Schema.Value.Format != "uuid" {
		t.Error("getRosterStudents.class_id must be a uuid (班级筛选)")
	}
	keyword := qaParameter(t, doc, "getRosterStudents", "query", "keyword")
	qaRequireStringLimits(t, "getRosterStudents", "keyword", keyword, 1, 32)
	// 游标分页：limit/cursor 复用共享参数，页对象六字段由 CheckPage 锁。
	qaParameter(t, doc, "getRosterStudents", "query", "limit")
	qaParameter(t, doc, "getRosterStudents", "query", "cursor")

	jsonHeader := http.Header{"Content-Type": []string{"application/json"}}
	if err := contractkit.CheckResponse(doc, "getRosterStudents", http.StatusOK, jsonHeader, []byte(rosterPageSample)); err != nil {
		t.Fatalf("getRosterStudents 200 sample violates RosterStudentsPage: %v", err)
	}
	if err := contractkit.CheckPage("getRosterStudents", []byte(rosterPageSample)); err != nil {
		t.Fatalf("roster page violates the cursor page contract: %v", err)
	}
	// 反向：缺 link 字段 / 带 total / 行缺 claimed 都必须被拒。
	if err := contractkit.CheckPage("getRosterStudents",
		[]byte(`{"items":[],"first":"/x","prev":null,"next":null,"last":"/x"}`)); err == nil {
		t.Error("a page without self must be rejected (00 §5.1 #5)")
	}
	if err := contractkit.CheckPage("getRosterStudents",
		[]byte(`{"items":[],"self":"/x","first":"/x","prev":null,"next":null,"last":"/x","total":0}`)); err == nil {
		t.Error("a page exposing total must be rejected (cursor pagination only)")
	}
	noClaimed := qaDropMemberFromItem(t, rosterPageSample, "claimed")
	if err := contractkit.CheckResponse(doc, "getRosterStudents", http.StatusOK, jsonHeader, noClaimed); err == nil {
		t.Error("a roster row without claimed must be rejected")
	}
	qaRequireProblemSample(t, doc, "getRosterStudents", http.StatusNotFound, "NOT_FOUND")
	qaRequireProblemSample(t, doc, "getRosterStudents", http.StatusUnprocessableEntity, "UNPROCESSABLE")
}

// qaDropMemberFromItem drops one member from the first item of a JSON page.
func qaDropMemberFromItem(t *testing.T, pageRaw, member string) []byte {
	t.Helper()
	var page map[string]json.RawMessage
	if err := json.Unmarshal([]byte(pageRaw), &page); err != nil {
		t.Fatalf("decode page sample: %v", err)
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(page["items"], &items); err != nil {
		t.Fatalf("decode page items: %v", err)
	}
	if len(items) == 0 {
		t.Fatal("page sample has no items")
	}
	if _, ok := items[0][member]; !ok {
		t.Fatalf("page item drift: member %q not found", member)
	}
	delete(items[0], member)
	encoded, err := json.Marshal(items)
	if err != nil {
		t.Fatalf("marshal mutated items: %v", err)
	}
	page["items"] = encoded
	mutated, err := json.Marshal(page)
	if err != nil {
		t.Fatalf("marshal mutated page: %v", err)
	}
	return mutated
}

// TestQAPostRosterClearContract pins the bulk cleanup (08 §2.4).
func TestQAPostRosterClearContract(t *testing.T) {
	doc := privateSpec(t)
	op := qaOperation(t, doc, "postRosterClear", http.MethodPost, "/api/roster-clear")
	// 409 = 归档班（FAILED_PRECONDITION）；404 = 班级不存在；422 = 类型与 kind 不一致。
	qaRequireStatuses(t, "postRosterClear", op, "200", "400", "401", "403", "404", "409", "422")
	qaRequireCSRF(t, doc, "postRosterClear")

	schema := qaJSONRequestSchema(t, "postRosterClear", op)
	for _, member := range []string{"kind", "class_id", "keyword", "mode", "dry_run"} {
		if _, ok := schema.Properties[member]; !ok {
			t.Errorf("RosterClearRequest.%s missing", member)
		}
	}
	kindSchema := schema.Properties["kind"].Value
	qaRequireEnumContains(t, "RosterClearRequest.kind", kindSchema, "ADMIN", "ELECTIVE")
	if len(kindSchema.Enum) != 2 {
		t.Errorf("RosterClearRequest.kind must be exactly ADMIN/ELECTIVE, got %v", kindSchema.Enum)
	}
	modeSchema := schema.Properties["mode"].Value
	qaRequireEnumContains(t, "RosterClearRequest.mode", modeSchema, "DETACH", "DELETE_ROWS")
	if len(modeSchema.Enum) != 2 {
		t.Errorf("RosterClearRequest.mode must be exactly DETACH/DELETE_ROWS, got %v", modeSchema.Enum)
	}

	qaRequireSchemaAccepts(t, schema, "the minimal scope", `{"kind":"ADMIN","mode":"DETACH"}`)
	qaRequireSchemaAccepts(t, schema, "a scoped dry run",
		`{"kind":"ELECTIVE","mode":"DELETE_ROWS","class_id":"0192f0c4-7a3b-7c4d-8e9f-00000000c002","keyword":"张","dry_run":true}`)
	qaRequireSchemaRejects(t, schema, "a body without mode", `{"kind":"ADMIN"}`)
	qaRequireSchemaRejects(t, schema, "a body without kind", `{"mode":"DETACH"}`)
	qaRequireSchemaRejects(t, schema, "an undeclared member", `{"kind":"ADMIN","mode":"DETACH","scope":"ADMIN"}`)
	qaRequireSchemaRejects(t, schema, "an unknown kind", `{"kind":"ALL","mode":"DETACH"}`)
	qaRequireSchemaRejects(t, schema, "an unknown mode", `{"kind":"ADMIN","mode":"REPLACE"}`)
	// keyword 的长度边界在 schema；「trim 后为空白 → 400」是规则层（08 §2.4），HTTP 级另有断言。
	qaRequireSchemaAccepts(t, schema, "a 32-character keyword",
		`{"kind":"ADMIN","mode":"DETACH","keyword":"01234567890123456789012345678901"}`)
	qaRequireSchemaRejects(t, schema, "a 33-character keyword",
		`{"kind":"ADMIN","mode":"DETACH","keyword":"012345678901234567890123456789012"}`)

	jsonHeader := http.Header{"Content-Type": []string{"application/json"}}
	if err := contractkit.CheckResponse(doc, "postRosterClear", http.StatusOK, jsonHeader, []byte(rosterClearResultSample)); err != nil {
		t.Fatalf("postRosterClear 200 sample violates RosterClearResult: %v", err)
	}
	// 反向：缺计数字段 / scope 缺 kind 都必须被拒（UI 二次确认靠这些数字）。
	if err := contractkit.CheckResponse(doc, "postRosterClear", http.StatusOK, jsonHeader,
		qaDropMember(t, rosterClearResultSample, "memberships_cleared")); err == nil {
		t.Error("RosterClearResult without memberships_cleared must be rejected")
	}
	if err := contractkit.CheckResponse(doc, "postRosterClear", http.StatusOK, jsonHeader,
		[]byte(`{"scope":{"class_id":null},"dry_run":false,"matched_rows":0,"detached_rows":0,"deleted_rows":0,"memberships_cleared":0,"claimed_rows":0}`)); err == nil {
		t.Error("RosterClearScope without kind must be rejected")
	}

	qaRequireProblemSample(t, doc, "postRosterClear", http.StatusConflict, "FAILED_PRECONDITION")
	qaRequireProblemSample(t, doc, "postRosterClear", http.StatusUnprocessableEntity, "UNPROCESSABLE")
	qaRequireProblemSample(t, doc, "postRosterClear", http.StatusNotFound, "NOT_FOUND")
	qaRequireProblemSample(t, doc, "postRosterClear", http.StatusBadRequest, "INVALID_ARGUMENT")
}
