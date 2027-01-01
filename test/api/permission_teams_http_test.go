package api_test

// 权限矩阵 HTTP 级 · TEAM（真实路由 + 真 PG + 真 session/CSRF）。
//
// 覆盖 TEAM 关键格：
//   POST /api/teams：STUDENT 201 / TEACHER 403 / ADMIN 201
//   POST /api/team-applications：TEACHER 403
//   PATCH /api/team-applications/{id}：leader 200 / 其他学生 403 / ADMIN 200
//   DELETE /api/teams/{id}/members/{uid}：leader 204 / 不能踢组长 409
//   POST /api/teams/{id}/disband：leader 200（confirm_name 对）/ member 403 / ADMIN 200
//   GET /api/team-badge-counts：STUDENT 200 / TEACHER 200（契约值 0/0）/ 匿名 401
//   GET /api/teams/{id}：教师只读 200
//
// 契约来源：api/openapi/private.yaml 的 teams/team-applications/team-badge-counts 描述；
// 《权限与可见性》。

import (
	"encoding/json"
	"net/http"
	"testing"

	"jufe-algo/test/testutil"
)

// TestPermissionMatrixTeamHTTP 是 TEAM 域的 4 角色 HTTP 权限矩阵。
func TestPermissionMatrixTeamHTTP(t *testing.T) {
	_ = testutil.RequirePostgres(t, "TEAM 权限矩阵 HTTP")
	f := newPermFixture(t)

	var adminTeamID string

	t.Run("T6 create team permissions", func(t *testing.T) {
		// STUDENT → 201。
		if studentTeam := f.createTeam(t, "teamCreator", "权限Student Team"); studentTeam == "" {
			t.Fatal("student team id empty")
		}
		// TEACHER → 403。
		f.call(t, "teacher", http.MethodPost, "/api/teams", map[string]any{"name": "权限Teacher Team"},
			http.StatusForbidden, "PERMISSION_DENIED")
		// ADMIN → 201；随后补一个普通成员，供解散用例验证「成员 disband 403」。
		adminTeamID = f.createTeam(t, "admin", "权限Admin Team")
		f.exec(t, "INSERT INTO team.team_members (team_id, user_id, role) VALUES ($1::uuid,$2::uuid,'MEMBER')",
			adminTeamID, f.users.other)
	})

	t.Run("T7 application review permissions", func(t *testing.T) {
		// TEACHER 申请入队 → 403。
		f.call(t, "teacher", http.MethodPost, "/api/team-applications",
			map[string]any{"team_id": f.leaderTeamID, "reason": "教师只读"}, http.StatusForbidden, "PERMISSION_DENIED")

		// 申请人 → 201；leader 审批 → 200。
		_, payload := f.call(t, "applicant", http.MethodPost, "/api/team-applications",
			map[string]any{"team_id": f.leaderTeamID, "reason": "想加入"}, http.StatusCreated, "")
		appLeader := decodeID(t, payload)
		f.call(t, "leader", http.MethodPatch, "/api/team-applications/"+appLeader,
			map[string]any{"decision": "APPROVE"}, http.StatusOK, "")

		// 另一学生申请 → 201；其他学生审批 → 403；管理员审批 → 200。
		_, payload = f.call(t, "member", http.MethodPost, "/api/team-applications",
			map[string]any{"team_id": f.leaderTeamID, "reason": "也想加入"}, http.StatusCreated, "")
		appMember := decodeID(t, payload)
		f.call(t, "other", http.MethodPatch, "/api/team-applications/"+appMember,
			map[string]any{"decision": "APPROVE"}, http.StatusForbidden, "PERMISSION_DENIED")
		_, payload = f.call(t, "admin", http.MethodPatch, "/api/team-applications/"+appMember,
			map[string]any{"decision": "APPROVE"}, http.StatusOK, "")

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
		f.call(t, "leader", http.MethodDelete,
			"/api/teams/"+f.leaderTeamID+"/members/"+f.users.kickee, nil, http.StatusNoContent, "")
		// leader 踢组长（自己）→ 409 FAILED_PRECONDITION。
		f.call(t, "leader", http.MethodDelete,
			"/api/teams/"+f.leaderTeamID+"/members/"+f.users.leader, nil, http.StatusConflict, "FAILED_PRECONDITION")
	})

	t.Run("T9 team detail and badge", func(t *testing.T) {
		// 教师只读详情 → 200；学生/教师红点 → 200；匿名 → 401。
		f.checkCases(t, []permCase{
			{"teacher reads team", "teacher", http.MethodGet, "/api/teams/" + f.leaderTeamID, nil, http.StatusOK, ""},
			{"student badge", "leader", http.MethodGet, "/api/team-badge-counts", nil, http.StatusOK, ""},
			{"anonymous badge", "", http.MethodGet, "/api/team-badge-counts", nil, http.StatusUnauthorized, "UNAUTHENTICATED"},
		})
		// 教师契约值全 0。
		_, payload := f.call(t, "teacher", http.MethodGet, "/api/team-badge-counts", nil, http.StatusOK, "")
		var badge struct {
			PendingApplications int `json:"pending_applications"`
			ApplicationUpdates  int `json:"application_updates"`
		}
		if err := json.Unmarshal(payload, &badge); err != nil || badge.PendingApplications != 0 || badge.ApplicationUpdates != 0 {
			t.Fatalf("teacher badge = %+v (%v), want 0/0 (教师无红点)", badge, err)
		}
	})

	t.Run("T10 disband permissions", func(t *testing.T) {
		// 普通成员解散 → 403；leader 用正确 confirm_name → 200，状态 DISBANDED。
		f.call(t, "member", http.MethodPost, "/api/teams/"+f.leaderTeamID+"/disband",
			map[string]any{"confirm_name": "Alpha 队"}, http.StatusForbidden, "PERMISSION_DENIED")
		_, payload := f.call(t, "leader", http.MethodPost, "/api/teams/"+f.leaderTeamID+"/disband",
			map[string]any{"confirm_name": "Alpha 队"}, http.StatusOK, "")
		var team struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(payload, &team); err != nil || team.Status != "DISBANDED" {
			t.Fatalf("disbanded team = %s (%v)", payload, err)
		}

		// 管理员强制解散另一个团队：成员先试 → 403，管理员 → 200。
		f.call(t, "other", http.MethodPost, "/api/teams/"+adminTeamID+"/disband",
			map[string]any{"confirm_name": "权限Admin Team"}, http.StatusForbidden, "PERMISSION_DENIED")
		f.call(t, "admin", http.MethodPost, "/api/teams/"+adminTeamID+"/disband",
			map[string]any{"confirm_name": "权限Admin Team"}, http.StatusOK, "")
	})
}
