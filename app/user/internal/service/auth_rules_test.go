package service

import "testing"

func TestValidateRegisterInviteCode(t *testing.T) {
	// 用测试专用值，避免和站点真实邀请码耦合。
	const teacherCode = "TEST-TEACHER-CODE"

	tests := []struct {
		name     string
		input    string
		expected string
		wantOK   bool
		wantMsg  string
	}{
		{name: "empty input", input: " ", expected: teacherCode, wantOK: false, wantMsg: "请输入教师邀请码"},
		{name: "wrong", input: "abc", expected: teacherCode, wantOK: false, wantMsg: "教师邀请码错误"},
		{name: "trimmed", input: " TEST-TEACHER-CODE ", expected: teacherCode, wantOK: true},
		// 未配置教师邀请码必须拒绝注册，不再回退环境变量或硬编码值。
		{name: "no expected configured", input: teacherCode, expected: " ", wantOK: false, wantMsg: "系统未配置教师邀请码，暂不开放教师注册"},
		{name: "empty input and no expected", input: " ", expected: " ", wantOK: false, wantMsg: "请输入教师邀请码"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotOK, gotMsg := validateRegisterInviteCode(tt.input, tt.expected)
			if gotOK != tt.wantOK || gotMsg != tt.wantMsg {
				t.Fatalf("validateRegisterInviteCode() = (%v, %q), want (%v, %q)", gotOK, gotMsg, tt.wantOK, tt.wantMsg)
			}
		})
	}
}

// TestLegacyStudentInviteCodeRejected 二期起旧学生邀请码（register_invite_code / REGISTER_INVITE_CODE）必须失效：
// 教师码与旧学生码不同即失败，旧键值永远不会被当作期望值。
func TestLegacyStudentInviteCodeRejected(t *testing.T) {
	const legacyStudentCode = "OLD-STUDENT-CODE"
	const teacherCode = "TEACHER-ONLY"
	if ok, _ := validateRegisterInviteCode(legacyStudentCode, teacherCode); ok {
		t.Fatal("旧学生邀请码必须被拒绝，但校验通过")
	}
	if ok, msg := validateRegisterInviteCode(legacyStudentCode, ""); ok || msg != "系统未配置教师邀请码，暂不开放教师注册" {
		t.Fatalf("未配置教师码时旧学生码必须失败，实际 = (%v, %q)", ok, msg)
	}
}
