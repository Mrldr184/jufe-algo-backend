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

// UserBridge 由 app/user 模块实现，供 core_data 与可选 agent 进程内直接调用（零网络/零 gRPC）。
type UserBridge interface {
	GetUserIdsByGroup(ctx context.Context, groupID int64) ([]int64, error)
	GetUsersByIDs(ctx context.Context, userIDs []int64) (map[int64]UserBrief, error)
	GetUserBrief(ctx context.Context, userID int64) (*UserBrief, error)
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
