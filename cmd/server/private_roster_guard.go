package main

// Strict request guards for the roster JSON writes (08 §2.4).
//
// The runtime body binder follows encoding/json and silently ignores unknown
// members, and a missing required member decodes to its zero value. Both would
// turn a malformed request into a misleading business answer:
//   - PUT /api/roster-students/{id} without admin_class_id/elective_class_id would
//     read as "both classes null" (422) instead of "field missing" (400);
//   - a stale client sending student_id would be silently ignored.
// The contract declares all five members required and no extra ones, so both cases
// are answered 400 INVALID_ARGUMENT before the generated decoder runs.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"jufe-algo/internal/platform/problem"
)

// maxGuardedBody bounds the body a guard buffers (roster writes are tiny).
const maxGuardedBody = 1 << 20

// rosterStudentUpdateFields is the complete RosterStudentUpdateRequest property set.
var rosterStudentUpdateFields = []string{"name", "college", "major", "admin_class_id", "elective_class_id"}

// rosterClearFields is the complete RosterClearRequest property set.
var rosterClearFields = []string{"kind", "class_id", "keyword", "mode", "dry_run"}

// jsonMemberRule is the strict member contract of one JSON endpoint.
type jsonMemberRule struct {
	allowed  map[string]bool
	required []string
}

// rejectUndeclaredRosterFields wraps the merged private handler.
func rejectUndeclaredRosterFields(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rule, matched := rosterBodyRule(r)
		if !matched {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxGuardedBody))
		if err != nil {
			problem.Write(w, r, problem.FromError(problem.ErrInvalid("请求体读取失败。")))
			return
		}
		// Restore the body for the generated decoder.
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), r.Body))
		if err := checkJSONMembers(body, rule); err != nil {
			problem.Write(w, r, problem.FromError(err))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// checkJSONMembers rejects unknown members and missing required ones.
func checkJSONMembers(body []byte, rule jsonMemberRule) error {
	if len(body) == 0 {
		return problem.ErrInvalid("请求体缺失。")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return problem.ErrInvalid("请求体必须是 JSON 对象。")
	}
	for name := range fields {
		if !rule.allowed[name] {
			return problem.ErrInvalid("请求包含未知字段：" + name)
		}
	}
	for _, name := range rule.required {
		if _, ok := fields[name]; !ok {
			return problem.ErrInvalid("请求缺少必填字段：" + name)
		}
	}
	return nil
}

// rosterBodyRule maps the two roster JSON writes to their member contract.
func rosterBodyRule(r *http.Request) (jsonMemberRule, bool) {
	switch {
	case r.Method == http.MethodPut && isRosterStudentPath(r.URL.Path):
		return jsonMemberRule{allowed: fieldSet(rosterStudentUpdateFields),
			required: rosterStudentUpdateFields}, true
	case r.Method == http.MethodPost && r.URL.Path == "/api/roster-clear":
		return jsonMemberRule{allowed: fieldSet(rosterClearFields),
			required: []string{"kind", "mode"}}, true
	default:
		return jsonMemberRule{}, false
	}
}

// isRosterStudentPath reports /api/roster-students/{studentId}.
func isRosterStudentPath(path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/roster-students/")
	if !ok || rest == "" {
		return false
	}
	return !strings.Contains(rest, "/")
}

// fieldSet turns a property list into the allowed-member set.
func fieldSet(names []string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, name := range names {
		out[name] = true
	}
	return out
}
