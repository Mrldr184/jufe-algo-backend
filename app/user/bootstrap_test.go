package user

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// TestBootstrapAdminPasswordMatchesLoginChain 锁定密码链路：
// env 明文 → SHA-256 hex → bcrypt 存储；网页登录提交的也是 SHA-256 hex，必须能通过校验。
// 若有人把这里改回「bcrypt(明文)」，登录会 100% 失败（本测试会先红）。
func TestBootstrapAdminPasswordMatchesLoginChain(t *testing.T) {
	const plain = "Admin-Plain-Password-2026"
	sum := sha256.Sum256([]byte(plain))
	loginCandidate := hex.EncodeToString(sum[:])

	hash, err := bcrypt.GenerateFromPassword([]byte(bootstrapAdminLoginPassword(plain)), bootstrapPasswordHashCost)
	if err != nil {
		t.Fatalf("generate hash: %v", err)
	}
	if err := bcrypt.CompareHashAndPassword(hash, []byte(loginCandidate)); err != nil {
		t.Fatalf("bcrypt must accept sha256(plain) from web login: %v", err)
	}
	if err := bcrypt.CompareHashAndPassword(hash, []byte(plain)); err == nil {
		t.Fatal("bcrypt must NOT accept raw plaintext (web login sends sha256)")
	}
}

func TestNormalizeBootstrapAdminInput(t *testing.T) {
	tests := []struct {
		name         string
		username     string
		password     string
		wantUsername string
		wantPassword string
		wantOK       bool
	}{
		{name: "both empty", wantOK: false},
		{name: "username only", username: "admin", wantOK: false},
		{name: "password only", password: "pass", wantOK: false},
		{name: "trimmed", username: " admin ", password: " secret-password ", wantUsername: "admin", wantPassword: "secret-password", wantOK: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			username, password, ok := normalizeBootstrapAdminInput(tt.username, tt.password)
			if ok != tt.wantOK || username != tt.wantUsername || password != tt.wantPassword {
				t.Fatalf("normalizeBootstrapAdminInput() = (%q, %q, %v), want (%q, %q, %v)",
					username, password, ok, tt.wantUsername, tt.wantPassword, tt.wantOK)
			}
		})
	}
}
