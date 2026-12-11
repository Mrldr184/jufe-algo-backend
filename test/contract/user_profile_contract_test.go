package contract_test

// L4: the user-profile contract after the B-package changes (ADR-023/024/025):
// no email anywhere, detail classes are ClassRef|null, and the patch body only
// accepts username/role/status/student_id.

import (
	"net/http"
	"path/filepath"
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
func TestUserDetailResponseMatchesSpec(t *testing.T) {
	doc := privateSpec(t)
	header := http.Header{"Content-Type": []string{"application/json"}}
	body := []byte(`{"id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab","username":"zhangsan","name":"张三","role":"STUDENT","status":"ACTIVE","student_id":"2202506853","avatar_url":"","admin_class":{"id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ac","name":"软件工程251"},"elective_class":null,"created_at":"2026-01-01T00:00:00Z"}`)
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
