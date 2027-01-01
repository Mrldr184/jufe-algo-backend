package authz

// 策略表自检。期望值全部来自 policy.go 本身，不读任何文档文件。
//
// 权限是产品规则，规格文档只是它的描述：测试去解析文档，文档一改版权限测试就红，
// 而权限其实没变。所以这里只锁两类不变量：
//
//  1. 结构：四个角色都显式声明（含 Deny）、约束值落在枚举内、没有对谁都拒绝的空行；
//  2. 求值：每一格在 owner / 队长 / 助教选班 三类范围事实下按约束种类判断，
//     拒绝一律 PERMISSION_DENIED；
//  3. 覆盖账本：每个动作要么有守它的 HTTP 用例，要么写明为什么没有。
//
// 「谁能做什么」的取值由 authz_test.go 的关键格与 test/api 的角色×动作 HTTP 矩阵
// 钉住；改权限值只改 policy.go 和那两处证据。

import (
	"strings"
	"testing"

	"jufe-algo/internal/platform/problem"
)

// scopeShapes are the range facts a constraint reads, evaluated for every cell so
// Self / SelfOrLeader / AssistantScope take both branches.
var scopeShapes = []struct {
	name  string
	attrs Attrs
}{
	{"无范围事实", Attrs{}},
	{"owner 是本人", Attrs{OwnerID: "me"}},
	{"队长是本人", Attrs{LeaderID: "me"}},
	{"助教在选班范围内", Attrs{InAssistantScope: true}},
	{"owner 是本人且在范围内", Attrs{OwnerID: "me", InAssistantScope: true}},
	{"owner 与队长都是别人", Attrs{OwnerID: "other", LeaderID: "other"}},
}

// TestPolicyTableShape keeps the table itself well-formed: a constraint value
// outside the enum never matches a branch, and an empty row means an action no one
// can reach.
func TestPolicyTableShape(t *testing.T) {
	roles := Roles()
	known := make(map[Role]bool, len(roles))
	for _, role := range roles {
		known[role] = true
	}

	for action, byRole := range policies {
		for role := range byRole {
			if !known[role] {
				t.Errorf("%s 的角色 %q 不在角色枚举内", action, role)
			}
		}
		for _, role := range roles {
			constraint, ok := byRole[role]
			if !ok {
				continue // 缺省 Deny 由 TestPolicyCellsEvaluateLikeTheirConstraint 覆盖
			}
			if constraint < Deny || constraint > AssistantScope {
				t.Errorf("%s/%s 的约束值 %d 不在枚举内", action, role, constraint)
			}
		}
		if !allowsAnyRole(action, roles) {
			t.Errorf("%s 对所有角色都拒绝：这个动作接不上任何调用点", action)
		}
	}
}

// TestActionsVocabularyMatchesTable keeps the public vocabulary iterator honest:
// test/api iterates Actions() to ask whether an action exists.
func TestActionsVocabularyMatchesTable(t *testing.T) {
	listed := Actions()
	if len(listed) != len(policies) {
		t.Errorf("Actions() 返回 %d 个动作，策略表有 %d 行", len(listed), len(policies))
	}
	for index, action := range listed {
		if _, ok := policies[action]; !ok {
			t.Errorf("Actions() 返回了表里没有的动作 %q", action)
		}
		if index > 0 && listed[index-1] >= action {
			t.Errorf("Actions() 未按字典序排：%q 排在 %q 之后", action, listed[index-1])
		}
	}
}

// TestEveryActionDeclaresAllRoles requires all four roles in every row. A missing key
// evaluates exactly like Deny, so a cell deleted by accident and a cell never granted
// look identical from the outside — only key presence can tell them apart.
func TestEveryActionDeclaresAllRoles(t *testing.T) {
	roles := Roles()
	for _, action := range Actions() {
		byRole := policies[action]
		for _, role := range roles {
			if _, ok := byRole[role]; !ok {
				t.Fatalf("%s 缺角色 %s 的条目（四个角色都要显式写，Deny 也要写）", action, role)
			}
		}
		if len(byRole) != len(roles) {
			t.Fatalf("%s 声明了 %d 个角色，want %d：%v", action, len(byRole), len(roles), byRole)
		}
	}
}

// allowsAnyRole reports whether at least one role can perform action.
func allowsAnyRole(action Action, roles []Role) bool {
	for _, role := range roles {
		for _, shape := range scopeShapes {
			if Can(Principal{UserID: "me", Role: role}, action, shape.attrs) {
				return true
			}
		}
	}
	return false
}

// TestPolicyCellsEvaluateLikeTheirConstraint evaluates every cell. A role with no
// entry is a Deny — that default is exactly what these assertions cover, so an
// accidentally dropped constraint fails here instead of silently locking everyone out.
func TestPolicyCellsEvaluateLikeTheirConstraint(t *testing.T) {
	for _, action := range Actions() {
		byRole := policies[action]
		for _, role := range Roles() {
			constraint, explicit := byRole[role]
			for _, shape := range scopeShapes {
				principal := Principal{UserID: "me", Role: role}
				want, known := expectedDecision(constraint, explicit, principal, shape.attrs)
				if !known {
					t.Fatalf("%s/%s 的约束值 %d 没有期望语义", action, role, constraint)
				}
				if got := Can(principal, action, shape.attrs); got != want {
					t.Errorf("%s/%s（%s）Can = %v, want %v", action, role, shape.name, got, want)
				}
				requireDecision(t, action, role, shape.name, principal, shape.attrs, want)
			}
		}
	}
}

// requireDecision asserts Authorize agrees with want and that a deny always carries
// the same problem code.
func requireDecision(t *testing.T, action Action, role Role, shape string, principal Principal, attrs Attrs, want bool) {
	t.Helper()
	err := authorizeNoPanic(t, principal, action, attrs)
	switch {
	case want && err != nil:
		t.Errorf("%s/%s（%s）应当放行，返回 %v", action, role, shape, err)
	case !want && err == nil:
		t.Errorf("%s/%s（%s）应当拒绝，却放行了", action, role, shape)
	case !want && problem.AsError(err).Code != problem.PermissionDenied:
		t.Errorf("%s/%s（%s）拒绝错误码 = %s, want PERMISSION_DENIED", action, role, shape, problem.AsError(err).Code)
	}
}

// expectedDecision reads one cell the way the Constraint doc comments describe it.
// It is written from the vocabulary rather than by calling allows, so a change in
// evaluation semantics has to be a deliberate edit on both sides.
func expectedDecision(constraint Constraint, explicit bool, principal Principal, attrs Attrs) (want, known bool) {
	if !explicit {
		return false, true
	}
	switch constraint {
	case Deny:
		return false, true
	case Any:
		return true, true
	case Self:
		return attrs.OwnerID != "" && attrs.OwnerID == principal.UserID, true
	case SelfOrLeader:
		owner := attrs.OwnerID != "" && attrs.OwnerID == principal.UserID
		leader := attrs.LeaderID != "" && attrs.LeaderID == principal.UserID
		return owner || leader, true
	case AssistantScope:
		if principal.Role == RoleAssistant {
			return attrs.InAssistantScope, true
		}
		return true, true
	default:
		return false, false
	}
}

// TestUnknownActionFailsClosed locks the closed vocabulary: a typo in an action name
// must be an internal error the tests notice, never a silent allow or a panic that
// takes the request goroutine down.
func TestUnknownActionFailsClosed(t *testing.T) {
	principal := Principal{UserID: "me", Role: RoleAdmin}
	for _, action := range []Action{"", "nope.nope", "users.rea", "users.read "} {
		if _, known := policies[action]; known {
			t.Fatalf("%q 已在策略表里，换一个不存在的动作名", action)
		}
		for _, shape := range scopeShapes {
			err := authorizeNoPanic(t, principal, action, shape.attrs)
			if err == nil {
				t.Fatalf("Authorize(%q) 放行了未知动作", action)
			}
			if code := problem.AsError(err).Code; code != problem.Internal {
				t.Errorf("Authorize(%q) 错误码 = %s, want INTERNAL（未知动作是编程错误）", action, code)
			}
			if Can(principal, action, shape.attrs) {
				t.Errorf("Can(%q) = true, want false", action)
			}
		}
	}
}

// TestAnonymousPrincipalIsUnauthenticated locks the login gate: an empty principal is
// 401 for every action, unknown actions included — the request must not reach the
// policy table lookup, or the vocabulary would leak to anonymous callers.
func TestAnonymousPrincipalIsUnauthenticated(t *testing.T) {
	principals := []struct {
		name      string
		principal Principal
	}{
		{"空 principal", Principal{}},
		{"只有角色", Principal{Role: RoleAdmin}},
		{"只有 user id", Principal{UserID: "me"}},
	}
	actions := append(Actions(), Action("nope.nope"))
	attrs := Attrs{OwnerID: "me", LeaderID: "me", InAssistantScope: true}

	for _, testCase := range principals {
		for _, action := range actions {
			err := authorizeNoPanic(t, testCase.principal, action, attrs)
			if err == nil {
				t.Fatalf("%s 对 %s 放行了", testCase.name, action)
			}
			if code := problem.AsError(err).Code; code != problem.Unauthenticated {
				t.Errorf("%s 对 %s 的错误码 = %s, want UNAUTHENTICATED", testCase.name, action, code)
			}
		}
	}
}

// authorizeNoPanic turns an unexpected panic into a test failure.
func authorizeNoPanic(t *testing.T, principal Principal, action Action, attrs Attrs) (err error) {
	t.Helper()
	defer func() {
		if recovered := recover(); recovered != nil {
			t.Fatalf("Authorize(%q) panic: %v", action, recovered)
		}
	}()
	return Authorize(principal, action, attrs)
}

// 覆盖账本：动作 → 守它的 HTTP 用例（文件:函数），或没有 HTTP 用例的理由。
//
// 新增动作时二选一登记：httpCovered 写用例，httpUncovered 写理由。删动作时两边
// 的账本一起删。删掉某个 HTTP 用例本身探测不到，靠 review。
var httpCovered = map[Action]string{
	UsersRead:              "test/api/permission_matrix_http_test.go:TestPermissionMatrixHTTP",
	UsersRoleStatus:        "test/api/permission_matrix_http_test.go:TestPermissionMatrixHTTP",
	UsersDelete:            "test/api/permission_matrix_http_test.go:TestPermissionMatrixHTTP",
	ClassesRead:            "test/api/permission_matrix_http_test.go:TestPermissionMatrixHTTP",
	ClassesReadStaff:       "test/api/permission_matrix_http_test.go:TestPermissionMatrixHTTP",
	ClassesWrite:           "test/api/permission_matrix_http_test.go:TestPermissionMatrixHTTP",
	RosterWrite:            "test/api/permission_matrix_http_test.go:TestPermissionMatrixHTTP",
	RosterRead:             "test/api/admin_surfaces_http_test.go:TestRosterTemplates",
	TeamCreateApply:        "test/api/permission_teams_http_test.go:TestPermissionMatrixTeamHTTP",
	TeamReview:             "test/api/permission_teams_http_test.go:TestPermissionMatrixTeamHTTP",
	OJAccountBindSync:      "test/api/permission_matrix_http_test.go:TestPermissionMatrixHTTP",
	OJAccountManageOther:   "test/api/sync_jobs_http_test.go:TestSyncJobsRead",
	TaskCreatePersonal:     "test/api/permission_tasks_http_test.go:TestPermissionMatrixTaskHTTP",
	TaskCreateClass:        "test/api/permission_tasks_http_test.go:TestPermissionMatrixTaskHTTP",
	TaskCreateTeam:         "test/api/permission_matrix_domains_http_test.go:TestPermissionMatrixDomainsHTTP",
	TaskUpdateArchive:      "test/api/permission_tasks_http_test.go:TestPermissionMatrixTaskHTTP",
	TaskManualCheck:        "test/api/permission_tasks_http_test.go:TestPermissionMatrixTaskHTTP",
	TaskStatsExport:        "test/api/permission_tasks_http_test.go:TestPermissionMatrixTaskHTTP",
	CulturePublishDirect:   "test/api/permission_matrix_domains_http_test.go:TestPermissionMatrixDomainsHTTP",
	CultureReview:          "test/api/permission_matrix_domains_http_test.go:TestPermissionMatrixDomainsHTTP",
	CulturePin:             "test/api/permission_matrix_domains_http_test.go:TestPermissionMatrixDomainsHTTP",
	CultureHonorWrite:      "test/api/permission_matrix_domains_http_test.go:TestPermissionMatrixDomainsHTTP",
	BulletinWrite:          "test/api/permission_matrix_domains_http_test.go:TestPermissionMatrixDomainsHTTP",
	BroadcastSend:          "test/api/permission_matrix_domains_http_test.go:TestPermissionMatrixDomainsHTTP",
	ExportCreateSelf:       "test/api/permission_matrix_domains_http_test.go:TestPermissionMatrixDomainsHTTP",
	ExportCreateClassTeam:  "test/api/permission_matrix_domains_http_test.go:TestPermissionMatrixDomainsHTTP",
	AdminRosterClassesUser: "test/api/permission_matrix_http_test.go:TestPermissionMatrixHTTP",
	AdminOperationLogs:     "test/api/permission_matrix_domains_http_test.go:TestPermissionMatrixDomainsHTTP",
	AdminSystemHealth:      "test/api/admin_system_health_independent_test.go:TestAdminSystemHealthIndependentPermissions",
	PeriodReportRead:       "test/api/period_report_http_test.go:TestPeriodReportHTTPPermissions",
}

// httpUncovered 是没有 HTTP 用例的动作，以及为什么没有。
var httpUncovered = map[Action]string{
	UsersUpdateSelf:       "改自己/改他人由 iam 的 isSelf 内联判（internal/iam/internal/http/private.go:104-149），不经过这张表；只有 authz_test.go 的关键格",
	UsersUpdateOther:      "无调用点：改他人走 users.role_status 与 iam 的 isSelf 内联判（internal/iam/internal/http/private.go:104-149）",
	ConversationReadWrite: "无调用点：会话可见性由参与者谓词判（content 的会话用例）",
	StatisticsRead:        "无调用点：统计可见性由 ojdata 的 ErrForbiddenView 谓词判；只有 authz_test.go 的关键格",
	ExportDownload:        "无调用点：下载由 export job 的 owner 谓词判（他人 404）",
}

// TestEveryActionHasCoverageLedgerEntry requires every action on the ledger: an HTTP
// case that guards it, or a stated reason why there is none. A new action that nobody
// registered fails here, and so does a ledger entry for an action that no longer exists.
func TestEveryActionHasCoverageLedgerEntry(t *testing.T) {
	for _, action := range Actions() {
		evidence, covered := httpCovered[action]
		reason, uncovered := httpUncovered[action]
		switch {
		case covered && uncovered:
			t.Fatalf("%s 同时登记了 HTTP 用例和豁免理由，只能二选一", action)
		case covered:
			if strings.TrimSpace(evidence) == "" {
				t.Fatalf("%s 的 HTTP 用例为空", action)
			}
		case uncovered:
			if strings.TrimSpace(reason) == "" {
				t.Fatalf("%s 的豁免理由为空：没有 HTTP 覆盖就要写清为什么", action)
			}
		default:
			t.Fatalf("%s 没上覆盖账本：有 HTTP 用例写进 httpCovered，没有就在 httpUncovered 写理由", action)
		}
	}
	ledgers := map[string]map[Action]string{"httpCovered": httpCovered, "httpUncovered": httpUncovered}
	for name, ledger := range ledgers {
		for action := range ledger {
			if _, ok := policies[action]; !ok {
				t.Fatalf("%s 里的 %q 不在策略表里：删动作时记得删账本", name, action)
			}
		}
	}
}
