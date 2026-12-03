package permission

// 角色常量：0=普通用户 1=教练(教师) 2=管理员。
// 权限一律用强类型能力方法判断（如 *auth.Session.IsAdmin/CanManageGroup），禁止数字比较。
const (
	RoleUser  = 0 // 普通用户
	RoleCoach = 1 // 教练（教师）
	RoleAdmin = 2 // 管理员（最高权限）
)

// RoleName 角色名称映射
var RoleName = map[int]string{
	RoleUser:  "普通用户",
	RoleCoach: "教练",
	RoleAdmin: "管理员",
}

// String 获取角色名称
func String(role int) string {
	if name, ok := RoleName[role]; ok {
		return name
	}
	return "未知角色"
}

// IsValid 检查角色值是否合法
func IsValid(role int) bool {
	switch role {
	case RoleUser, RoleCoach, RoleAdmin:
		return true
	}
	return false
}
