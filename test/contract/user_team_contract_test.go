package contract_test

// L4: 用户 → 团队反查（getUserTeam，08 §2.12-7）的契约形状。
//
// 校验 user 团队接口的 schema 与真实样例：team 可为 null；有队时四个字段齐全；
// 响应只描述团队，不包含学号/邮箱。

import (
	"net/http"
	"testing"

	"jufe-algo/test/contractkit"
)

// TestUserTeamSchemas pins UserTeam / UserTeamResponse shape.
func TestUserTeamSchemas(t *testing.T) {
	doc := privateSpec(t)

	team := schemaOf(t, doc, "UserTeam")
	for _, field := range []string{"id", "name", "role", "joined_at"} {
		if _, ok := team.Properties[field]; !ok {
			t.Errorf("UserTeam.%s missing", field)
		}
	}
	required := map[string]bool{}
	for _, name := range team.Required {
		required[name] = true
	}
	for _, field := range []string{"id", "name", "role", "joined_at"} {
		if !required[field] {
			t.Errorf("UserTeam.%s must be required", field)
		}
	}
	if team.AdditionalProperties.Has != nil && *team.AdditionalProperties.Has {
		t.Error("UserTeam must not allow additional properties (no student id/email leak)")
	}
	if role := team.Properties["role"]; role == nil || role.Value == nil || len(role.Value.Enum) == 0 {
		t.Fatal("UserTeam.role must reference the TeamRole enum")
	}

	response := schemaOf(t, doc, "UserTeamResponse")
	if _, ok := response.Properties["team"]; !ok {
		t.Fatal("UserTeamResponse.team missing")
	}
	if len(response.Required) != 1 || response.Required[0] != "team" {
		t.Fatalf("UserTeamResponse.required = %v, want [team]", response.Required)
	}
	teamProp := response.Properties["team"]
	if teamProp == nil || teamProp.Value == nil || len(teamProp.Value.OneOf) != 2 {
		t.Fatalf("UserTeamResponse.team must be oneOf [UserTeam, null]")
	}
}

// TestUserTeamResponseMatchesSpec validates realistic bodies against getUserTeam 200.
func TestUserTeamResponseMatchesSpec(t *testing.T) {
	doc := privateSpec(t)
	header := http.Header{"Content-Type": []string{"application/json"}}

	inTeam := []byte("{\"team\":{\"id\":\"0192f0c4-7a3b-7c4d-8e9f-0123456789ab\",\"name\":\"Alpha\",\"role\":\"LEADER\",\"joined_at\":\"2026-03-10T12:00:00Z\"}}")
	if err := contractkit.CheckResponse(doc, "getUserTeam", http.StatusOK, header, inTeam); err != nil {
		t.Fatalf("getUserTeam 200 with a team violates UserTeamResponse: %v", err)
	}
	withoutTeam := []byte("{\"team\":null}")
	if err := contractkit.CheckResponse(doc, "getUserTeam", http.StatusOK, header, withoutTeam); err != nil {
		t.Fatalf("getUserTeam 200 without a team violates UserTeamResponse: %v", err)
	}

	// 反向验证：缺 joined_at 或角色非法都必须被契约拒绝。
	missingJoinedAt := []byte("{\"team\":{\"id\":\"0192f0c4-7a3b-7c4d-8e9f-0123456789ab\",\"name\":\"Alpha\",\"role\":\"LEADER\"}}")
	if err := contractkit.CheckResponse(doc, "getUserTeam", http.StatusOK, header, missingJoinedAt); err == nil {
		t.Fatal("UserTeam without joined_at must be rejected")
	}
	badRole := []byte("{\"team\":{\"id\":\"0192f0c4-7a3b-7c4d-8e9f-0123456789ab\",\"name\":\"Alpha\",\"role\":\"OWNER\",\"joined_at\":\"2026-03-10T12:00:00Z\"}}")
	if err := contractkit.CheckResponse(doc, "getUserTeam", http.StatusOK, header, badRole); err == nil {
		t.Fatal("UserTeam with an unknown role must be rejected")
	}
}
