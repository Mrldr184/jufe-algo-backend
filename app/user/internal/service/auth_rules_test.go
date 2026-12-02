package service

import "testing"

func TestValidateRegisterInviteCode(t *testing.T) {
	// 用测试专用值，避免和站点默认邀请码耦合
	const testCode = "TEST-CODE"

	tests := []struct {
		name     string
		input    string
		expected string
		wantOK   bool
		wantMsg  string
	}{
		{name: "empty", input: " ", expected: testCode, wantOK: false, wantMsg: "请输入邀请码"},
		{name: "wrong", input: "abc", expected: testCode, wantOK: false, wantMsg: "邀请码错误"},
		{name: "trimmed", input: " TEST-CODE ", expected: testCode, wantOK: true},
		{name: "fallback default", input: defaultRegisterInviteCode, expected: " ", wantOK: true},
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
