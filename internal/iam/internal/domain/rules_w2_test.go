package domain_test

// D 组 — IAM 用户管理/密码/角色规则的**领域层**独立断言（08 §2.19、07 §3.2、ADR-017）。
//
// 为什么放在包旁边而不是 test/：internal/iam/internal/domain 受 Go internal 规则保护，
// 只能被 jufe-algo/internal/iam/** 下的包导入；test/** 无法 import。本文件仍是
// **外部测试包 domain_test**（只调导出符号），不改动任何生产文件。
//
// 只调 internal/iam/internal/domain 的导出纯函数：这些是 handler 与 repo 之间的
// 唯一规则点，规则错了在 HTTP 层只是症状。HTTP 级 401/403/422 的端到端断言见
// test/api（需真实 handler 装配）。

import (
	"strings"
	"testing"

	"jufe-algo/internal/iam/internal/domain"
)

// TestD02StudentIDImmutable 覆盖 08:238「禁止改 student_id → 422」。
func TestD02StudentIDImmutable(t *testing.T) {
	current := "2202506853"
	other := "2202506854"

	// 正例：请求未带该字段 → 放行。
	if err := domain.CheckStudentIDUnchanged(&current, nil); err != nil {
		t.Fatalf("absent student_id must be allowed: %v", err)
	}
	// 正例：值相同（含首尾空白）→ 放行（等价于没改）。
	same := " 2202506853 "
	if err := domain.CheckStudentIDUnchanged(&current, &same); err != nil {
		t.Fatalf("unchanged student_id (with padding) must be allowed: %v", err)
	}
	// 反例：改成另一个学号 → 必须失败，且是 UNPROCESSABLE 类。
	err := domain.CheckStudentIDUnchanged(&current, &other)
	if err == nil {
		t.Fatalf("changing student_id must be rejected (08 §2.19 #2)")
	}
	// 边界：当前无学号（NULL）而请求给了值 → 也不允许（避免绕过删号重建）。
	if err := domain.CheckStudentIDUnchanged(nil, &other); err == nil {
		t.Fatalf("setting student_id from NULL must also be rejected")
	}
	// 边界：空串请求值不同于 canonical → 拒绝，而不是当作"清空"。
	empty := ""
	if err := domain.CheckStudentIDUnchanged(&current, &empty); err == nil {
		t.Fatalf("clearing student_id via empty string must be rejected")
	}
}

// TestD04AdminTargetRules 覆盖 08:238「不能改自己、不能改其他管理员（403）」。
func TestD04AdminTargetRules(t *testing.T) {
	const admin = "actor-1"

	// 正例：ADMIN 改普通学生 → 放行。
	if err := domain.CheckAdminTargetRules(admin, domain.RoleAdmin, "student-1", domain.RoleStudent); err != nil {
		t.Fatalf("ADMIN modifying a STUDENT must be allowed: %v", err)
	}
	// 反例：改自己 → 失败。
	if err := domain.CheckAdminTargetRules(admin, domain.RoleAdmin, admin, domain.RoleStudent); err == nil {
		t.Fatalf("ADMIN modifying self must be rejected (08:238)")
	}
	// 反例：改另一个 ADMIN → 失败。
	if err := domain.CheckAdminTargetRules(admin, domain.RoleAdmin, "admin-2", domain.RoleAdmin); err == nil {
		t.Fatalf("ADMIN modifying another ADMIN must be rejected (08:238)")
	}
	// 边界：非 ADMIN 调用（纵深防御）→ 失败。
	if err := domain.CheckAdminTargetRules("t-1", domain.RoleTeacher, "s-1", domain.RoleStudent); err == nil {
		t.Fatalf("non-ADMIN actor must be rejected by the defence-in-depth check")
	}
}

// TestD03RoleAndStatusValidation 覆盖四个角色/四个状态的白名单（07:109-110）。
func TestD03RoleAndStatusValidation(t *testing.T) {
	for _, role := range []string{"STUDENT", "ASSISTANT", "ADMIN", "TEACHER"} {
		if err := domain.ValidateRoleInput(role); err != nil {
			t.Errorf("role %s must be accepted: %v", role, err)
		}
	}
	for _, status := range []string{"ACTIVE", "LEFT", "GRADUATED", "DISABLED"} {
		if err := domain.ValidateStatusInput(status); err != nil {
			t.Errorf("status %s must be accepted: %v", status, err)
		}
	}
	// 反例：大小写不敏感的偷懒写法必须被拒（DB CHECK 是 UPPER_SNAKE）。
	for _, bad := range []string{"student", "Teacher", "GUEST", "", " ADMIN"} {
		if err := domain.ValidateRoleInput(bad); err == nil {
			t.Errorf("role %q must be rejected", bad)
		}
	}
	for _, bad := range []string{"active", "OFFLINE", "", "DISABLED "} {
		if err := domain.ValidateStatusInput(bad); err == nil {
			t.Errorf("status %q must be rejected", bad)
		}
	}
}

// TestPasswordPolicy 覆盖 ADR-017 的 10..128 长度策略（S/A 组的上游约束）。
func TestPasswordPolicy(t *testing.T) {
	good := []string{
		strings.Repeat("a", 10),  // 下边界
		strings.Repeat("a", 26),  // 常见长度
		strings.Repeat("a", 128), // 上边界
	}
	for _, pwd := range good {
		if err := domain.ValidatePasswordPolicy(pwd); err != nil {
			t.Errorf("len %d password must be accepted: %v", len(pwd), err)
		}
	}
	bad := []string{
		"",
		strings.Repeat("a", 9),
		strings.Repeat("a", 129),
	}
	for _, pwd := range bad {
		if err := domain.ValidatePasswordPolicy(pwd); err == nil {
			t.Errorf("len %d password must be rejected (ADR-017 10..128)", len(pwd))
		}
	}
}

// TestD01UsernameAndNameRules 覆盖 07:105-106 的 username/name 约束。
func TestD01UsernameAndNameRules(t *testing.T) {
	for _, ok := range []string{"abc", "s20230001", "A_b_1", strings.Repeat("a", 32)} {
		if err := domain.ValidateUsername(ok); err != nil {
			t.Errorf("username %q must be accepted: %v", ok, err)
		}
	}
	for _, bad := range []string{"ab", strings.Repeat("a", 33), "has space", "用户", "semi;colon", ""} {
		if err := domain.ValidateUsername(bad); err == nil {
			t.Errorf("username %q must be rejected (07:105)", bad)
		}
	}
	if err := domain.ValidateName(strings.Repeat("名", 64)); err != nil {
		t.Errorf("name of 64 chars must be accepted: %v", err)
	}
	if err := domain.ValidateName(strings.Repeat("名", 65)); err == nil {
		t.Errorf("name of 65 chars must be rejected (07:106 1..64)")
	}
	if err := domain.ValidateName("   "); err == nil {
		t.Errorf("whitespace-only name must be rejected")
	}
}

// TestStudentIDValidationInIAM 覆盖 IAM 侧只接受规范 10 位（07:111）。
func TestStudentIDValidationInIAM(t *testing.T) {
	if err := domain.ValidateStudentID("2202506853"); err != nil {
		t.Fatalf("canonical 10-digit id must be accepted: %v", err)
	}
	// IAM 是持久化边界：7 位等脏输入必须先经 internal/studentid 归一，不在此放行。
	for _, bad := range []string{"0256853", "220250685", "2302506853", ""} {
		if err := domain.ValidateStudentID(bad); err == nil {
			t.Errorf("ValidateStudentID(%q) must reject (归一由 internal/studentid 负责)", bad)
		}
	}
}
