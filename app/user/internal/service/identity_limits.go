package service

// 身份字段长度上限（与 migrations/0001_v1_baseline.sql / v1 口径一致）：
//   users.username VARCHAR(64)、users.name VARCHAR(64)、users.email VARCHAR(255)。
// 所有创建/改资料/认领/后台改用户入口都先做长度校验，超长返回 400 而不是撞 DB 报 500。

import (
	"strings"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

const (
	maxUsernameLen = 64
	maxNameLen     = 64
	maxEmailLen    = 255
)

// validateUsername 去空格后校验非空与长度（users.username varchar(64)）。
func validateUsername(raw string) (string, error) {
	username := strings.TrimSpace(raw)
	if username == "" {
		return "", kerrors.BadRequest("参数错误", "用户名不能为空")
	}
	if len([]rune(username)) > maxUsernameLen {
		return "", kerrors.BadRequest("参数错误", "用户名过长（最多 64 个字符）")
	}
	return username, nil
}

// validateUserName 去空格后校验非空与长度（users.name varchar(64)）。
func validateUserName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", kerrors.BadRequest("参数错误", "姓名不能为空")
	}
	if len([]rune(name)) > maxNameLen {
		return "", kerrors.BadRequest("参数错误", "姓名过长（最多 64 个字符）")
	}
	return name, nil
}

// validateUserEmail 去空格后校验长度（users.email varchar(255)）；空串合法（不填邮箱）。
func validateUserEmail(raw string) (string, error) {
	email := strings.TrimSpace(raw)
	if len([]rune(email)) > maxEmailLen {
		return "", kerrors.BadRequest("参数错误", "邮箱过长（最多 255 个字符）")
	}
	return email, nil
}

// userFacingMessage 把入口校验错误转成可直接展示给用户的中文消息（兼容 kerrors 与普通 error）。
func userFacingMessage(err error) string {
	if err == nil {
		return ""
	}
	if kerr := kerrors.FromError(err); kerr != nil && kerr.Message != "" {
		return kerr.Message
	}
	return err.Error()
}
