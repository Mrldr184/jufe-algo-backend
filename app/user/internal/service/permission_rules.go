package service

import "cwxu-algo/app/common/permission"

func canSetUserRole(callerID int64, callerRole int, targetID int64, targetRole int, newRole int) bool {
	if callerRole != permission.RoleAdmin {
		return false
	}
	if callerID == targetID {
		return false
	}
	if targetRole == permission.RoleAdmin {
		return false
	}
	if newRole == permission.RoleAdmin {
		return false
	}
	return permission.IsValid(newRole)
}

func canDeleteUser(callerID int64, callerRole int, targetID int64, targetRole int) bool {
	if callerRole != permission.RoleAdmin {
		return false
	}
	if callerID == targetID {
		return false
	}
	return targetRole != permission.RoleAdmin
}

// canBroadcastMessage 群发站内消息（公告能力）：助教 / 管理员 / 教师（§3.2 发全站公告）。
func canBroadcastMessage(callerRole int) bool {
	return callerRole == permission.RoleAdmin || callerRole == permission.RoleCoach || callerRole == permission.RoleTeacher
}
