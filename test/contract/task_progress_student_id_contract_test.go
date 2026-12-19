package contract_test

// L4 contract for task progress member student numbers (no PostgreSQL):
// student_id is an optional nullable 10-digit string on TaskProgressMember, and
// getTaskProgress accepts both the staff shape (a value) and the non-staff shape
// (null or omitted) while still rejecting malformed / unexpected fields.

import (
	"net/http"
	"strings"
	"testing"

	"jufe-algo/test/contractkit"
)

const (
	progressTaskID   = "0192f0c4-7a3b-7c4d-8e9f-000000000010"
	progressMemberID = "0192f0c4-7a3b-7c4d-8e9f-000000000020"
	progressItemID   = "0192f0c4-7a3b-7c4d-8e9f-000000000030"
)

// progressMemberSample builds one TaskProgressMember row with the optional
// student_id member inserted verbatim (so null / omitted / malformed can be pinned).
func progressMemberSample(studentIDMember string) string {
	return `{"user_id":"` + progressMemberID + `","username":"s1","name":"张三",` +
		studentIDMember +
		`"class_name":"软件251","team_name":null,"done":1,"total":1,"percent":100,` +
		`"completed":true,"items":[{"item_id":"` + progressItemID + `","done":true,"checked":true}]}`
}

// progressBody wraps members into a complete getTaskProgress 200 response.
func progressBody(members ...string) string {
	return `{"task_id":"` + progressTaskID + `","status":"ACTIVE",` +
		`"totals":{"done":1,"total":1,"percent":100},` +
		`"members":[` + strings.Join(members, ",") + `],` +
		`"from_snapshot":false,"generated_at":"2026-12-18T12:00:00Z"}`
}

// TestTaskProgressMemberStudentIDSchema pins the optional nullable 10-digit shape
// and keeps the rest of TaskProgressMember / TaskProgress required members intact.
func TestTaskProgressMemberStudentIDSchema(t *testing.T) {
	doc := privateSpec(t)
	member := schemaOf(t, doc, "TaskProgressMember")
	prop, ok := member.Properties["student_id"]
	if !ok || prop == nil || prop.Value == nil {
		t.Fatal("TaskProgressMember.student_id missing from the private contract")
	}
	if prop.Value.Type == nil || !prop.Value.Type.Includes("string") || !prop.Value.Type.IncludesNull() {
		t.Fatalf("TaskProgressMember.student_id type = %v, want [string, null]", prop.Value.Type)
	}
	if prop.Value.Pattern != `^[0-9]{10}$` {
		t.Fatalf("TaskProgressMember.student_id pattern = %q, want 10-digit student id", prop.Value.Pattern)
	}
	for _, required := range member.Required {
		if required == "student_id" {
			t.Fatal("TaskProgressMember.student_id must stay optional (non-staff calls may omit/null it)")
		}
	}
	wantRequired := []string{"user_id", "username", "name", "done", "total", "percent", "completed", "items"}
	if len(member.Required) != len(wantRequired) {
		t.Fatalf("TaskProgressMember.required = %v, want %v", member.Required, wantRequired)
	}
	for _, name := range wantRequired {
		if _, ok := member.Properties[name]; !ok {
			t.Errorf("TaskProgressMember.%s missing from the contract", name)
		}
	}
	progress := schemaOf(t, doc, "TaskProgress")
	for _, name := range []string{"task_id", "status", "totals", "members", "from_snapshot", "generated_at"} {
		if _, ok := progress.Properties[name]; !ok {
			t.Errorf("TaskProgress.%s missing from the contract", name)
		}
	}
}

// TestGetTaskProgressStudentIDResponse pins the API-level serialization contract:
// staff values, non-staff null/omission are accepted; wrong types, malformed
// numbers and extra fields (email) are rejected by the schema.
func TestGetTaskProgressStudentIDResponse(t *testing.T) {
	doc := privateSpec(t)
	valid := []struct {
		name   string
		member string
	}{
		{"staff sees student id", progressMemberSample(`"student_id":"2023123456",`)},
		{"student member gets null", progressMemberSample(`"student_id":null,`)},
		{"student member gets field omitted", progressMemberSample(``)},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkBody(doc, "getTaskProgress", progressBody(tc.member)); err != nil {
				t.Fatalf("valid response rejected: %v", err)
			}
		})
	}

	invalid := []struct {
		name   string
		member string
	}{
		{"number is not a string", progressMemberSample(`"student_id":2023123456,`)},
		{"malformed student id", progressMemberSample(`"student_id":"12345",`)},
		{"email still forbidden", progressMemberSample(`"student_id":"2023123456","email":"a@b.c",`)},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkBody(doc, "getTaskProgress", progressBody(tc.member)); err == nil {
				t.Fatalf("invalid response must be rejected: %s", progressBody(tc.member))
			}
		})
	}

	// Reverse check at the member schema level: the endpoint schema reachable from
	// root/private must actually see the new property.
	header := http.Header{"Content-Type": []string{"application/json"}}
	if err := contractkit.CheckResponse(doc, "getTaskProgress", http.StatusOK, header,
		[]byte(progressBody(progressMemberSample(`"student_id":"2023123456",`)))); err != nil {
		t.Fatalf("getTaskProgress staff response violates response schema: %v", err)
	}
}
