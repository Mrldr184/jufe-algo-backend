// Package contracts 定义模块化单体的进程内契约。
//
// 1A 合并为单进程后，模块之间不再经过 gRPC/Consul，而是直接依赖这里的纯 Go 接口：
//   - UserBridge 由 app/user 实现，供 core_data（比赛排行榜选人）与可选 agent 调用；
//   - CoreBridge 由 app/core_data 实现，供 user（资料页最近提交、OJ 绑定、删号清库）调用；
//   - AgentCoreBridge 是 docs/06 §3A.1 脚注允许的只读扩展，仅服务 agent 内置工具。
//
// 约束（app/common/contracts/boundary_test.go 会强制）：app/user 不得直接操作
// submit_logs / platforms 等 core_data 专属表，删除用户数据必须走 CoreBridge.PurgeUserDataTx。
package contracts

import (
	"context"
	"errors"
	"time"

	"cwxu-algo/api/core/v1/statistic"
	"cwxu-algo/api/core/v1/submit_log"

	"gorm.io/gorm"
)

// UserBrief 是跨模块传递的用户摘要。
// 字段与 docs/06 §3A.1 一致；EmailEnabled 为 agent 邮件开关所需的只读补充字段。
type UserBrief struct {
	UserID       int64
	Username     string
	Name         string
	Avatar       string
	GroupID      int64
	Email        string
	RoleID       int
	EmailEnabled bool
}

// SpiderAccount 是用户已绑定的 OJ 账号。
type SpiderAccount struct {
	Platform string
	Username string
}

// PluginTokenInfo 是插件 device_token 校验通过后的授权快照（供 core_data 同步接口使用）。
// 只包含同步所需的只读字段，不含 token 明文。
type PluginTokenInfo struct {
	UserID          int64
	AuthorizationID int64
	Platform        string
	OjUID           string
	ClientKind      string
	ClientVersion   string
	ExpiresAt       time.Time
}

// 插件 device_token 校验错误（contracts 层纯 Go 错误，core_data 负责映射业务错误码）。
var (
	// ErrPluginTokenInvalid token 不存在或格式无效。
	ErrPluginTokenInvalid = errors.New("plugin token invalid")
	// ErrPluginTokenScope 请求的 scope 与授权 scope 不一致。
	ErrPluginTokenScope = errors.New("plugin token scope mismatch")
	// ErrPluginTokenRevoked 授权已被撤销（DB revoked_at 或 Redis 撤销标记）。
	ErrPluginTokenRevoked = errors.New("plugin token revoked")
	// ErrPluginTokenExpired 授权已过期（90 天）。
	ErrPluginTokenExpired = errors.New("plugin token expired")
	// ErrPluginTokenRiskReaccept 风险协议版本已更新，需要用户重新授权。
	ErrPluginTokenRiskReaccept = errors.New("plugin token risk version mismatch")
)

// UserBridge 由 app/user 模块实现，供 core_data 与可选 agent 进程内直接调用（零网络/零 gRPC）。
type UserBridge interface {
	GetUserIdsByGroup(ctx context.Context, groupID int64) ([]int64, error)
	GetUsersByIDs(ctx context.Context, userIDs []int64) (map[int64]UserBrief, error)
	GetUserBrief(ctx context.Context, userID int64) (*UserBrief, error)
	// ValidatePluginToken 校验插件 device_token（同步热路径 fail-closed）：
	// 校验 scope、撤销、90 天有效期与风险协议版本，成功后更新 last_used_at。
	ValidatePluginToken(ctx context.Context, token, scope string) (*PluginTokenInfo, error)
}

// CoreBridge 由 app/core_data 模块实现，供 user 与可选 agent 进程内直接调用。
type CoreBridge interface {
	GetLastSubmitTimes(ctx context.Context, userIDs []int64) (map[int64]int64, error)
	GetUserSpiders(ctx context.Context, userID int64) ([]SpiderAccount, error)
	// PurgeUserDataTx 仅允许在 user 模块 DeleteUser 的事务中调用，其实现必须严格留在 core_data 模块；
	// 删除 platforms（级联 spider_sync_statuses）/ submit_logs / user_solved_problems /
	// contest_participations / feature_snapshots，与 users 软删共享同一事务。
	PurgeUserDataTx(ctx context.Context, tx *gorm.DB, userID int64) error
	InvalidateUserCache(ctx context.Context, userID int64)
}

// AgentCoreBridge 是 CoreBridge 的子接口（docs/06 §3A.1 脚注允许的只读扩展），
// 仅供 app/agent 的 AI 工具读取统计数据，用于消除 agent 侧的 5 处 grpc.DialInsecure。
// 返回值直接复用 api 层的 proto 结构，避免复制一套统计 DTO。
type AgentCoreBridge interface {
	CoreBridge
	PeriodCount(ctx context.Context, req *statistic.PeriodCountReq) (*statistic.PeriodCountResp, error)
	Heatmap(ctx context.Context, req *statistic.HeatmapReq) (*statistic.HeatmapResp, error)
	GetSubmitLog(ctx context.Context, req *submit_log.GetSubmitLogReq) (*submit_log.GetSubmitLogRes, error)
}
