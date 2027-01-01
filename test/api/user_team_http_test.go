package api_test

// G-new / 《团队》：GET /api/users/{id}/team 的真实链路。
//
// 真实二进制 + 真 PostgreSQL + 真会话：任何登录用户可读；有队返回
// {team:{id,name,role,joined_at}}；无队 team=null；目标不存在/已软删 404；未登录 401。
// 响应只含团队字段，不返回学号/邮箱。

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
)

// getUserTeam performs the lookup as key and returns the raw envelope fields.
func (f *permFixture) getUserTeam(t *testing.T, key, targetID string) map[string]json.RawMessage {
	t.Helper()
	_, payload := f.call(t, key, http.MethodGet, "/api/users/"+targetID+"/team", nil, http.StatusOK, "")
	var body map[string]json.RawMessage
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatalf("decode user team: %v (%s)", err, payload)
	}
	return body
}

// decodeTeamObject decodes the team member of a lookup response (nil when null).
func decodeTeamObject(t *testing.T, body map[string]json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	raw, ok := body["team"]
	if !ok {
		t.Fatalf("response has no team member: %v", body)
	}
	if string(raw) == "null" {
		return nil
	}
	var team map[string]json.RawMessage
	if err := json.Unmarshal(raw, &team); err != nil {
		t.Fatalf("decode team object: %v (%s)", err, raw)
	}
	return team
}

// jsonStringField decodes one string member.
func jsonStringField(t *testing.T, team map[string]json.RawMessage, field string) string {
	t.Helper()
	raw, ok := team[field]
	if !ok {
		t.Fatalf("team object missing %q: %v", field, team)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("decode team.%s: %v (%s)", field, err, raw)
	}
	return value
}

func TestUserTeamLookup(t *testing.T) {
	f := newPermFixture(t)

	t.Run("leader and member see the right role", func(t *testing.T) {
		// 任意登录用户（other）都能查别人的团队（队名属公开字段）。
		leader := decodeTeamObject(t, f.getUserTeam(t, "other", f.users.leader))
		if leader == nil {
			t.Fatalf("leader has no team")
		}
		if jsonStringField(t, leader, "id") != f.leaderTeamID || jsonStringField(t, leader, "name") != "Alpha 队" {
			t.Fatalf("leader team = %v, want Alpha 队", leader)
		}
		if role := jsonStringField(t, leader, "role"); role != "LEADER" {
			t.Fatalf("leader role = %q, want LEADER", role)
		}
		if _, err := time.Parse(time.RFC3339, jsonStringField(t, leader, "joined_at")); err != nil {
			t.Fatalf("joined_at is not RFC3339: %v", err)
		}

		member := decodeTeamObject(t, f.getUserTeam(t, "other", f.users.kickee))
		if member == nil || jsonStringField(t, member, "role") != "MEMBER" || jsonStringField(t, member, "id") != f.leaderTeamID {
			t.Fatalf("member team = %v, want Alpha 队/MEMBER", member)
		}
	})

	t.Run("user without a team is null", func(t *testing.T) {
		body := f.getUserTeam(t, "leader", f.users.member)
		raw, ok := body["team"]
		if !ok || string(raw) != "null" {
			t.Fatalf("team = %s, want null; body=%v", raw, body)
		}
	})

	t.Run("unknown or soft-deleted target is 404", func(t *testing.T) {
		f.call(t, "other", http.MethodGet, "/api/users/"+uuid.NewString()+"/team", nil, http.StatusNotFound, "NOT_FOUND")

		// 软删用户：反查必须 404（IAM 目录已隐藏软删行）。
		f.exec(t, "UPDATE iam.users SET deleted_at = now() WHERE id = $1::uuid", f.users.applicant)
		f.call(t, "other", http.MethodGet, "/api/users/"+f.users.applicant+"/team", nil, http.StatusNotFound, "NOT_FOUND")
	})

	t.Run("anonymous is 401", func(t *testing.T) {
		f.call(t, "", http.MethodGet, "/api/users/"+f.users.leader+"/team", nil, http.StatusUnauthorized, "UNAUTHENTICATED")
	})

	t.Run("response carries no student id or email", func(t *testing.T) {
		team := decodeTeamObject(t, f.getUserTeam(t, "other", f.users.leader))
		allowed := map[string]bool{"id": true, "name": true, "role": true, "joined_at": true}
		for field := range team {
			if !allowed[field] {
				t.Fatalf("team object leaks field %q: %v", field, team)
			}
		}
		for _, forbidden := range []string{"student_id", "email"} {
			if _, ok := team[forbidden]; ok {
				t.Fatalf("team object contains %q: %v", forbidden, team)
			}
		}
	})
}
