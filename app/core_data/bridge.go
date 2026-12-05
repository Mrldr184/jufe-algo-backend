package core_data

// 本文件实现 contracts.CoreBridge / contracts.AgentCoreBridge（进程内、零网络），
// 以及 core_data 侧对 contracts.UserBridge 的延迟绑定持有器。
//
// 装配顺序（docs/06 §3A.1）：core_data 模块先构造（此时 user 模块还不存在），
// 随后 user 模块构造完成，再调用 BindUserBridge 注入。持有器保证：
//   - 绑定前调用任何方法都返回明确错误，而不是裸 nil panic；
//   - 绑定后并发读写安全（cron/consumer goroutine 会并发读取）。

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	corespider "jufe-algo/api/core/v1/spider"
	"jufe-algo/api/core/v1/statistic"
	"jufe-algo/api/core/v1/submit_log"
	"jufe-algo/app/common/contracts"
	"jufe-algo/app/common/utils"
	bizservice "jufe-algo/app/core_data/internal/biz/service"
	"jufe-algo/app/core_data/internal/service"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// ErrUserBridgeNotBound 表示 core_data 在绑定 user 模块之前调用了用户相关能力。
var ErrUserBridgeNotBound = errors.New("core_data: UserBridge 尚未绑定，拒绝调用")

// coreBridge 实现 contracts.CoreBridge 与 contracts.AgentCoreBridge。
type coreBridge struct {
	db         *gorm.DB
	rdb        *redis.Client
	submitLog  *service.SubmitLogService
	spider     *service.SpiderService
	statistic  *service.StatisticService
	clientSync *service.ClientSyncService
}

// GetLastSubmitTimes 复用 SubmitLogService 的缓存 + 回源逻辑，返回 userID -> 最近提交 Unix 秒。
func (b *coreBridge) GetLastSubmitTimes(ctx context.Context, userIDs []int64) (map[int64]int64, error) {
	result := make(map[int64]int64, len(userIDs))
	if len(userIDs) == 0 {
		return result, nil
	}
	if b == nil || b.submitLog == nil {
		return nil, fmt.Errorf("core bridge: SubmitLogService 未初始化")
	}
	res, err := b.submitLog.LastSubmitTime(ctx, &submit_log.LastSubmitTimeReq{UserIds: userIDs})
	if err != nil {
		return nil, err
	}
	if err := utils.GobDecoder(res.GetTimeMap(), &result); err != nil {
		return nil, fmt.Errorf("core bridge: 解码最近提交时间失败: %w", err)
	}
	return result, nil
}

// GetUserACStats 批量返回用户 AC 统计快照（团队统计用；SQL 留在 core_data 内部）。
func (b *coreBridge) GetUserACStats(ctx context.Context, userIDs []int64) (map[int64]contracts.UserACStat, error) {
	if b == nil || b.db == nil {
		return nil, fmt.Errorf("core bridge: 数据库未初始化")
	}
	return bizservice.GetUserACStats(ctx, b.db, userIDs, time.Now())
}

// GetUserSpiders 返回用户已绑定的 OJ 账号（platforms 表）。
func (b *coreBridge) GetUserSpiders(ctx context.Context, userID int64) ([]contracts.SpiderAccount, error) {
	if b == nil || b.spider == nil {
		return nil, fmt.Errorf("core bridge: SpiderService 未初始化")
	}
	res, err := b.spider.GetSpider(ctx, &corespider.GetSpiderReq{UserId: userID})
	if err != nil {
		return nil, err
	}
	accounts := make([]contracts.SpiderAccount, 0, len(res.GetData()))
	for _, item := range res.GetData() {
		accounts = append(accounts, contracts.SpiderAccount{
			Platform: item.GetPlatform(),
			Username: item.GetUsername(),
		})
	}
	return accounts, nil
}

// RevokeClientSyncSessions 终止某用户某平台在途的浏览器同步会话（撤销插件授权时调用）。
// 只标记/清理 Redis 会话，不删除任何业务数据；无活跃会话时幂等返回 nil。
func (b *coreBridge) RevokeClientSyncSessions(ctx context.Context, userID int64, platform string) error {
	if b == nil || b.clientSync == nil {
		return fmt.Errorf("core bridge: ClientSyncService 未初始化")
	}
	return b.clientSync.TerminateSessionsByAuthorization(ctx, userID, platform)
}

// PurgeUserDataTx 删除用户全部 core_data 数据（调用方事务内执行）。
func (b *coreBridge) PurgeUserDataTx(ctx context.Context, tx *gorm.DB, userID int64) error {
	return bizservice.PurgeUserDataTx(ctx, tx, userID)
}

// InvalidateUserCache 清理用户维度 Redis 缓存（事务提交后调用）。
func (b *coreBridge) InvalidateUserCache(ctx context.Context, userID int64) {
	if b == nil {
		return
	}
	bizservice.InvalidateUserCache(ctx, b.rdb, userID)
}

// PeriodCount 供 agent 的 statistic_period 工具使用。
func (b *coreBridge) PeriodCount(ctx context.Context, req *statistic.PeriodCountReq) (*statistic.PeriodCountResp, error) {
	if b == nil || b.statistic == nil {
		return nil, fmt.Errorf("core bridge: StatisticService 未初始化")
	}
	return b.statistic.PeriodCount(ctx, req)
}

// Heatmap 供 agent 的 submit_cnt 工具使用。
func (b *coreBridge) Heatmap(ctx context.Context, req *statistic.HeatmapReq) (*statistic.HeatmapResp, error) {
	if b == nil || b.statistic == nil {
		return nil, fmt.Errorf("core bridge: StatisticService 未初始化")
	}
	return b.statistic.Heatmap(ctx, req)
}

// GetSubmitLog 供 agent 的 submit_log 工具使用。
func (b *coreBridge) GetSubmitLog(ctx context.Context, req *submit_log.GetSubmitLogReq) (*submit_log.GetSubmitLogRes, error) {
	if b == nil || b.submitLog == nil {
		return nil, fmt.Errorf("core bridge: SubmitLogService 未初始化")
	}
	return b.submitLog.GetSubmitLog(ctx, req)
}

// userBridgeHolder 延迟持有 user 模块桥接实现。
type userBridgeHolder struct {
	mu     sync.RWMutex
	bridge contracts.UserBridge
}

func (h *userBridgeHolder) bind(bridge contracts.UserBridge) error {
	if bridge == nil {
		return fmt.Errorf("core_data.BindUserBridge: UserBridge 不能为 nil")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bridge = bridge
	return nil
}

func (h *userBridgeHolder) get() (contracts.UserBridge, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.bridge == nil {
		return nil, ErrUserBridgeNotBound
	}
	return h.bridge, nil
}

func (h *userBridgeHolder) GetUsersByIDs(ctx context.Context, userIDs []int64) (map[int64]contracts.UserBrief, error) {
	bridge, err := h.get()
	if err != nil {
		return nil, err
	}
	return bridge.GetUsersByIDs(ctx, userIDs)
}

func (h *userBridgeHolder) GetUserBrief(ctx context.Context, userID int64) (*contracts.UserBrief, error) {
	bridge, err := h.get()
	if err != nil {
		return nil, err
	}
	return bridge.GetUserBrief(ctx, userID)
}

// ValidatePluginToken 透传给 user 模块实现；B3 同步接口通过它校验插件 device_token。
func (h *userBridgeHolder) ValidatePluginToken(ctx context.Context, token, scope string) (*contracts.PluginTokenInfo, error) {
	bridge, err := h.get()
	if err != nil {
		return nil, err
	}
	return bridge.ValidatePluginToken(ctx, token, scope)
}

// ---------------------------------------------------------------- 组织只读契约（任务系统 B3）

// GetUserOrg 透传用户组织快照（user 模块实现）。
func (h *userBridgeHolder) GetUserOrg(ctx context.Context, userID int64) (*contracts.OrgUser, error) {
	bridge, err := h.get()
	if err != nil {
		return nil, err
	}
	return bridge.GetUserOrg(ctx, userID)
}

// GetUserOrgs 透传批量用户组织快照（user 模块实现）。
func (h *userBridgeHolder) GetUserOrgs(ctx context.Context, userIDs []int64) (map[int64]contracts.OrgUser, error) {
	bridge, err := h.get()
	if err != nil {
		return nil, err
	}
	return bridge.GetUserOrgs(ctx, userIDs)
}

// ListClassMembers 透传班级当前成员（user 模块实现）。
func (h *userBridgeHolder) ListClassMembers(ctx context.Context, classID int64) ([]contracts.OrgUser, error) {
	bridge, err := h.get()
	if err != nil {
		return nil, err
	}
	return bridge.ListClassMembers(ctx, classID)
}

// ListTeamMembers 透传团队当前成员（user 模块实现）。
func (h *userBridgeHolder) ListTeamMembers(ctx context.Context, teamID int64) ([]contracts.OrgUser, error) {
	bridge, err := h.get()
	if err != nil {
		return nil, err
	}
	return bridge.ListTeamMembers(ctx, teamID)
}

// GetClassBrief 透传班级摘要（user 模块实现）。
func (h *userBridgeHolder) GetClassBrief(ctx context.Context, classID int64) (*contracts.ClassBrief, error) {
	bridge, err := h.get()
	if err != nil {
		return nil, err
	}
	return bridge.GetClassBrief(ctx, classID)
}

// GetTeamBrief 透传团队摘要（user 模块实现）。
func (h *userBridgeHolder) GetTeamBrief(ctx context.Context, teamID int64) (*contracts.TeamBrief, error) {
	bridge, err := h.get()
	if err != nil {
		return nil, err
	}
	return bridge.GetTeamBrief(ctx, teamID)
}

// ListRankingSnapshot 透传排行榜组织快照（B5，user 模块实现）。
func (h *userBridgeHolder) ListRankingSnapshot(ctx context.Context) (*contracts.OrgRankingSnapshot, error) {
	bridge, err := h.get()
	if err != nil {
		return nil, err
	}
	return bridge.ListRankingSnapshot(ctx)
}

// ListTeamsByLeaderClass 透传「队长属于该班」的 active 团队列表（B5，user 模块实现）。
func (h *userBridgeHolder) ListTeamsByLeaderClass(ctx context.Context, classID int64) ([]contracts.TeamBrief, error) {
	bridge, err := h.get()
	if err != nil {
		return nil, err
	}
	return bridge.ListTeamsByLeaderClass(ctx, classID)
}
