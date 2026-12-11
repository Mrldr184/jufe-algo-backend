package domain

// 独立验证（t34）：B 包 IAM 账号规则的纯函数边界（期望来自 07 §3.2、08 §2.19）。
// 只测导出的 domain 规则，不依赖实现内部结构。

import (
	"testing"

	"jufe-algo/internal/platform/problem"
)

func TestQABUsernameRules(t *testing.T) {
	valid := []string{"abc", "A_1", "abcdefghijklmnopqrstuvwxyz123456"}
	for _, name := range valid {
		if err := ValidateUsername(name); err != nil {
			t.Errorf("valid username %q rejected: %v", name, err)
		}
	}
	invalid := []string{"", "ab", "abcdefghijklmnopqrstuvwxyz1234567", "has space", "has-hyphen", "有中文", "a.b"}
	for _, name := range invalid {
		err := ValidateUsername(name)
		if err == nil {
			t.Errorf("invalid username %q accepted", name)
			continue
		}
		p := problem.AsError(err)
		if p == nil || p.Status != 400 || p.Code != problem.InvalidArgument {
			t.Errorf("username %q problem = %+v, want 400 INVALID_ARGUMENT", name, p)
		}
	}
}

func TestQABNameRules(t *testing.T) {
	if got := NormalizeName("  张三  "); got != "张三" {
		t.Fatalf("NormalizeName = %q, want 张三", got)
	}
	for _, name := range []string{"张", "张三", "abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyzabcdefghijkl"} {
		if err := ValidateName(name); err != nil {
			t.Errorf("valid name %q rejected: %v", name, err)
		}
	}
	for _, name := range []string{"", "   ", "abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyzabcdefghijklm"} {
		if err := ValidateName(name); err == nil {
			t.Errorf("invalid name %q accepted", name)
		}
	}
}

func TestQABStudentIDGuard(t *testing.T) {
	if err := CheckStudentIDUnchanged(nil, nil); err != nil {
		t.Fatalf("absent student_id rejected: %v", err)
	}
	current := "2202506853"
	same := " 2202506853 "
	if err := CheckStudentIDUnchanged(&current, &same); err != nil {
		t.Fatalf("unchanged student_id rejected: %v", err)
	}
	other := "2202506854"
	err := CheckStudentIDUnchanged(&current, &other)
	if err == nil {
		t.Fatal("changed student_id accepted")
	}
	if p := problem.AsError(err); p == nil || p.Status != 422 || p.Code != problem.Unprocessable {
		t.Fatalf("student_id change problem = %+v, want 422 UNPROCESSABLE", p)
	}
	if err := CheckStudentIDUnchanged(nil, &current); err == nil {
		t.Fatal("setting student_id where none existed accepted")
	}
}

func TestQABAdminTargetRules(t *testing.T) {
	cases := []struct {
		name     string
		actorID  string
		actorRol string
		targetID string
		target   string
		wantErr  bool
	}{
		{"admin changes student", "a1", RoleAdmin, "s1", RoleStudent, false},
		{"admin changes own role", "a1", RoleAdmin, "a1", RoleAdmin, true},
		{"admin changes other admin", "a1", RoleAdmin, "a2", RoleAdmin, true},
		{"non-admin reaches guard", "s1", RoleStudent, "s2", RoleStudent, true},
	}
	for _, c := range cases {
		err := CheckAdminTargetRules(c.actorID, c.actorRol, c.targetID, c.target)
		if c.wantErr && err == nil {
			t.Errorf("%s accepted", c.name)
		}
		if !c.wantErr && err != nil {
			t.Errorf("%s rejected: %v", c.name, err)
		}
		if c.wantErr {
			if p := problem.AsError(err); p == nil || p.Status != 403 || p.Code != problem.PermissionDenied {
				t.Errorf("%s problem = %+v, want 403 PERMISSION_DENIED", c.name, p)
			}
		}
	}
}
