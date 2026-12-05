package user

import (
	"errors"
	"testing"
	"time"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/user/internal/data/model"
	"jufe-algo/app/user/internal/service"
)

// TestCheckPluginAuthorizationState 覆盖 Validate 的纯函数状态判定（不依赖 DB/Redis）：
// 撤销（DB）→ 撤销（Redis）→ 过期 → 风险协议版本 → 通过。
func TestCheckPluginAuthorizationState(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	active := func() *model.PluginAuthorization {
		return &model.PluginAuthorization{
			ID:          7,
			UserID:      3,
			Provider:    "luogu",
			Platform:    "LuoGu",
			OjUID:       "1904399",
			RiskVersion: service.PluginRiskVersion,
			ExpiresAt:   now.Add(24 * time.Hour),
		}
	}

	if err := checkPluginAuthorizationState(active(), now, false); err != nil {
		t.Fatalf("有效授权被拒绝: %v", err)
	}
	if err := checkPluginAuthorizationState(nil, now, false); !errors.Is(err, contracts.ErrPluginTokenInvalid) {
		t.Fatalf("nil row err = %v, want ErrPluginTokenInvalid", err)
	}

	revokedAt := now.Add(-time.Hour)
	revokedDB := active()
	revokedDB.RevokedAt = &revokedAt
	if err := checkPluginAuthorizationState(revokedDB, now, false); !errors.Is(err, contracts.ErrPluginTokenRevoked) {
		t.Fatalf("DB 已撤销 err = %v, want ErrPluginTokenRevoked", err)
	}
	if err := checkPluginAuthorizationState(active(), now, true); !errors.Is(err, contracts.ErrPluginTokenRevoked) {
		t.Fatalf("Redis 已撤销 err = %v, want ErrPluginTokenRevoked", err)
	}

	expired := active()
	expired.ExpiresAt = now
	if err := checkPluginAuthorizationState(expired, now, false); !errors.Is(err, contracts.ErrPluginTokenExpired) {
		t.Fatalf("已过期 err = %v, want ErrPluginTokenExpired", err)
	}

	risk := active()
	risk.RiskVersion = "2026-01-01-v0"
	if err := checkPluginAuthorizationState(risk, now, false); !errors.Is(err, contracts.ErrPluginTokenRiskReaccept) {
		t.Fatalf("风险版本不一致 err = %v, want ErrPluginTokenRiskReaccept", err)
	}
}
