package authz_test

// G-02（P0）：08 §0.1 权限矩阵逐格（动作 × 4 角色 × 范围谓词）。
//
// 本文件直接读 docs/架构重构/08-业务规则与流程规格.md 的 §0.1 表格，与策略表逐格比对：
// 08 是产品口径的唯一来源，policy.go 是它的实现。改权限只动这两处，不再有第三份手抄表
// ——此前每次提权都要同步改本文件里的转写表，等于把产品规则绑在了测试上。
//
// HTTP 层的允许/拒绝证据在 test/api/w7_permission_matrix_test.go。

import (
	"os"
	"strings"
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

// docActionNames maps one 08 §0.1 row label to the authz vocabulary. 08 merges
// same-permission actions into a single row (team.review/remove/...).
var docActionNames = map[string]authz.Action{
	"users.read":                          authz.UsersRead,
	"users.update_self":                   authz.UsersUpdateSelf,
	"users.update_other":                  authz.UsersUpdateOther,
	"users.delete":                        authz.UsersDelete,
	"users.role_status":                   authz.UsersRoleStatus,
	"classes.read":                        authz.ClassesRead,
	"classes.write":                       authz.ClassesWrite,
	"roster.write":                        authz.RosterWrite,
	"team.create/apply":                   authz.TeamCreateApply,
	"team.review/remove/transfer/disband": authz.TeamReview,
	"oj_account.bind/sync":                authz.OJAccountBindSync,
	"oj_account.manage_other":             authz.OJAccountManageOther,
	"task.create_personal":                authz.TaskCreatePersonal,
	"task.create_class":                   authz.TaskCreateClass,
	"task.create_team":                    authz.TaskCreateTeam,
	"task.update_archive":                 authz.TaskUpdateArchive,
	"task.manual_check":                   authz.TaskManualCheck,
	"task.stats_export":                   authz.TaskStatsExport,
	"culture.publish_direct":              authz.CulturePublishDirect,
	"culture.review":                      authz.CultureReview,
	"culture.pin":                         authz.CulturePin,
	"culture.honor_write":                 authz.CultureHonorWrite,
	"bulletin.write":                      authz.BulletinWrite,
	"conversation.read_write":             authz.ConversationReadWrite,
	"broadcast.send":                      authz.BroadcastSend,
	"statistics.read":                     authz.StatisticsRead,
	"export.create_self":                  authz.ExportCreateSelf,
	"export.create_class_team_task":       authz.ExportCreateClassTeam,
	"export.download":                     authz.ExportDownload,
	"admin.roster/classes/users/teams":    authz.AdminRosterClassesUser,
	"admin.operation_logs/config":         authz.AdminOperationLogs,
	"admin.system_health":                 authz.AdminSystemHealth,
}

// docScopePredicates lists rows whose predicate lives in the 范围谓词 column
// instead of the role cells. Only rows whose cells are all ✅/❌ need an entry.
var docScopePredicates = map[string]matrixCell{
	"users.update_self":             cellSelf,
	"oj_account.bind/sync":          cellSelf,
	"task.create_personal":          cellSelf,
	"conversation.read_write":       cellSelf,
	"export.create_self":            cellSelf,
	"export.download":               cellSelf,
	"export.create_class_team_task": cellScope,
}

// derivedActions are enforced by policy but have no standalone 08 row: they
// narrow an existing action for a concrete surface, and their rules live in the
// 08 prose (not the matrix). Keep this list short.
var derivedActions = map[authz.Action]string{
	authz.ClassesReadStaff: "班级目录只给 staff（08 §0.1 classes.read 的说明）",
	authz.RosterRead:       "名单预览含学号，只给管理员（08 §2.4）",
}

const specPath = "../../../docs/架构重构/08-业务规则与流程规格.md"

// TestPermissionMatrixFullTable asserts every cell under both the positive scope
// (owner/leader/in-scope are the principal) and the negative scope.
func TestPermissionMatrixFullTable(t *testing.T) {
	roles := authz.Roles()
	matrix := loadDocMatrix(t)
	for _, action := range authz.Actions() {
		if reason, ok := derivedActions[action]; ok {
			t.Logf("%s 无独立 08 行：%s", action, reason)
			continue
		}
		cells, ok := matrix[action]
		if !ok {
			t.Fatalf("action %s 在 08 §0.1 没有对应行（新增动作要同时补 08 与 docActionNames）", action)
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
}

// loadDocMatrix parses the §0.1 table into per-action cells.
func loadDocMatrix(t *testing.T) map[authz.Action]map[authz.Role]matrixCell {
	t.Helper()
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("读取 08 权限矩阵失败：%v", err)
	}
	lines := strings.Split(string(raw), "\n")
	start := -1
	for index, line := range lines {
		if strings.Contains(line, "### 0.1 权限矩阵") {
			start = index
			break
		}
	}
	if start < 0 {
		t.Fatalf("08 §0.1 权限矩阵标题未找到：%s", specPath)
	}
	matrix := make(map[authz.Action]map[authz.Role]matrixCell, len(authz.Actions()))
	for _, line := range lines[start+1:] {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") {
			if len(matrix) > 0 {
				break
			}
			continue
		}
		cells := strings.Split(strings.Trim(trimmed, "|"), "|")
		if len(cells) != 6 {
			continue
		}
		name := strings.TrimSpace(cells[0])
		action, ok := docActionNames[name]
		if !ok {
			continue
		}
		predicate := docScopePredicates[name]
		matrix[action] = map[authz.Role]matrixCell{
			authz.RoleStudent:   docCell(cells[1], predicate, authz.RoleStudent),
			authz.RoleAssistant: docCell(cells[2], predicate, authz.RoleAssistant),
			authz.RoleAdmin:     docCell(cells[3], predicate, authz.RoleAdmin),
			authz.RoleTeacher:   docCell(cells[4], predicate, authz.RoleTeacher),
		}
	}
	if len(matrix) == 0 {
		t.Fatal("08 §0.1 权限矩阵没有解析出任何行")
	}
	return matrix
}

// docCell turns one 08 role cell plus its row predicate into a matrixCell.
func docCell(cell string, predicate matrixCell, role authz.Role) matrixCell {
	text := strings.TrimSpace(cell)
	switch {
	case strings.Contains(text, "❌"):
		return cellDeny
	case strings.Contains(text, "组长"):
		return cellLeader
	case strings.Contains(text, "创建者") || strings.Contains(text, "发起人"):
		return cellSelf
	case predicate == cellScope:
		if role == authz.RoleAssistant {
			return cellScope
		}
		return cellAny
	case predicate != "":
		return predicate
	default:
		return cellAny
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
