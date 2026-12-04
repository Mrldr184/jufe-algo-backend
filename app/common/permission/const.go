package permission

// 角色常量（二期 §3.1）：0=学生 1=助教(原教练) 2=管理员 3=教师。
// 权限一律用强类型能力方法判断（如 *auth.Session.IsAdmin/CanManageGroup），禁止数字比较。
const (
	RoleUser    = 0 // 学生（有 OJ）
	RoleCoach   = 1 // 助教 / 教练（有 OJ；原「教练」改称呼为助教）
	RoleAdmin   = 2 // 管理员（后台全部管理）
	RoleTeacher = 3 // 教师（无 OJ；邀请码注册；只读全站 + 建任务 + 公告 + 导出 + 审文化）
)

// RoleName 角色名称映射（role3 起统一叫「教师」，role1 起统一叫「助教」）。
var RoleName = map[int]string{
	RoleUser:    "学生",
	RoleCoach:   "助教",
	RoleAdmin:   "管理员",
	RoleTeacher: "教师",
}

// String 获取角色名称
func String(role int) string {
	if name, ok := RoleName[role]; ok {
		return name
	}
	return "未知角色"
}

// IsValid 检查角色值是否合法（0/1/2/3）。
func IsValid(role int) bool {
	switch role {
	case RoleUser, RoleCoach, RoleAdmin, RoleTeacher:
		return true
	}
	return false
}
