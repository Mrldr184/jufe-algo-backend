package service

import "strings"

// validateRegisterInviteCode 校验注册邀请码。
//
// 1B 起删除硬编码默认邀请码：expected 来自 system_configs 或 REGISTER_INVITE_CODE 环境变量，
// 二者都未配置（expected 为空）时直接拒绝注册并给出明确提示，避免任何环境都能用固定邀请码注册。
func validateRegisterInviteCode(input, expected string) (bool, string) {
	input = strings.TrimSpace(input)
	expected = strings.TrimSpace(expected)
	if input == "" {
		return false, "请输入邀请码"
	}
	if expected == "" {
		return false, "系统未配置注册邀请码，暂不开放注册"
	}
	if input != expected {
		return false, "邀请码错误"
	}
	return true, ""
}
