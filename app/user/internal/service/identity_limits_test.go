package service

// v1 用户列宽口径单测（users.username/name 各 64、email 255）：超长入口 400，不撞 DB。

import (
	"strings"
	"testing"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

func TestValidateUsernameLength(t *testing.T) {
	if got, err := validateUsername("  zhangsan "); err != nil || got != "zhangsan" {
		t.Fatalf("validateUsername = (%q,%v)", got, err)
	}
	if _, err := validateUsername("   "); kerrors.Code(err) != 400 {
		t.Fatalf("空用户名 err=%v, want 400", err)
	}
	if _, err := validateUsername(strings.Repeat("a", maxUsernameLen)); err != nil {
		t.Fatalf("刚好 %d 字符的用户名不应报错: %v", maxUsernameLen, err)
	}
	if _, err := validateUsername(strings.Repeat("a", maxUsernameLen+1)); kerrors.Code(err) != 400 {
		t.Fatalf("超长用户名 err=%v, want 400", err)
	}
}

func TestValidateUserNameLength(t *testing.T) {
	if got, err := validateUserName(" 张三 "); err != nil || got != "张三" {
		t.Fatalf("validateUserName = (%q,%v)", got, err)
	}
	if _, err := validateUserName(""); kerrors.Code(err) != 400 {
		t.Fatalf("空姓名 err=%v, want 400", err)
	}
	if _, err := validateUserName(strings.Repeat("名", maxNameLen)); err != nil {
		t.Fatalf("刚好 %d 字的姓名不应报错: %v", maxNameLen, err)
	}
	if _, err := validateUserName(strings.Repeat("名", maxNameLen+1)); kerrors.Code(err) != 400 {
		t.Fatalf("超长姓名 err=%v, want 400", err)
	}
}

func TestValidateUserEmailLength(t *testing.T) {
	if got, err := validateUserEmail(" a@b.com "); err != nil || got != "a@b.com" {
		t.Fatalf("validateUserEmail = (%q,%v)", got, err)
	}
	if _, err := validateUserEmail(""); err != nil {
		t.Fatalf("空邮箱应合法（不填邮箱）: %v", err)
	}
	if _, err := validateUserEmail(strings.Repeat("a", maxEmailLen)); err != nil {
		t.Fatalf("刚好 %d 字符的邮箱不应报错: %v", maxEmailLen, err)
	}
	if _, err := validateUserEmail(strings.Repeat("a", maxEmailLen+1)); kerrors.Code(err) != 400 {
		t.Fatalf("超长邮箱 err=%v, want 400", err)
	}
}

// TestClaimRegisterRejectsOverlongIdentityFields 认领注册入口在访问 DB 前就拒绝超长姓名/用户名。
func TestClaimRegisterRejectsOverlongIdentityFields(t *testing.T) {
	cases := []struct {
		name string
		req  *ClaimRegisterRequest
		want string
	}{
		{
			name: "姓名超长",
			req:  &ClaimRegisterRequest{StudentNo: "0256853", Name: strings.Repeat("名", maxNameLen+1), Username: "zhangsan", Password: "pass1234", PasswordConfirm: "pass1234"},
			want: "姓名过长",
		},
		{
			name: "用户名超长",
			req:  &ClaimRegisterRequest{StudentNo: "0256853", Name: "张三", Username: strings.Repeat("u", maxUsernameLen+1), Password: "pass1234", PasswordConfirm: "pass1234"},
			want: "用户名过长",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			svc := &AuthService{claimLimiter: newClaimRateLimiter(claimRegisterPerMinute, claimRegisterWindow)}
			_, err := svc.ClaimRegister(nil, tt.req, "127.0.0.1") //nolint:staticcheck // 校验在 DB 访问前返回，ctx 不会被使用
			if kerrors.Code(err) != 400 || !strings.Contains(kerrors.FromError(err).Message, tt.want) {
				t.Fatalf("err=%v, want 400 包含 %q", err, tt.want)
			}
		})
	}
}
