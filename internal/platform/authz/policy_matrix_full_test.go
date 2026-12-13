package authz_test

// G-02（P0）：08 §0.1 权限矩阵逐格（动作 × 4 角色 × 范围谓词）。
//
// 本文件是策略层的全表断言：08 矩阵 31 个动作（task.progress_read 由 app 层成员
// 谓词实现，不在 authz 词汇表，见 test/api 的 HTTP 用例）每一格都必须与 08 文字
// 一致，并区分「无条件允许 / 仅本人 / 仅队长 / 助教范围」四种谓词。HTTP 层的允许/
// 拒绝证据在 test/api/w7_permission_matrix_test.go；两层一起才构成「逐格」。

import (
	"testing"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// matrixCell is the expected 08 §0.1 decision for one role.
type matrixCell string

const (
	cellAny    matrixCell = "ANY"    // 允许任何范围
	cellSelf   matrixCell = "SELF"   // 仅本人（OwnerID）
	cellLeader matrixCell = "LEADER" // 本人或队长（OwnerID/LeaderID）
	cellScope  matrixCell = "SCOPE"  // ASSISTANT 仅本人选班班；ADMIN/TEACHER 不限
	cellDeny   matrixCell = "DENY"
)

// permissionMatrix is the 08 §0.1 table transcribed row by row (31 authz actions;
// task.progress_read is enforced by the TASK use case, not this vocabulary).
var permissionMatrix = map[authz.Action]map[authz.Role]matrixCell{
	// users
	authz.UsersRead:        {authz.RoleStudent: cellAny, authz.RoleAssistant: cellAny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	authz.UsersUpdateSelf:  {authz.RoleStudent: cellSelf, authz.RoleAssistant: cellSelf, authz.RoleAdmin: cellSelf, authz.RoleTeacher: cellSelf},
	authz.UsersUpdateOther: {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellDeny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellDeny},
	authz.UsersDelete:      {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellDeny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellDeny},
	authz.UsersRoleStatus:  {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellDeny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellDeny},
	// classes / roster
	authz.ClassesRead:  {authz.RoleStudent: cellAny, authz.RoleAssistant: cellAny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	authz.ClassesWrite: {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellDeny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellDeny},
	authz.RosterWrite:  {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellDeny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellDeny},
	// be-sec 修复（w7/sec 127f36b）新增的两个派生动作；用字符串常量保持本测试在
	// be-sec 合并前后都能编译/运行（合并后覆盖，合并前只记录）。
	authz.Action("classes.read_staff"): {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellAny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	authz.Action("roster.read"):        {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellDeny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellDeny},
	// team (教师只读)
	authz.TeamCreateApply: {authz.RoleStudent: cellAny, authz.RoleAssistant: cellAny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellDeny},
	authz.TeamReview:      {authz.RoleStudent: cellLeader, authz.RoleAssistant: cellLeader, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellDeny},
	// OJ（教师无 OJ）
	authz.OJAccountBindSync:    {authz.RoleStudent: cellSelf, authz.RoleAssistant: cellSelf, authz.RoleAdmin: cellSelf, authz.RoleTeacher: cellDeny},
	authz.OJAccountManageOther: {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellDeny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellDeny},
	// task
	authz.TaskCreatePersonal: {authz.RoleStudent: cellSelf, authz.RoleAssistant: cellSelf, authz.RoleAdmin: cellSelf, authz.RoleTeacher: cellSelf},
	authz.TaskCreateClass:    {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellScope, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	authz.TaskCreateTeam:     {authz.RoleStudent: cellLeader, authz.RoleAssistant: cellLeader, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	authz.TaskUpdateArchive:  {authz.RoleStudent: cellSelf, authz.RoleAssistant: cellSelf, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellSelf},
	authz.TaskManualCheck:    {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellScope, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	authz.TaskStatsExport:    {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellScope, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	// culture
	authz.CulturePublishDirect: {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellAny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	authz.CultureReview:        {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellAny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	authz.CulturePin:           {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellDeny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	authz.CultureHonorWrite:    {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellDeny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	// content
	authz.BulletinWrite:         {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellAny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	authz.ConversationReadWrite: {authz.RoleStudent: cellSelf, authz.RoleAssistant: cellSelf, authz.RoleAdmin: cellSelf, authz.RoleTeacher: cellSelf},
	authz.BroadcastSend:         {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellAny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	// statistics / export
	authz.StatisticsRead:        {authz.RoleStudent: cellAny, authz.RoleAssistant: cellAny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	authz.ExportCreateSelf:      {authz.RoleStudent: cellSelf, authz.RoleAssistant: cellSelf, authz.RoleAdmin: cellSelf, authz.RoleTeacher: cellDeny},
	authz.ExportCreateClassTeam: {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellScope, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellAny},
	authz.ExportDownload:        {authz.RoleStudent: cellSelf, authz.RoleAssistant: cellSelf, authz.RoleAdmin: cellSelf, authz.RoleTeacher: cellSelf},
	// admin
	authz.AdminRosterClassesUser: {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellDeny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellDeny},
	authz.AdminOperationLogs:     {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellDeny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellDeny},
	authz.AdminSystemHealth:      {authz.RoleStudent: cellDeny, authz.RoleAssistant: cellDeny, authz.RoleAdmin: cellAny, authz.RoleTeacher: cellDeny},
}

// TestPermissionMatrixFullTable asserts every cell under both the positive scope
// (owner/leader/in-scope are the principal) and the negative scope.
func TestPermissionMatrixFullTable(t *testing.T) {
	roles := authz.Roles()
	// 每个 policy action 必须有矩阵行；矩阵里多出的行（be-sec 尚未合并的新动作）
	// 在合并前先记录，合并后自动进入断言。
	current := make(map[authz.Action]bool, len(authz.Actions()))
	for _, action := range authz.Actions() {
		current[action] = true
		cells, ok := permissionMatrix[action]
		if !ok {
			t.Fatalf("action %s missing from the 08 §0.1 transcription", action)
		}
		for _, role := range roles {
			cell := cells[role]
			if cell == "" {
				t.Fatalf("action %s role %s has no expected cell", action, role)
			}
			principal := authz.Principal{UserID: "me", Role: role}
			positive := authz.Can(principal, action, authz.Attrs{
				OwnerID: "me", LeaderID: "me", InAssistantScope: true,
			})
			negative := authz.Can(principal, action, authz.Attrs{
				OwnerID: "someone-else", LeaderID: "someone-else", InAssistantScope: false,
			})
			wantPositive, wantNegative := expectedDecisions(role, cell)
			if positive != wantPositive {
				t.Errorf("%s/%s positive-scope = %v, want %v (08 §0.1)", action, role, positive, wantPositive)
			}
			if negative != wantNegative {
				t.Errorf("%s/%s negative-scope = %v, want %v (08 §0.1)", action, role, negative, wantNegative)
			}
			if !positive {
				err := authz.Authorize(principal, action, authz.Attrs{OwnerID: "me", LeaderID: "me", InAssistantScope: true})
				if code := problem.AsError(err).Code; code != problem.PermissionDenied {
					t.Errorf("%s/%s denied code = %s, want PERMISSION_DENIED", action, role, code)
				}
			}
		}
	}
	for action := range permissionMatrix {
		if !current[action] {
			t.Logf("matrix row %s is not in the current policy vocabulary (be-sec baseline); verified after the security merge", action)
		}
	}
}

// expectedDecisions translates a matrixCell into the expected positive/negative result.
func expectedDecisions(role authz.Role, cell matrixCell) (positive, negative bool) {
	switch cell {
	case cellAny:
		return true, true
	case cellSelf:
		return true, false
	case cellLeader:
		return true, false
	case cellScope:
		if role == authz.RoleAssistant {
			return true, false
		}
		return true, true
	default:
		return false, false
	}
}
