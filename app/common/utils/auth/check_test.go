package auth

import (
	"context"
	"encoding/json"
	"testing"

	"cwxu-algo/app/common/permission"

	kjwt "github.com/go-kratos/kratos/v2/middleware/auth/jwt"
	jwt5 "github.com/golang-jwt/jwt/v5"
)

// claimsContext 模拟 Kratos jwt.Server 中间件在验签成功后写入上下文的 Claims。
func claimsContext(claims jwt5.MapClaims) context.Context {
	return kjwt.NewContext(context.Background(), claims)
}

// fullClaims 模拟 token 经 JSON 反序列化后的 Claims（数字为 float64）。
func fullClaims() jwt5.MapClaims {
	return jwt5.MapClaims{
		"userId":   float64(42),
		"username": "alice",
		"name":     "Alice",
		"email":    "alice@example.com",
		"roleId":   float64(permission.RoleAdmin),
	}
}

// 上下文没有 Claims 时一律返回 nil / 零值，不 panic。
func TestParsePayloadWithoutClaims(t *testing.T) {
	ctx := context.Background()
	if got := parsePayload(ctx); got != nil {
		t.Fatalf("无 Claims 上下文 parsePayload = %+v, want nil", got)
	}
	if got := GetCurrentUser(ctx); got != nil {
		t.Fatalf("无 Claims 上下文 GetCurrentUser = %+v, want nil", got)
	}
	if got := GetCurrentUserId(ctx); got != 0 {
		t.Fatalf("无 Claims 上下文 GetCurrentUserId = %d, want 0", got)
	}
	if VerifyAdmin(ctx) || VerifyCoach(ctx) || VerifyMinRole(ctx, permission.RoleUser) {
		t.Fatal("无 Claims 上下文角色校验应全部返回 false")
	}
	if VerifySelfOrAbove(ctx, 0) {
		t.Fatal("无 Claims 上下文 VerifySelfOrAbove 应返回 false")
	}
}

// 上下文中的 Claims 不是 jwt5.MapClaims 时返回 nil（类型不符）。
func TestParsePayloadRejectsNonMapClaims(t *testing.T) {
	ctx := kjwt.NewContext(context.Background(), jwt5.RegisteredClaims{Subject: "alice"})
	if got := parsePayload(ctx); got != nil {
		t.Fatalf("非 MapClaims 上下文 parsePayload = %+v, want nil", got)
	}
}

// 完整 Claims：字段提取正确，且对外行为符合既有语义。
func TestParsePayloadFullClaims(t *testing.T) {
	ctx := claimsContext(fullClaims())

	pd := parsePayload(ctx)
	if pd == nil {
		t.Fatal("完整 Claims 应解析成功，实际为 nil")
	}
	if pd.UserID != 42 || pd.Username != "alice" || pd.Name != "Alice" || pd.Email != "alice@example.com" || pd.RoleID != permission.RoleAdmin {
		t.Fatalf("解析字段不符: %+v", pd)
	}
	if !VerifyAdmin(ctx) || VerifyCoach(ctx) {
		t.Fatal("管理员 Claims 应仅通过 VerifyAdmin")
	}
	if GetCurrentUserId(ctx) != 42 {
		t.Fatalf("GetCurrentUserId = %d, want 42", GetCurrentUserId(ctx))
	}
}

// userId 兼容 float64（JSON 反序列化）/ json.Number / uint 等写法。
func TestParsePayloadUserIdNumTypes(t *testing.T) {
	cases := map[string]interface{}{
		"float64":     float64(42),
		"json.Number": json.Number("42"),
		"uint":        uint(42),
		"uint64":      uint64(42),
		"int":         42,
		"int64":       int64(42),
	}
	for name, userId := range cases {
		ctx := claimsContext(jwt5.MapClaims{"userId": userId, "roleId": float64(permission.RoleUser)})
		if got := GetCurrentUserId(ctx); got != 42 {
			t.Fatalf("%s: GetCurrentUserId = %d, want 42", name, got)
		}
	}
}

// roleId 兼容 float64 / json.Number / int，且 roleId=0 是合法普通用户。
func TestParsePayloadRoleIdTypes(t *testing.T) {
	cases := map[string]interface{}{
		"float64":     float64(permission.RoleCoach),
		"json.Number": json.Number("2"),
		"int":         permission.RoleCoach,
		"int64":       int64(permission.RoleCoach),
	}
	for name, roleId := range cases {
		ctx := claimsContext(jwt5.MapClaims{"userId": float64(42), "roleId": roleId})
		pd := parsePayload(ctx)
		if pd == nil || pd.RoleID != permission.RoleCoach {
			t.Fatalf("%s: parsePayload = %+v, want RoleID=2", name, pd)
		}
	}

	userCtx := claimsContext(jwt5.MapClaims{"userId": float64(42), "roleId": float64(permission.RoleUser)})
	pd := parsePayload(userCtx)
	if pd == nil || pd.RoleID != permission.RoleUser {
		t.Fatalf("roleId=0 应解析成功，实际 %+v", pd)
	}
}

// 缺失 / 非法 userId 一律返回 nil（fail closed）。
func TestParsePayloadRejectsMissingOrInvalidUserId(t *testing.T) {
	cases := map[string]interface{}{
		"缺失":   nil,
		"null": nil,
		"字符串":  "42",
		"负数":   float64(-1),
		"非整数":  float64(1.5),
		"布尔":   true,
		"零值":   float64(0),
		"对象":   map[string]any{"id": 42},
	}
	for name, userId := range cases {
		claims := jwt5.MapClaims{"roleId": float64(permission.RoleUser)}
		if name != "缺失" {
			claims["userId"] = userId
		}
		if got := parsePayload(claimsContext(claims)); got != nil {
			t.Fatalf("%s userId: parsePayload = %+v, want nil", name, got)
		}
	}
}

// 缺失 / 非法 roleId 一律返回 nil（fail closed）。
func TestParsePayloadRejectsMissingOrInvalidRoleId(t *testing.T) {
	cases := map[string]interface{}{
		"缺失":   nil,
		"null": nil,
		"字符串":  "admin",
		"非整数":  float64(1.5),
		"切片":   []any{1},
		"对象":   map[string]any{"id": 1},
	}
	for name, roleId := range cases {
		claims := jwt5.MapClaims{"userId": float64(42)}
		if name != "缺失" {
			claims["roleId"] = roleId
		}
		if got := parsePayload(claimsContext(claims)); got != nil {
			t.Fatalf("%s roleId: parsePayload = %+v, want nil", name, got)
		}
	}
}

// 非字符串的 username / name / email 提取为空串，不影响整体解析。
func TestParsePayloadIgnoresNonStringProfileFields(t *testing.T) {
	ctx := claimsContext(jwt5.MapClaims{
		"userId":   float64(42),
		"roleId":   float64(permission.RoleUser),
		"username": float64(1),
		"name":     []any{"Alice"},
		"email":    nil,
	})
	pd := parsePayload(ctx)
	if pd == nil {
		t.Fatal("userId/roleId 合法时应解析成功")
	}
	if pd.Username != "" || pd.Name != "" || pd.Email != "" {
		t.Fatalf("非字符串资料字段应为空串: %+v", pd)
	}
}

// VerifyAdmin / VerifyCoach / VerifyMinRole 按角色等级行为正确。
func TestRoleChecks(t *testing.T) {
	newCtx := func(roleID int) context.Context {
		return claimsContext(jwt5.MapClaims{"userId": float64(42), "roleId": float64(roleID)})
	}
	cases := []struct {
		name         string
		roleID       int
		wantAdmin    bool
		wantCoach    bool
		wantMinCoach bool
		wantMinUser  bool
		wantMinAdmin bool
	}{
		// 注意：VerifyMinRole 保留既有数值比较语义（RoleID >= minRole），
		// 管理员 RoleAdmin=1 低于教练 RoleCoach=2，因此不满足 minRole=RoleCoach。
		{"普通用户", permission.RoleUser, false, false, false, true, false},
		{"管理员", permission.RoleAdmin, true, false, false, true, true},
		{"教练", permission.RoleCoach, false, true, true, true, true},
	}
	for _, tt := range cases {
		ctx := newCtx(tt.roleID)
		if got := VerifyAdmin(ctx); got != tt.wantAdmin {
			t.Fatalf("%s: VerifyAdmin = %v, want %v", tt.name, got, tt.wantAdmin)
		}
		if got := VerifyCoach(ctx); got != tt.wantCoach {
			t.Fatalf("%s: VerifyCoach = %v, want %v", tt.name, got, tt.wantCoach)
		}
		if got := VerifyMinRole(ctx, permission.RoleCoach); got != tt.wantMinCoach {
			t.Fatalf("%s: VerifyMinRole(RoleCoach) = %v, want %v", tt.name, got, tt.wantMinCoach)
		}
		if got := VerifyMinRole(ctx, permission.RoleUser); got != tt.wantMinUser {
			t.Fatalf("%s: VerifyMinRole(RoleUser) = %v, want %v", tt.name, got, tt.wantMinUser)
		}
		if got := VerifyMinRole(ctx, permission.RoleAdmin); got != tt.wantMinAdmin {
			t.Fatalf("%s: VerifyMinRole(RoleAdmin) = %v, want %v", tt.name, got, tt.wantMinAdmin)
		}
	}
}

// VerifySelfOrAbove 保持既有语义：管理员任意、教练仅自己、普通用户仅自己。
func TestVerifySelfOrAbove(t *testing.T) {
	adminCtx := claimsContext(jwt5.MapClaims{"userId": float64(42), "roleId": float64(permission.RoleAdmin)})
	if !VerifySelfOrAbove(adminCtx, 42) || !VerifySelfOrAbove(adminCtx, 7) {
		t.Fatal("管理员应可操作任意用户")
	}

	coachCtx := claimsContext(jwt5.MapClaims{"userId": float64(42), "roleId": float64(permission.RoleCoach)})
	if !VerifySelfOrAbove(coachCtx, 42) {
		t.Fatal("教练应可操作自己")
	}
	if VerifySelfOrAbove(coachCtx, 7) {
		t.Fatal("教练不应可操作其他用户")
	}

	userCtx := claimsContext(jwt5.MapClaims{"userId": float64(42), "roleId": float64(permission.RoleUser)})
	if !VerifySelfOrAbove(userCtx, 42) {
		t.Fatal("普通用户应可操作自己")
	}
	if VerifySelfOrAbove(userCtx, 7) {
		t.Fatal("普通用户不应可操作其他用户")
	}
}
