package api_test

// W4-12 权限矩阵 HTTP 级 · TEAM（真实路由 + 真 PG + 真 session/CSRF）。
//
// 覆盖 Lead 指定的 TEAM 关键格：
//   POST /api/teams：STUDENT 201 / TEACHER 403 / ADMIN 201
//   POST /api/team-applications：TEACHER 403
//   PATCH /api/team-applications/{id}：leader 200 / 其他学生 403 / ADMIN 200
//   DELETE /api/teams/{id}/members/{uid}：leader 204 / 不能踢组长 409
//   POST /api/teams/{id}/disband：leader 200（confirm_name 对）/ member 403 / ADMIN 200
//   GET /api/team-badge-counts：STUDENT 200 / TEACHER 200（契约值 0/0）/ 匿名 401
//   GET /api/teams/{id}：教师只读 200
//
// 契约来源：api/openapi/private.yaml 的 teams/team-applications/team-badge-counts 描述；
// 08 §0.1、§2.12。

import (
	"encoding/json"
	"net/http"
	"testing"

	"jufe-algo/test/testutil"
)

// TestW4PermissionTeamHTTP 是 TEAM 域的 4 角色 HTTP 权限矩阵。
func TestW4PermissionTeamHTTP(t *testing.T) {
	_ = testutil.RequirePostgres(t, "W4 TEAM 权限矩阵 HTTP")
	f := newW4PermFixture(t)

	var (
		adminTeamID string
		appLeader   string
		appMember   string
	)

	t.Run("T6 create team permissions", func(t *testing.T) {
		// STUDENT → 201。
		studentTeam := f.createTeam(t, "teamCreator", "W4 Student Team")
		if studentTeam == "" {
			t.Fatal("student team id empty")
		}
		// TEACHER → 403。
		resp, payload := f.doAs(t, "teacher", http.MethodPost, "/api/teams", map[string]any{"name": "W4 Teacher Team"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		// ADMIN → 201；随后补一个普通成员，供解散用例验证「成员 disband 403」。
		adminTeamID = f.createTeam(t, "admin", "W4 Admin Team")
		f.exec(t, "INSERT INTO team.team_members (team_id, user_id, role) VALUES ($1::uuid,$2::uuid,'MEMBER')",
			adminTeamID, f.users.other)
	})

	t.Run("T7 application review permissions", func(t *testing.T) {
		// TEACHER 申请入队 → 403。
		resp, payload := f.doAs(t, "teacher", http.MethodPost, "/api/team-applications",
			map[string]any{"team_id": f.leaderTeamID, "reason": "教师只读"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// 申请人 → 201；leader 审批 → 200。
		resp, payload = f.doAs(t, "applicant", http.MethodPost, "/api/team-applications",
			map[string]any{"team_id": f.leaderTeamID, "reason": "想加入"})
		requireW4Status(t, resp, payload, http.StatusCreated)
		appLeader = decodeW4ID(t, payload)
		resp, payload = f.doAs(t, "leader", http.MethodPatch, "/api/team-applications/"+appLeader,
			map[string]any{"decision": "APPROVE"})
		requireW4Status(t, resp, payload, http.StatusOK)

		// 另一学生申请 → 201；其他学生审批 → 403；管理员审批 → 200。
		resp, payload = f.doAs(t, "member", http.MethodPost, "/api/team-applications",
			map[string]any{"team_id": f.leaderTeamID, "reason": "也想加入"})
		requireW4Status(t, resp, payload, http.StatusCreated)
		appMember = decodeW4ID(t, payload)
		resp, payload = f.doAs(t, "other", http.MethodPatch, "/api/team-applications/"+appMember,
			map[string]any{"decision": "APPROVE"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAs(t, "admin", http.MethodPatch, "/api/team-applications/"+appMember,
			map[string]any{"decision": "APPROVE"})
		requireW4Status(t, resp, payload, http.StatusOK)

		// 审批后状态确实是 APPROVED（排除「200 但没落库」）。
		var application struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(payload, &application); err != nil || application.Status != "APPROVED" {
			t.Fatalf("approved application = %s (%v)", payload, err)
		}
	})

	t.Run("T8 kick member permissions", func(t *testing.T) {
		// leader 踢普通成员 → 204。
		resp, payload := f.doAs(t, "leader", http.MethodDelete,
			"/api/teams/"+f.leaderTeamID+"/members/"+f.users.kickee, nil)
		requireW4Status(t, resp, payload, http.StatusNoContent)
		// leader 踢组长（自己）→ 409 FAILED_PRECONDITION。
		resp, payload = f.doAs(t, "leader", http.MethodDelete,
			"/api/teams/"+f.leaderTeamID+"/members/"+f.users.leader, nil)
		requireW4Problem(t, resp, payload, http.StatusConflict, "FAILED_PRECONDITION")
	})

	t.Run("T9 team detail and badge", func(t *testing.T) {
		// 教师只读详情 → 200。
		resp, payload := f.doAs(t, "teacher", http.MethodGet, "/api/teams/"+f.leaderTeamID, nil)
		requireW4Status(t, resp, payload, http.StatusOK)

		// 学生/教师红点 → 200；教师契约值全 0；匿名 → 401。
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/team-badge-counts", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "teacher", http.MethodGet, "/api/team-badge-counts", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		var badge struct {
			PendingApplications int `json:"pending_applications"`
			ApplicationUpdates  int `json:"application_updates"`
		}
		if err := json.Unmarshal(payload, &badge); err != nil {
			t.Fatalf("decode teacher badge: %v (%s)", err, payload)
		}
		if badge.PendingApplications != 0 || badge.ApplicationUpdates != 0 {
			t.Fatalf("teacher badge = %+v, want 0/0 (教师无红点)", badge)
		}
		resp, payload = f.doAnonymous(t, http.MethodGet, "/api/team-badge-counts", nil)
		requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")
	})

	t.Run("T10 disband permissions", func(t *testing.T) {
		// 普通成员解散 → 403。
		resp, payload := f.doAs(t, "member", http.MethodPost, "/api/teams/"+f.leaderTeamID+"/disband",
			map[string]any{"confirm_name": "W4 Alpha"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		// leader 用正确 confirm_name → 200，状态 DISBANDED。
		resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/teams/"+f.leaderTeamID+"/disband",
			map[string]any{"confirm_name": "W4 Alpha"})
		requireW4Status(t, resp, payload, http.StatusOK)
		var team struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(payload, &team); err != nil || team.Status != "DISBANDED" {
			t.Fatalf("disbanded team = %s (%v)", payload, err)
		}

		// 管理员强制解散另一个团队：成员先试 → 403，管理员 → 200。
		resp, payload = f.doAs(t, "other", http.MethodPost, "/api/teams/"+adminTeamID+"/disband",
			map[string]any{"confirm_name": "W4 Admin Team"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAs(t, "admin", http.MethodPost, "/api/teams/"+adminTeamID+"/disband",
			map[string]any{"confirm_name": "W4 Admin Team"})
		requireW4Status(t, resp, payload, http.StatusOK)
	})
}
