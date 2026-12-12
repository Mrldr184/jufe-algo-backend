package contract_test

// 独立验证（t6）· 文化硬删除与名单单条新增的契约门禁，不需要 PostgreSQL。
//
// 期望来源（只读契约，不 import 产品实现）：
//   - api/openapi/private.yaml 的 operationId：deleteCultureArticle / postRosterStudent；
//   - 00 §5.1（problem+json）、§5.3（错误码字典）；
//   - 08 §2.13-6（硬删除：204、confirm_title 不符 422、重复删 404、**无 409**）；
//   - 08 §2.4（POST /api/roster-students：201、400/403/409/422，名单写入仅 ADMIN）；
//   - 01b §6/§7 的删除口径（与 deleteTask 相同的 confirm_title 形状）。
//
// 每条断言都双向：合法样本必须过 schema；反向变异（缺必填/多字段/错格式）必须被拒。

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"jufe-algo/test/contractkit"
)

// requireRequiredMembers asserts the exact required set of an object schema.
func requireRequiredMembers(t *testing.T, label string, schema *openapi3.Schema, want ...string) {
	t.Helper()
	got := make(map[string]bool, len(schema.Required))
	for _, member := range schema.Required {
		got[member] = true
	}
	for _, member := range want {
		if !got[member] {
			t.Errorf("%s must require %q (required: %v)", label, member, schema.Required)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%s required members = %v, want exactly %v", label, schema.Required, want)
	}
}

// requireNoStatus asserts a status is not declared (a removed 409 must stay removed).
func requireNoStatus(t *testing.T, operationID string, op *openapi3.Operation, status int) {
	t.Helper()
	if response := op.Responses.Status(status); response != nil {
		t.Errorf("%s must not declare status %d (declared: %v)", operationID, status, op.Responses.Map())
	}
}

// TestDeleteCultureArticleHardDeleteContract pins DELETE /api/culture/articles/{id}.
func TestDeleteCultureArticleHardDeleteContract(t *testing.T) {
	doc := privateSpec(t)
	op := qaOperation(t, doc, "deleteCultureArticle", http.MethodDelete, "/api/culture/articles/{id}")

	// 闭集：204 成功 + 400（保留的通用 bad request）/401/403/404（重复删）/422（标题缺失或不等）。
	qaRequireStatuses(t, "deleteCultureArticle", op, "204", "400", "401", "403", "404", "422")
	qaRequireNoContent(t, "deleteCultureArticle", op, http.StatusNoContent)
	requireNoStatus(t, "deleteCultureArticle", op, http.StatusConflict)
	requireNoStatus(t, "deleteCultureArticle", op, http.StatusOK)

	// confirm_title 在契约里是**可选**参数（过渡期不新增必填参数，oasdiff 不把新增必填当兼容），
	// 但服务端语义是强制的：缺失与不一致都返回 422，见
	// test/w5/hard_delete_roster_create_integration_test.go 的缺参用例。
	confirm := qaParameter(t, doc, "deleteCultureArticle", "query", "confirm_title")
	if confirm.Required {
		t.Error("deleteCultureArticle.confirm_title must stay optional in the contract (server enforces it: 422)")
	}
	qaRequireStringLimits(t, "deleteCultureArticle", "confirm_title", confirm, 1, 200)
	qaRequireCSRF(t, doc, "deleteCultureArticle")

	// 路径参数 id 仍是 uuid。
	idParam := qaParameter(t, doc, "deleteCultureArticle", "path", "id")
	if idParam.Schema == nil || idParam.Schema.Value == nil || idParam.Schema.Value.Format != "uuid" {
		t.Error("deleteCultureArticle.id must stay a uuid path parameter")
	}

	// 错误码与 problem+json：403 不泄露标题、404 重复删除、422 标题不符、400 缺参数。
	qaRequireProblemSample(t, doc, "deleteCultureArticle", http.StatusForbidden, "PERMISSION_DENIED")
	qaRequireProblemSample(t, doc, "deleteCultureArticle", http.StatusNotFound, "NOT_FOUND")
	qaRequireProblemSample(t, doc, "deleteCultureArticle", http.StatusUnprocessableEntity, "UNPROCESSABLE")
	qaRequireProblemSample(t, doc, "deleteCultureArticle", http.StatusBadRequest, "INVALID_ARGUMENT")

	// 反向：204 的响应没有 body；带 body 的 204 必须被拒。
	if err := contractkit.CheckResponse(doc, "deleteCultureArticle", http.StatusNoContent,
		http.Header{"Content-Type": []string{"application/json"}}, []byte(`{"id":"x"}`)); err == nil {
		t.Error("a 204 carrying a JSON body must be rejected by the contract")
	}
}

// TestPostRosterStudentContract pins POST /api/roster-students (08 §2.4).
func TestPostRosterStudentContract(t *testing.T) {
	doc := privateSpec(t)
	op := qaOperation(t, doc, "postRosterStudent", http.MethodPost, "/api/roster-students")

	// 闭集：201 成功 + 400（请求体/学号格式）+ 401/403（名单写入仅 ADMIN）
	// + 409（学号已在名单，不做 upsert）+ 422（班级缺失/归档/类型不符/两列同 null）。
	qaRequireStatuses(t, "postRosterStudent", op, "201", "400", "401", "403", "409", "422")
	requireNoStatus(t, "postRosterStudent", op, http.StatusOK)
	requireNoStatus(t, "postRosterStudent", op, http.StatusNoContent)
	qaRequireCSRF(t, doc, "postRosterStudent")

	schema := qaJSONRequestSchema(t, "postRosterStudent", op)
	for _, member := range []string{"student_id", "name", "college", "major", "admin_class_id", "elective_class_id"} {
		if _, ok := schema.Properties[member]; !ok {
			t.Errorf("RosterStudentCreateRequest.%s missing", member)
		}
	}
	// 必填四件套：student_id/name/college/major；两个班级列可省略（都省略 = 422 由规则产生）。
	requireRequiredMembers(t, "RosterStudentCreateRequest", schema,
		"student_id", "name", "college", "major")

	if studentID := schema.Properties["student_id"].Value; studentID.Pattern != `^[0-9]{10}$` {
		t.Errorf("student_id.pattern = %q, want the 10-digit pattern", studentID.Pattern)
	}
	if name := schema.Properties["name"].Value; name.MinLength != 1 || name.MaxLength == nil || *name.MaxLength != 64 {
		t.Errorf("name length = %d..%v, want 1..64", name.MinLength, name.MaxLength)
	}
	for _, field := range []string{"college", "major"} {
		if prop := schema.Properties[field].Value; prop.MaxLength == nil || *prop.MaxLength != 128 {
			t.Errorf("%s.maxLength = %v, want 128", field, prop.MaxLength)
		}
	}
	// 两个班级列可各自为 null，但类型仍是 uuid。
	for _, field := range []string{"admin_class_id", "elective_class_id"} {
		prop := schema.Properties[field].Value
		if prop.Format != "uuid" {
			t.Errorf("%s.format = %q, want uuid", field, prop.Format)
		}
		hasNull := false
		for _, typ := range prop.Type.Slice() {
			if typ == "null" {
				hasNull = true
			}
		}
		if !hasNull {
			t.Errorf("%s must accept null (类型 %v)", field, prop.Type)
		}
	}

	// 合法样本：两个班级列；只给一个；两列都省略（422 由业务规则产生，不是 schema）。
	adminClass := "0192f0c4-7a3b-7c4d-8e9f-00000000c001"
	electiveClass := "0192f0c4-7a3b-7c4d-8e9f-00000000c002"
	qaRequireSchemaAccepts(t, schema, "a row with both class columns",
		fmt.Sprintf(`{"student_id":"2205900001","name":"张三","college":"信息学院","major":"计算机","admin_class_id":%q,"elective_class_id":%q}`, adminClass, electiveClass))
	qaRequireSchemaAccepts(t, schema, "a row with only the elective class",
		fmt.Sprintf(`{"student_id":"2205900001","name":"张三","college":"","major":"","admin_class_id":null,"elective_class_id":%q}`, electiveClass))
	qaRequireSchemaAccepts(t, schema, "a row omitting both class columns (422 comes from the rule)",
		`{"student_id":"2205900001","name":"张三","college":"","major":""}`)

	// 反向：缺必填、未知成员、错学号格式、空姓名都必须被拒。
	qaRequireSchemaRejects(t, schema, "a row without student_id",
		`{"name":"张三","college":"","major":"","admin_class_id":null,"elective_class_id":null}`)
	qaRequireSchemaRejects(t, schema, "a row without college",
		`{"student_id":"2205900001","name":"张三","major":"","admin_class_id":null,"elective_class_id":null}`)
	qaRequireSchemaRejects(t, schema, "an undeclared member",
		`{"student_id":"2205900001","name":"张三","college":"","major":"","admin_class_id":null,"elective_class_id":null,"claimed":true}`)
	qaRequireSchemaRejects(t, schema, "a 9-digit student_id",
		`{"student_id":"220590000","name":"张三","college":"","major":"","admin_class_id":null,"elective_class_id":null}`)
	qaRequireSchemaRejects(t, schema, "a non-numeric student_id",
		`{"student_id":"22059000ab","name":"张三","college":"","major":"","admin_class_id":null,"elective_class_id":null}`)
	qaRequireSchemaRejects(t, schema, "an empty name",
		`{"student_id":"2205900001","name":"","college":"","major":"","admin_class_id":null,"elective_class_id":null}`)

	// 201 响应：与 PUT 相同的 RosterStudent（含 claimed/account 投影）。
	jsonHeader := http.Header{"Content-Type": []string{"application/json"}}
	if err := contractkit.CheckResponse(doc, "postRosterStudent", http.StatusCreated, jsonHeader, []byte(rosterStudentSample)); err != nil {
		t.Fatalf("postRosterStudent 201 sample violates RosterStudent: %v", err)
	}
	if err := contractkit.CheckResponse(doc, "postRosterStudent", http.StatusCreated, jsonHeader,
		qaDropMember(t, rosterStudentSample, "claimed")); err == nil {
		t.Error("a RosterStudent without claimed must be rejected (201 mirrors PUT)")
	}

	// 错误响应：problem+json + 稳定错误码。
	qaRequireProblemSample(t, doc, "postRosterStudent", http.StatusBadRequest, "INVALID_ARGUMENT")
	qaRequireProblemSample(t, doc, "postRosterStudent", http.StatusForbidden, "PERMISSION_DENIED")
	qaRequireProblemSample(t, doc, "postRosterStudent", http.StatusConflict, "ALREADY_EXISTS")
	qaRequireProblemSample(t, doc, "postRosterStudent", http.StatusUnprocessableEntity, "UNPROCESSABLE")

	// 反向：409 用 FAILED_PRECONDITION 也“能过 problem schema”，但码字典要求
	// 学号重复是 ALREADY_EXISTS（00 §5.3）。
	body := []byte(`{"type":"about:blank","title":"Conflict","status":409,"detail":"dup","instance":"/api/roster-students","code":"FAILED_PRECONDITION","trace_id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab"}`)
	if err := contractkit.CheckProblem(doc, "postRosterStudent", http.StatusConflict,
		http.Header{"Content-Type": []string{"application/problem+json"}}, body, "ALREADY_EXISTS"); err == nil {
		t.Error("postRosterStudent 409 must use ALREADY_EXISTS, not FAILED_PRECONDITION")
	}
}

// TestNewCultureRosterOperationsReachableFromRoot pins that both operations are in
// the merged root document (a path item missing from root.yaml silently vanishes
// from the generated server).
func TestNewCultureRosterOperationsReachableFromRoot(t *testing.T) {
	doc := spec(t)
	for _, operationID := range []string{"deleteCultureArticle", "postRosterStudent"} {
		ref, err := contractkit.FindOperation(doc, operationID)
		if err != nil {
			t.Errorf("root contract does not expose %s: %v", operationID, err)
			continue
		}
		if operationID == "postRosterStudent" && (ref.Method != http.MethodPost || ref.Path != "/api/roster-students") {
			t.Errorf("postRosterStudent = %s %s", ref.Method, ref.Path)
		}
		if operationID == "deleteCultureArticle" && (ref.Method != http.MethodDelete || ref.Path != "/api/culture/articles/{id}") {
			t.Errorf("deleteCultureArticle = %s %s", ref.Method, ref.Path)
		}
	}
}

// TestDeleteCultureArticle204HasNoStrayBody guards the 204 rendering path: the
// generated response object carries no JSON body, so an empty body is the only
// contract-valid shape.
func TestDeleteCultureArticle204HasNoStrayBody(t *testing.T) {
	doc := privateSpec(t)
	if err := contractkit.CheckResponse(doc, "deleteCultureArticle", http.StatusNoContent, http.Header{}, []byte{}); err != nil {
		t.Fatalf("empty 204 violates the contract: %v", err)
	}
	// problem+json 的 204 也必须是空体。
	if err := contractkit.CheckResponse(doc, "deleteCultureArticle", http.StatusNoContent,
		http.Header{"Content-Type": []string{"application/problem+json"}}, []byte{}); err != nil {
		t.Fatalf("204 with a problem content-type but no body violates the contract: %v", err)
	}
}
