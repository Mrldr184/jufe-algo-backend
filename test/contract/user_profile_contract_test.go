package contract_test

// L4: the user-profile contract after the B-package changes (ADR-023/024/025):
// no email anywhere, detail classes are ClassRef|null, and the patch body only
// accepts username/role/status/student_id.

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"jufe-algo/test/contractkit"
)

// privateSpec loads api/openapi/private.yaml on its own: root.yaml references the
// private file, but only the private document owns the user schemas we inspect.
func privateSpec(t *testing.T) *openapi3.T {
	t.Helper()
	root, err := contractkit.SpecPath()
	if err != nil {
		t.Fatalf("locate contract: %v", err)
	}
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(filepath.Join(filepath.Dir(root), "private.yaml"))
	if err != nil {
		t.Fatalf("load private.yaml: %v", err)
	}
	if err := doc.Validate(loader.Context); err != nil {
		t.Fatalf("private.yaml invalid: %v", err)
	}
	return doc
}

func schemaOf(t *testing.T, doc *openapi3.T, name string) *openapi3.Schema {
	t.Helper()
	ref, ok := doc.Components.Schemas[name]
	if !ok || ref.Value == nil {
		t.Fatalf("schema %q missing from the private contract", name)
	}
	return ref.Value
}

// TestUserSchemasDropEmailAndName covers the removed fields.
func TestUserSchemasDropEmailAndName(t *testing.T) {
	doc := privateSpec(t)
	for _, name := range []string{"User", "UserDetail", "UserPatchRequest"} {
		schema := schemaOf(t, doc, name)
		if _, ok := schema.Properties["email"]; ok {
			t.Errorf("%s still declares email; 邮箱列/接口字段应已删除", name)
		}
	}
	patch := schemaOf(t, doc, "UserPatchRequest")
	if _, ok := patch.Properties["name"]; ok {
		t.Error("UserPatchRequest still declares name; 姓名应为只读")
	}
	if _, ok := patch.Properties["username"]; !ok {
		t.Error("UserPatchRequest must declare username (本人自助修改)")
	}
	schemaOf(t, doc, "UserDetail")
}

// TestUserDetailClassRefs covers admin_class/elective_class: required members that
// are either a ClassRef object or null.
func TestUserDetailClassRefs(t *testing.T) {
	doc := privateSpec(t)
	detail := schemaOf(t, doc, "UserDetail")
	for _, field := range []string{"admin_class", "elective_class"} {
		prop, ok := detail.Properties[field]
		if !ok || prop.Value == nil {
			t.Fatalf("UserDetail.%s missing", field)
		}
		if len(prop.Value.OneOf) != 2 {
			t.Errorf("UserDetail.%s must be oneOf [ClassRef, null], got %d branches", field, len(prop.Value.OneOf))
		}
		required := false
		for _, name := range detail.Required {
			if name == field {
				required = true
			}
		}
		if !required {
			t.Errorf("UserDetail.%s must be required (null is the empty value)", field)
		}
	}
	classRef := schemaOf(t, doc, "ClassRef")
	for _, field := range []string{"id", "name"} {
		if _, ok := classRef.Properties[field]; !ok {
			t.Errorf("ClassRef.%s missing", field)
		}
	}
}

// TestUserDetailResponseMatchesSpec validates one realistic response body against
// the generated operation schema (getUser 200 / patchUser 200).
const userDetailExample = `{"id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab","username":"zhangsan","name":"张三","role":"STUDENT","status":"ACTIVE","student_id":"2202506853","avatar_url":"","admin_class":{"id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ac","name":"软件工程251"},"elective_class":null,"created_at":"2026-01-01T00:00:00Z","oj_accounts":[{"platform":"CODEFORCES","username":"Tourist"},{"platform":"ATCODER","username":"chokudai"}]}`

func TestUserDetailResponseMatchesSpec(t *testing.T) {
	doc := privateSpec(t)
	header := http.Header{"Content-Type": []string{"application/json"}}
	body := []byte(userDetailExample)
	if err := contractkit.CheckResponse(doc, "getUser", http.StatusOK, header, body); err != nil {
		t.Fatalf("getUser 200 sample violates UserDetail: %v", err)
	}
	if err := contractkit.CheckResponse(doc, "patchUser", http.StatusOK, header, body); err != nil {
		t.Fatalf("patchUser 200 sample violates UserDetail: %v", err)
	}
	// Reverse verification: dropping a required class member must be rejected.
	missing := []byte(`{"id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab","username":"zhangsan","name":"张三","role":"STUDENT","status":"ACTIVE","student_id":null,"avatar_url":""}`)
	if err := contractkit.CheckResponse(doc, "getUser", http.StatusOK, header, missing); err == nil {
		t.Fatal("UserDetail without admin_class/elective_class must be rejected")
	}
}

// TestUserDetailOjAccountsContract pins the public OJ account list: required,
// never null, and each element exposes only platform + username. Any sync or
// binding detail riding along must fail validation.
func TestUserDetailOjAccountsContract(t *testing.T) {
	doc := privateSpec(t)
	detail := schemaOf(t, doc, "UserDetail")
	requireRequired(t, detail, "UserDetail", []string{"oj_accounts"})
	accounts := detail.Properties["oj_accounts"]
	if accounts == nil || accounts.Value == nil || accounts.Value.Type == nil || !accounts.Value.Type.Is("array") {
		t.Fatal("UserDetail.oj_accounts must be an array")
	}
	if accounts.Value.Items == nil || accounts.Value.Items.Value == nil {
		t.Fatal("UserDetail.oj_accounts must declare its item schema")
	}
	item := schemaOf(t, doc, "UserOJAccount")
	if accounts.Value.Items.Value != item {
		t.Fatal("UserDetail.oj_accounts items must be UserOJAccount")
	}
	requireRequired(t, item, "UserOJAccount", []string{"platform", "username"})
	if len(item.Properties) != 2 {
		t.Fatalf("UserOJAccount must expose exactly platform+username, got %d properties", len(item.Properties))
	}
	if _, ok := item.Properties["platform"]; !ok {
		t.Error("UserOJAccount.platform missing")
	}
	if _, ok := item.Properties["username"]; !ok {
		t.Error("UserOJAccount.username missing")
	}
	if item.AdditionalProperties.Has == nil || *item.AdditionalProperties.Has {
		t.Error("UserOJAccount must forbid additional properties (no sync state or binding version)")
	}
	platform := item.Properties["platform"].Value
	if platform == nil || len(platform.Enum) != 6 {
		t.Errorf("UserOJAccount.platform must be the six-platform enum, got %v", platform)
	}

	header := http.Header{"Content-Type": []string{"application/json"}}
	check := func(name, body string) error {
		t.Helper()
		return contractkit.CheckResponse(doc, "getUser", http.StatusOK, header, []byte(body))
	}
	if err := check("multi-platform", userDetailExample); err != nil {
		t.Fatalf("valid multi-platform oj_accounts rejected: %v", err)
	}
	empty := strings.Replace(userDetailExample,
		`"oj_accounts":[{"platform":"CODEFORCES","username":"Tourist"},{"platform":"ATCODER","username":"chokudai"}]`,
		`"oj_accounts":[]`, 1)
	if err := check("no bindings", empty); err != nil {
		t.Fatalf("empty oj_accounts must be accepted (无绑定是 [] 而非 null): %v", err)
	}
	nullList := strings.Replace(userDetailExample,
		`"oj_accounts":[{"platform":"CODEFORCES","username":"Tourist"},{"platform":"ATCODER","username":"chokudai"}]`,
		`"oj_accounts":null`, 1)
	if err := check("null bindings", nullList); err == nil {
		t.Fatal("oj_accounts:null must be rejected (无绑定返回 [])")
	}
	missing := strings.Replace(userDetailExample,
		`,"oj_accounts":[{"platform":"CODEFORCES","username":"Tourist"},{"platform":"ATCODER","username":"chokudai"}]`,
		` `, 1)
	if missing == userDetailExample {
		t.Fatal("test fixture replacement did not apply")
	}
	if err := check("missing list", missing); err == nil {
		t.Fatal("UserDetail without oj_accounts must be rejected (required)")
	}
	extra := strings.Replace(userDetailExample,
		`"username":"Tourist"`, `"username":"Tourist","binding_version":2,`, 1)
	if err := check("extra element field", extra); err == nil {
		t.Fatal("UserOJAccount with binding_version must be rejected (additionalProperties:false)")
	}
	noUsername := strings.Replace(userDetailExample,
		`{"platform":"CODEFORCES","username":"Tourist"}`, `{"platform":"CODEFORCES"}`, 1)
	if err := check("missing username", noUsername); err == nil {
		t.Fatal("UserOJAccount without username must be rejected")
	}
	badPlatform := strings.Replace(userDetailExample, `"platform":"CODEFORCES"`, `"platform":"OTHER"`, 1)
	if err := check("unknown platform", badPlatform); err == nil {
		t.Fatal("UserOJAccount with an unknown platform must be rejected")
	}
}
