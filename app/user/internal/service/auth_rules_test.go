package service

import "testing"

func TestValidateRegisterInviteCode(t *testing.T) {
	// 用测试专用值，避免和站点真实邀请码耦合
	const testCode = "TEST-CODE"

	tests := []struct {
		name     string
		input    string
		expected string
		wantOK   bool
		wantMsg  string
	}{
		{name: "empty input", input: " ", expected: testCode, wantOK: false, wantMsg: "请输入邀请码"},
		{name: "wrong", input: "abc", expected: testCode, wantOK: false, wantMsg: "邀请码错误"},
		{name: "trimmed", input: " TEST-CODE ", expected: testCode, wantOK: true},
		// 1B 加固：未配置邀请码（库内无记录且 REGISTER_INVITE_CODE 为空）必须拒绝注册，不再回退硬编码值
		{name: "no expected configured", input: testCode, expected: " ", wantOK: false, wantMsg: "系统未配置注册邀请码，暂不开放注册"},
		{name: "empty input and no expected", input: " ", expected: " ", wantOK: false, wantMsg: "请输入邀请码"},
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
