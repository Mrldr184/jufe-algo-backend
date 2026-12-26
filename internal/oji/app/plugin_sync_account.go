package app

// 插件授权上的公开 OJ 账号标识：同步开始时首次上报时写入，之后只允许同一账号。

import (
	"context"
	"strings"
)

// recordAccount persists the OJ handle reported on a sync start exactly once: an
// empty authorization row takes the reported account, a repeated equivalent handle
// (case-insensitive for QOJ / AtCoder) is a no-op, and a different handle is
// rejected so the public profile never switches to another person's OJ page without
// the owner revoking or unbinding first. Empty input keeps old-plugin behavior.
func (s *PluginSyncService) recordAccount(ctx context.Context, auth PluginAuthorization, account string) error {
	if account == "" {
		return nil
	}
	if stored := strings.TrimSpace(auth.Account); stored != "" {
		if strings.EqualFold(stored, account) {
			return nil
		}
		return ErrPluginSyncAccountConflict
	}
	return s.auth.RecordAccount(ctx, auth.ID, account)
}
