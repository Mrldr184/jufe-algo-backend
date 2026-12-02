package auth

import (
	"context"
	"strings"

	"cwxu-algo/app/common/permission"

	"github.com/go-kratos/kratos/v2/transport"
	jwt5 "github.com/golang-jwt/jwt/v5"
)

// JwtPayload JWT载荷结构体
// 嵌入 jwt5.RegisteredClaims 以满足 jwt5.Claims 接口，
// 并让 jwt5 在解析时自动校验 exp / nbf。
type JwtPayload struct {
	jwt5.RegisteredClaims
	UserID   uint   `json:"userId"`   // 用户ID
	Username string `json:"username"` // 用户名
	Name     string `json:"name"`     // 姓名
	Email    string `json:"email"`    // 邮箱
	RoleID   int    `json:"roleId"`   // 角色ID：0=普通用户 1=管理员 2=教练
}

func praseJwtToken(ctx context.Context) string {
	tr, ok := transport.FromServerContext(ctx)
	if !ok || tr == nil {
		return ""
	}
	auths := strings.SplitN(tr.RequestHeader().Get("Authorization"), " ", 2)
	if len(auths) < 2 {
		return ""
	}
	return auths[1]
}

// parsePayload 从请求头取出 Bearer Token 并做 HS256 真验签。
// 未初始化密钥、签名错误、算法不符（含 alg:none）、过期（exp）
// 或尚未生效（nbf）一律返回 nil。
func parsePayload(ctx context.Context) *JwtPayload {
	tokenString := praseJwtToken(ctx)
	if tokenString == "" {
		return nil
	}
	secret := currentJWTSecret()
	if len(secret) == 0 {
		return nil
	}
	pd := JwtPayload{}
	token, err := jwt5.ParseWithClaims(
		tokenString,
		&pd,
		func(*jwt5.Token) (interface{}, error) {
			return secret, nil
		},
		jwt5.WithValidMethods([]string{jwt5.SigningMethodHS256.Alg()}),
	)
	if err != nil || token == nil || !token.Valid {
		return nil
	}
	return &pd
}

// VerifyMinRole 校验调用者角色等级是否 >= minRole
// 例如：VerifyMinRole(ctx, permission.RoleCoach) 表示至少是教练
func VerifyMinRole(ctx context.Context, minRole int) bool {
	pd := parsePayload(ctx)
	if pd == nil {
		return false
	}
	return pd.RoleID >= minRole
}

// VerifySelfOrAbove 校验调用者是否能操作目标用户
// - 调用者是管理员（RoleID=1）：可以操作任何人
// - 调用者是教练（RoleID=2）：只能操作普通用户（RoleID=0）或自己
// - 普通用户（RoleID=0）：只能操作自己
func VerifySelfOrAbove(ctx context.Context, targetUserId uint) bool {
	pd := parsePayload(ctx)
	if pd == nil {
		return false
	}
	// 管理员可以操作任何人
	if pd.RoleID == permission.RoleAdmin {
		return true
	}
	// 教练只能操作普通用户或自己
	if pd.RoleID == permission.RoleCoach {
		return targetUserId == pd.UserID
	}
	// 普通用户只能操作自己
	return pd.UserID == targetUserId
}

// GetCurrentUser 获取当前登录用户信息
func GetCurrentUser(ctx context.Context) *JwtPayload {
	return parsePayload(ctx)
}

// GetCurrentUserId 获取当前登录用户ID
func GetCurrentUserId(ctx context.Context) uint {
	pd := parsePayload(ctx)
	if pd == nil {
		return 0
	}
	return pd.UserID
}

// VerifyAdmin 校验是否为管理员（RoleID=RoleAdmin）
func VerifyAdmin(ctx context.Context) bool {
	pd := parsePayload(ctx)
	if pd == nil {
		return false
	}
	return pd.RoleID == permission.RoleAdmin
}

// VerifyCoach 校验是否为教练（RoleID=RoleCoach）
func VerifyCoach(ctx context.Context) bool {
	pd := parsePayload(ctx)
	if pd == nil {
		return false
	}
	return pd.RoleID == permission.RoleCoach
}
