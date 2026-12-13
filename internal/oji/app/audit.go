package app

// OJI 审计写入（ADR-009，08 §2.6-3 / §2.8）。
//
// 解绑是硬删：插件授权/会话/运行/回执与 OJD 的三类事实数据都在同一个事务里删除，
// 事后没有软删行可查。换绑把旧 handle 覆盖掉，同样不留旧值。所以「谁在什么时候
// 解绑/换绑/开授权/撤授权、删掉了多少行」只能靠提交后的 ops.operation_logs 追溯。
//
// 纪律：detail 只放 id、平台枚举、handle、计数与时间——插件 code/token 的明文只允许
// 出现在各自响应里一次；审计失败只告警，绝不回滚业务（audit.BestEffort）。

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// AuditWriter is the ADM audit port (ADR-009); it must not join the caller's tx.
type AuditWriter interface {
	Write(ctx context.Context, entry audit.Entry) error
}

// writeAudit emits one best-effort audit row (ADR-009: never fails business work).
//
// The caller passes the trace id implicitly through ctx and the display-name
// snapshot through actor; a non-uuid actor id is left NULL rather than failing the
// write (anonymous/system callers).
func writeAudit(ctx context.Context, logger *slog.Logger, writer AuditWriter,
	actor authz.Principal, action, targetType, targetID string, detail map[string]any) {
	if logger == nil {
		logger = slog.Default()
	}
	entry := audit.Entry{
		ActorName: actor.Name, ActorRole: string(actor.Role),
		Action: action, TargetType: targetType, TargetID: targetID,
		RequestID: problem.TraceID(ctx),
	}
	if actor.UserID != "" {
		if id, err := uuid.Parse(actor.UserID); err == nil {
			entry.ActorID = &id
		}
	}
	if detail != nil {
		if raw, err := json.Marshal(detail); err == nil {
			entry.Detail = raw
		}
	}
	audit.BestEffort(ctx, logger, writer, entry)
}

// writePluginAudit emits one plugin-authorization audit row. platform always comes
// from the row itself, so no call site can forget it.
func (s *PluginAuthService) writePluginAudit(ctx context.Context, actor authz.Principal,
	action string, row PluginAuthorization, detail map[string]any) {
	if detail == nil {
		detail = map[string]any{}
	}
	detail["platform"] = row.Platform
	writeAudit(ctx, s.logger, s.audit, actor, action, "plugin_authorization", row.ID, detail)
}

// auditGrant records a freshly issued PENDING authorization (id/platform/expiry).
func (s *PluginAuthService) auditGrant(ctx context.Context, actor authz.Principal, grant PluginGrant) {
	s.writePluginAudit(ctx, actor, "oj.plugin.authorization.create", grant.Authorization,
		map[string]any{
			"status":          grant.Authorization.Status,
			"code_expires_at": grant.Authorization.CodeExpiresAt,
			"expires_at":      grant.Authorization.ExpiresAt,
		})
}

// auditRevoke records the revocation (idempotent replays keep the first revoked_at).
func (s *PluginAuthService) auditRevoke(ctx context.Context, actor authz.Principal, row PluginAuthorization) {
	s.writePluginAudit(ctx, actor, "oj.plugin.authorization.revoke", row,
		map[string]any{"status": row.Status})
}
