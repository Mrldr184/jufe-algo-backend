package auth

import (
	"cwxu-algo/app/common/conf"
	"fmt"
	"strings"
	"sync"
)

// jwtSigningKey 保存当前进程用于校验 JWT 签名的密钥。
// 只允许整体替换、不允许原地修改，配合 RWMutex 保证并发安全。
var (
	jwtSigningKeyMu sync.RWMutex
	jwtSigningKey   []byte
)

// InitJWTSecret 注入 JWT 签名密钥，供 parsePayload 验签使用。
// 服务启动时（user / core_data 的 NewHTTPServer）调用一次。
// 传入 nil 或空切片会清空密钥，此后所有解析一律失败，主要供测试清理使用。
func InitJWTSecret(secret []byte) {
	jwtSigningKeyMu.Lock()
	defer jwtSigningKeyMu.Unlock()
	if len(secret) == 0 {
		jwtSigningKey = nil
		return
	}
	jwtSigningKey = append([]byte(nil), secret...)
}

// currentJWTSecret 返回已初始化密钥的副本；未初始化时返回 nil。
func currentJWTSecret() []byte {
	jwtSigningKeyMu.RLock()
	defer jwtSigningKeyMu.RUnlock()
	if len(jwtSigningKey) == 0 {
		return nil
	}
	return append([]byte(nil), jwtSigningKey...)
}

func JWTSecretBytes(c *conf.Server) ([]byte, error) {
	if c == nil {
		return nil, fmt.Errorf("server config is nil")
	}
	secret := strings.TrimSpace(c.GetJwtSecret())
	if secret == "" {
		return nil, fmt.Errorf("server.jwt_secret is required")
	}
	if len(secret) < 32 {
		return nil, fmt.Errorf("server.jwt_secret must be at least 32 characters")
	}
	return []byte(secret), nil
}
