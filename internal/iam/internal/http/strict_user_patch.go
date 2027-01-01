package http

// Strict request guard for the private JSON surface.
//
// oapi-codegen's runtime body binder follows encoding/json and silently ignores
// unknown members, so "additionalProperties: false" alone does not reject a
// request that still carries a removed field. This guard closes that gap for
// PATCH /api/users/{id}: name/email are gone from UserPatchRequest, and sending
// them (or any other undeclared member) is a malformed request → 400
// INVALID_ARGUMENT (《接口怎么走》 / 02 口径 Q-B2).

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"jufe-algo/internal/platform/problem"
)

// userPatchFields is the complete UserPatchRequest property set.
var userPatchFields = map[string]bool{
	"username": true, "role": true, "status": true, "student_id": true,
}

// StrictUserPatch rejects undeclared members of PATCH /api/users/{id} before the
// generated decoder runs. It wraps the merged private handler tree, so it sees
// every route and lets everything except its own pass through untouched.
func (h *PrivateHandler) StrictUserPatch(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || !isUserResourcePath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			problem.Write(w, r, problem.FromError(problem.ErrInvalid("请求体读取失败。")))
			return
		}
		// Restore the body for the generated decoder (large bodies keep the tail).
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), r.Body))
		var fields map[string]json.RawMessage
		if len(body) > 0 && json.Unmarshal(body, &fields) == nil {
			for name := range fields {
				if !userPatchFields[name] {
					problem.Write(w, r, problem.FromError(problem.ErrInvalid("请求包含未知字段："+name)))
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// isUserResourcePath reports /api/users/{id} (exactly one segment after users).
func isUserResourcePath(path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/users/")
	if !ok || rest == "" {
		return false
	}
	return !strings.Contains(rest, "/")
}
