package service

// 后台管理纯规则单测（不依赖数据库；v1 无学期维度）：
//   - 班级类型/名称校验、成员外键列选择、权限矩阵；
//   - roster batches 状态过滤归一化；
//   - team/of-user 响应只含 teamId/teamName 的隐私约束。

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"jufe-algo/app/common/permission"
	"jufe-algo/app/common/utils/auth"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// TestNormalizeClassType 班级类型：空=不过滤，admin/elective 大小写兼容，其余 400。
func TestNormalizeClassType(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "", want: ""},
		{in: "  ", want: ""},
		{in: "admin", want: "admin"},
		{in: " ADMIN ", want: "admin"},
		{in: "elective", want: "elective"},
		{in: "Elective", want: "elective"},
		{in: "group", wantErr: true},
		{in: "class", wantErr: true},
	}
	for _, tt := range tests {
		got, err := normalizeClassType(tt.in)
		if tt.wantErr {
			if kerrors.Code(err) != 400 {
				t.Fatalf("normalizeClassType(%q) err=%v, want 400", tt.in, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Fatalf("normalizeClassType(%q) = (%q,%v), want %q", tt.in, got, err, tt.want)
		}
	}
}

// TestValidateClassName 班级名：空/超长 400，正常去空格。
func TestValidateClassName(t *testing.T) {
	if got, err := validateClassName("  软件工程231班 "); err != nil || got != "软件工程231班" {
		t.Fatalf("validateClassName = (%q,%v)", got, err)
	}
	if _, err := validateClassName("   "); kerrors.Code(err) != 400 {
		t.Fatalf("空班级名 err=%v, want 400", err)
	}
	if _, err := validateClassName(strings.Repeat("班", classNameMaxLen+1)); kerrors.Code(err) != 400 {
		t.Fatalf("超长班级名 err=%v, want 400", err)
	}
	if _, err := validateClassName(strings.Repeat("班", classNameMaxLen)); err != nil {
		t.Fatalf("刚好 %d 字的班级名不应报错: %v", classNameMaxLen, err)
	}
}

// TestClassMemberColumn 班级类型 → users 外键列：行政班 class_id、选班班 elective_class_id。
func TestClassMemberColumn(t *testing.T) {
	if got := classMemberColumn("admin"); got != "class_id" {
		t.Fatalf("classMemberColumn(admin) = %q, want class_id", got)
	}
	if got := classMemberColumn("elective"); got != "elective_class_id" {
		t.Fatalf("classMemberColumn(elective) = %q, want elective_class_id", got)
	}
	// 未知类型按行政班兜底（避免 update 到错误列导致空更新）。
	if got := classMemberColumn("unknown"); got != "class_id" {
		t.Fatalf("classMemberColumn(unknown) = %q, want class_id", got)
	}
}

// TestRequireClassSessions 权限矩阵：List 允许教师/助教/管理员，学生 403；写仅管理员。
func TestRequireClassSessions(t *testing.T) {
	readCases := []struct {
		name   string
		roleID int
		wantOK bool
	}{
		{name: "学生不可读", roleID: permission.RoleUser, wantOK: false},
		{name: "助教可读", roleID: permission.RoleCoach, wantOK: true},
		{name: "管理员可读", roleID: permission.RoleAdmin, wantOK: true},
		{name: "教师可读", roleID: permission.RoleTeacher, wantOK: true},
	}
	for _, tt := range readCases {
		ctx := auth.WithSession(context.Background(), &auth.Session{UserID: 1, RoleID: tt.roleID})
		_, err := requireClassReadSession(ctx)
		if tt.wantOK && err != nil {
			t.Fatalf("%s: requireClassReadSession err=%v, want nil", tt.name, err)
		}
		if !tt.wantOK && kerrors.Code(err) != 403 {
			t.Fatalf("%s: requireClassReadSession err=%v, want 403", tt.name, err)
		}
	}

	writeCases := []struct {
		name   string
		roleID int
		wantOK bool
	}{
		{name: "学生不可写", roleID: permission.RoleUser, wantOK: false},
		{name: "助教不可写", roleID: permission.RoleCoach, wantOK: false},
		{name: "教师不可写", roleID: permission.RoleTeacher, wantOK: false},
		{name: "管理员可写", roleID: permission.RoleAdmin, wantOK: true},
	}
	for _, tt := range writeCases {
		ctx := auth.WithSession(context.Background(), &auth.Session{UserID: 1, RoleID: tt.roleID})
		_, err := requireClassAdminSession(ctx)
		if tt.wantOK && err != nil {
			t.Fatalf("%s: requireClassAdminSession err=%v, want nil", tt.name, err)
		}
		if !tt.wantOK && kerrors.Code(err) != 403 {
			t.Fatalf("%s: requireClassAdminSession err=%v, want 403", tt.name, err)
		}
	}

	// 未登录：401。
	if _, err := requireClassReadSession(context.Background()); kerrors.Code(err) != 401 {
		t.Fatalf("未登录 requireClassReadSession err=%v, want 401", err)
	}
	if _, err := requireClassAdminSession(context.Background()); kerrors.Code(err) != 401 {
		t.Fatalf("未登录 requireClassAdminSession err=%v, want 401", err)
	}
}

// TestNormalizeRosterBatchStatus 导入批次状态过滤：空=全部；只认 previewed/committed/failed。
func TestNormalizeRosterBatchStatus(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "", want: ""},
		{in: "  ", want: ""},
		{in: "failed", want: "failed"},
		{in: " FAILED ", want: "failed"},
		{in: "committed", want: "committed"},
		{in: "previewed", want: "previewed"},
		{in: "pending", wantErr: true},
		{in: "done", wantErr: true},
	}
	for _, tt := range tests {
		got, err := normalizeRosterBatchStatus(tt.in)
		if tt.wantErr {
			if kerrors.Code(err) != 400 {
				t.Fatalf("normalizeRosterBatchStatus(%q) err=%v, want 400", tt.in, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Fatalf("normalizeRosterBatchStatus(%q) = (%q,%v), want %q", tt.in, got, err, tt.want)
		}
	}
}

// TestNormalizeRosterKind 导入批次类型过滤：空=全部；只认 admin/elective（trim+lower，不做复数/缩写别名），其余 400。
func TestNormalizeRosterKind(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "", want: ""},
		{in: "  ", want: ""},
		{in: "admin", want: "admin"},
		{in: " ADMIN ", want: "admin"},
		{in: "elective", want: "elective"},
		{in: "Elective", want: "elective"},
		{in: "admins", wantErr: true},
		{in: "elec", wantErr: true},
		{in: "admin,elective", wantErr: true},
		{in: "group", wantErr: true},
	}
	for _, tt := range tests {
		got, err := normalizeRosterKind(tt.in)
		if tt.wantErr {
			if kerrors.Code(err) != 400 || !strings.Contains(kerrors.FromError(err).Message, "kind 只能是 admin 或 elective") {
				t.Fatalf("normalizeRosterKind(%q) err=%v, want 400 且提示 kind 白名单", tt.in, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Fatalf("normalizeRosterKind(%q) = (%q,%v), want %q", tt.in, got, err, tt.want)
		}
	}
}

// TestTeamOfUserPrivacy team/of-user 响应只允许 teamId/teamName（或 null），不得泄露成员/学号/邮箱。
func TestTeamOfUserPrivacy(t *testing.T) {
	reply := &TeamOfUserReply{Code: 0, Message: "获取用户团队成功", Team: &TeamOfUserInfo{TeamID: 7, TeamName: "红队"}}
	encoded, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	payload := string(encoded)
	for _, want := range []string{`"teamId":7`, `"teamName":"红队"`} {
		if !strings.Contains(payload, want) {
			t.Fatalf("响应缺少 %q: %s", want, payload)
		}
	}
	for _, forbidden := range []string{"members", "studentId", "email", "password", "leaderName"} {
		if strings.Contains(payload, forbidden) {
			t.Fatalf("team/of-user 响应不应包含 %q: %s", forbidden, payload)
		}
	}
	// 未加入团队：team 必须显式为 null（不是缺字段）。
	empty := &TeamOfUserReply{Code: 0, Message: "获取用户团队成功"}
	encodedEmpty, err := json.Marshal(empty)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if !strings.Contains(string(encodedEmpty), `"team":null`) {
		t.Fatalf("未加入团队必须返回 team:null: %s", string(encodedEmpty))
	}
}
