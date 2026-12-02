package auth

import (
	"context"
	"encoding/json"
	"math"

	"cwxu-algo/app/common/permission"

	kjwt "github.com/go-kratos/kratos/v2/middleware/auth/jwt"
	jwt5 "github.com/golang-jwt/jwt/v5"
)

// JwtPayload JWT载荷结构体
// 嵌入 jwt5.RegisteredClaims 以保留既有对外结构；
// 字段值来自 Kratos JWT 中间件写入上下文的已验签 Claims。
type JwtPayload struct {
	jwt5.RegisteredClaims
	UserID   uint   `json:"userId"`   // 用户ID
	Username string `json:"username"` // 用户名
	Name     string `json:"name"`     // 姓名
	Email    string `json:"email"`    // 邮箱
	RoleID   int    `json:"roleId"`   // 角色ID：0=普通用户 1=管理员 2=教练
}

// parsePayload 从 Kratos JWT 中间件写入的上下文读取已验签 Claims。
// 签名、算法（HS256）以及 exp / nbf 均已由 jwt.Server 中间件校验，
// 这里只做类型安全提取；上下文无 Claims、Claims 类型不符、
// 缺少 userId / roleId 或字段类型异常时一律返回 nil。
func parsePayload(ctx context.Context) *JwtPayload {
	claims, ok := kjwt.FromContext(ctx)
	if !ok || claims == nil {
		return nil
	}
	mc, ok := claims.(jwt5.MapClaims)
	if !ok {
		return nil
	}
	userID, ok := claimUint(mc, "userId")
	if !ok || userID == 0 {
		return nil
	}
	roleID, ok := claimInt(mc, "roleId")
	if !ok {
		return nil
	}
	return &JwtPayload{
		UserID:   userID,
		Username: claimString(mc, "username"),
		Name:     claimString(mc, "name"),
		Email:    claimString(mc, "email"),
		RoleID:   roleID,
	}
}

// claimString 安全提取字符串字段，非字符串（缺失、数字、对象等）返回空串。
func claimString(claims jwt5.MapClaims, key string) string {
	value, ok := claims[key]
	if !ok {
		return ""
	}
	switch v := value.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	default:
		return ""
	}
}

// claimUint 安全提取无符号整数字段。
// 兼容 jwt5.MapClaims 经 JSON 反序列化后的 float64、json.Number，
// 以及签发方直接写入的 uint / uint64 / int / int64。
func claimUint(claims jwt5.MapClaims, key string) (uint, bool) {
	raw, ok := claims[key]
	if !ok || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case uint:
		return v, true
	case uint64:
		if v > uint64(^uint(0)) {
			return 0, false
		}
		return uint(v), true
	case int:
		if v < 0 {
			return 0, false
		}
		return uint(v), true
	case int64:
		if v < 0 {
			return 0, false
		}
		return uint(v), true
	case float64:
		if v < 0 || v != math.Trunc(v) || v > math.MaxUint32 {
			return 0, false
		}
		return uint(v), true
	case json.Number:
		parsed, err := v.Int64()
		if err != nil || parsed < 0 {
			return 0, false
		}
		return uint(parsed), true
	default:
		return 0, false
	}
}

// claimInt 安全提取整数字段（roleId），兼容 float64 / json.Number / int / int64。
func claimInt(claims jwt5.MapClaims, key string) (int, bool) {
	raw, ok := claims[key]
	if !ok || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		if v != math.Trunc(v) || v > math.MaxInt32 || v < math.MinInt32 {
			return 0, false
		}
		return int(v), true
	case json.Number:
		parsed, err := v.Int64()
		if err != nil {
			return 0, false
		}
		return int(parsed), true
	default:
		return 0, false
	}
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
