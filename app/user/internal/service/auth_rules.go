package service

import "strings"

// validateRegisterInviteCode 校验注册邀请码（二期起只用于教师注册）。
//
// 期望值只来自 system_configs 的 register.invite_code.teacher（启动时可用 TEACHER_INVITE_CODE 播种一次）；
// 不再回退环境变量、也不再识别旧学生邀请码 register_invite_code —— 旧学生码必然在这里失败。
func validateRegisterInviteCode(input, expected string) (bool, string) {
	input = strings.TrimSpace(input)
	expected = strings.TrimSpace(expected)
	if input == "" {
		return false, "请输入教师邀请码"
	}
	if expected == "" {
		return false, "系统未配置教师邀请码，暂不开放教师注册"
	}
	if input != expected {
		return false, "教师邀请码错误"
	}
	return true, ""
}
