package app

// 成就「读时进度」：ojdata.achievement_unlocks 一行 = 一条已解锁成就（《数据长什么样》），
// 未解锁项没有落库的位置，所以 GET /api/achievements 只能在读路径现算。
//
// 口径复用唯一的单用户计算入口 domain.ComputeUser —— 每小时 Signals 作业算的也是它，
// 两条路径必须是同一个函数，否则同一个徽章会在解锁前后给出不同数字。
// 全站分布字段留零：那是 9 条全站规则才需要的整体样本，单用户读路径没有；
// 这些规则未解锁时进度仍是 0，解锁后由作业写入库、接口回读。

import (
	"context"

	"jufe-algo/internal/ojdata/internal/achievement"
	"jufe-algo/internal/ojdata/internal/domain"

	"jufe-algo/internal/platform/clock"
)

// SignalUser is the eligible-user projection read-time progress needs.
type SignalUser struct {
	PasswordChangeCount int
}

// AchievementProgressRepo loads one user's Signals inputs.
//
// Every method mirrors the corresponding batch query in signals.sql so the read
// path and the hourly job cannot drift apart.
type AchievementProgressRepo interface {
	// GetSignalUser returns ok=false for users outside the Signals eligibility
	// rule (《统计怎么算》: ACTIVE, not deleted, not a teacher, not a test account).
	GetSignalUser(ctx context.Context, userID string) (SignalUser, bool, error)
	ListSignalEventsForUser(ctx context.Context, userID string) ([]domain.Event, error)
	ListSignalPlatformTotalsForUser(ctx context.Context, userID string) ([]domain.PlatformTotal, error)
	GetSignalTeamAggregateForUser(ctx context.Context, userID string) (domain.TeamAgg, error)
}

// AchievementProgressService computes badge progress while reading.
type AchievementProgressService struct {
	repo  AchievementProgressRepo
	clock clock.Clock
}

// NewAchievementProgressService wires the read-time progress computer.
func NewAchievementProgressService(repo AchievementProgressRepo, clock clock.Clock) *AchievementProgressService {
	return &AchievementProgressService{repo: repo, clock: clock}
}

// Progress returns every rule's current progress, keyed by badge key.
//
// Ineligible users get an empty map: the job never evaluates them (《统计怎么算》), so a
// non-zero progress would advertise an unlock that can never happen.
//
// Unlock state itself still comes from the hourly job, so a computed progress may
// reach its target on a badge that is not persisted as unlocked yet.
func (s *AchievementProgressService) Progress(ctx context.Context, userID string) (map[string]int, error) {
	user, eligible, err := s.repo.GetSignalUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !eligible {
		return map[string]int{}, nil
	}
	events, err := s.repo.ListSignalEventsForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	totals, err := s.repo.ListSignalPlatformTotalsForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	team, err := s.repo.GetSignalTeamAggregateForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	signals, _ := domain.ComputeUser(domain.UserInput{
		UserID: userID, PasswordChangeCount: user.PasswordChangeCount,
		Platforms: totals, Events: events, Team: team,
	}, s.clock.Now())
	progress := make(map[string]int, len(achievement.Keys()))
	for _, result := range achievement.EvaluateAll(signals) {
		progress[result.Key] = result.Progress
	}
	return progress, nil
}
