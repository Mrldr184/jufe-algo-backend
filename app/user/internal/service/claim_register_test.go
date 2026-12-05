package service

import (
	"context"
	"testing"
	"time"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// TestClaimRateLimiterAllow 覆盖 5 次/分钟滑动窗口：放行 5 次、第 6 次拒绝、窗口过后恢复、不同 key 独立。
func TestClaimRateLimiterAllow(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := newClaimRateLimiter(claimRegisterPerMinute, claimRegisterWindow)
	limiter.now = func() time.Time { return now }
	for i := 0; i < claimRegisterPerMinute; i++ {
		if !limiter.Allow("1.2.3.4") {
			t.Fatalf("第 %d 次应放行", i+1)
		}
	}
	if limiter.Allow("1.2.3.4") {
		t.Fatal("超过 5 次/分钟必须拒绝")
	}
	if !limiter.Allow("5.6.7.8") {
		t.Fatal("不同 IP 的限流必须独立")
	}
	now = now.Add(claimRegisterWindow + time.Second)
	if !limiter.Allow("1.2.3.4") {
		t.Fatal("窗口过后应恢复放行")
	}
}

// TestClaimRegisterValidationOrder 覆盖认领注册进入 DB 之前的参数校验（无需数据库）。
func TestClaimRegisterValidationOrder(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		req     ClaimRegisterRequest
		wantMsg string
	}{
		{name: "空学号", req: ClaimRegisterRequest{}, wantMsg: "学号不能为空"},
		{name: "学号格式非法", req: ClaimRegisterRequest{StudentNo: "12345"}, wantMsg: "学号应为 7 位或 10 位"},
		{name: "姓名为空", req: ClaimRegisterRequest{StudentNo: "0256853"}, wantMsg: "姓名不能为空"},
		{name: "用户名为空", req: ClaimRegisterRequest{StudentNo: "0256853", Name: "张三"}, wantMsg: "用户名不能为空"},
		{name: "密码太短", req: ClaimRegisterRequest{StudentNo: "0256853", Name: "张三", Username: "zhangsan", Password: "123"}, wantMsg: "密码长度不能少于 8 位"},
		{name: "两次密码不一致", req: ClaimRegisterRequest{StudentNo: "0256853", Name: "张三", Username: "zhangsan", Password: "pass1234", PasswordConfirm: "pass12345"}, wantMsg: "两次输入的密码不一致"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 每个子用例独立限流器，避免校验顺序测试被 5 次/分钟限流干扰。
			svc := &AuthService{claimLimiter: newClaimRateLimiter(5, time.Minute)}
			_, err := svc.ClaimRegister(ctx, &tt.req, "127.0.0.1")
			if err == nil {
				t.Fatalf("应返回参数错误，实际 nil")
			}
			kerr := kerrors.FromError(err)
			if kerr.Code != 400 {
				t.Fatalf("code = %d, want 400 (err=%v)", kerr.Code, err)
			}
			if kerr.Message != tt.wantMsg {
				t.Fatalf("message = %q, want %q", kerr.Message, tt.wantMsg)
			}
		})
	}
}

// TestClaimRegisterRateLimited 第 6 次请求必须是 429（在触发 DB 访问前拦截）。
func TestClaimRegisterRateLimited(t *testing.T) {
	svc := &AuthService{claimLimiter: newClaimRateLimiter(claimRegisterPerMinute, claimRegisterWindow)}
	ctx := context.Background()
	bad := &ClaimRegisterRequest{StudentNo: "12345"}
	for i := 0; i < claimRegisterPerMinute; i++ {
		if _, err := svc.ClaimRegister(ctx, bad, "10.0.0.1"); kerrors.Code(err) != 400 {
			t.Fatalf("第 %d 次应返回 400, got %v", i+1, err)
		}
	}
	if _, err := svc.ClaimRegister(ctx, bad, "10.0.0.1"); kerrors.Code(err) != 429 {
		t.Fatalf("第 6 次应返回 429, got %v", err)
	}
}

func TestRandomTempPassword(t *testing.T) {
	seen := make(map[string]struct{}, 32)
	for i := 0; i < 32; i++ {
		password, err := randomTempPassword()
		if err != nil {
			t.Fatalf("randomTempPassword: %v", err)
		}
		if len(password) != 12 {
			t.Fatalf("临时密码长度 = %d, want 12", len(password))
		}
		if _, ok := seen[password]; ok {
			t.Fatalf("临时密码重复: %q", password)
		}
		seen[password] = struct{}{}
	}
}

func TestUserStatusHelpers(t *testing.T) {
	if IsUserStatusValid("bad") {
		t.Fatal("非法状态不应通过")
	}
	for _, status := range []string{UserStatusActive, UserStatusLeft, UserStatusGraduated, UserStatusDisabled} {
		if !IsUserStatusValid(status) {
			t.Fatalf("状态 %q 应合法", status)
		}
	}
	if !IsUserStatusActive("") || !IsUserStatusActive(UserStatusActive) {
		t.Fatal("空串与 active 应视为可登录")
	}
	if IsUserStatusActive(UserStatusLeft) || IsUserStatusActive(UserStatusGraduated) || IsUserStatusActive(UserStatusDisabled) {
		t.Fatal("离校/毕业/禁用都不可登录")
	}
	if LoginStatusMessage(UserStatusLeft) == "" || LoginStatusMessage(UserStatusDisabled) == "" {
		t.Fatal("不可登录状态的提示不能为空")
	}
}
