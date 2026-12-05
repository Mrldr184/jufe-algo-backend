package service

// 平台赛历查询（C3，10 §2.6）：GET /v1/core/contest/calendar。
//
// 与「我参加的」contests/contest_participations 分表分接口：
//   - 本接口只读 contest_calendar（平台赛程，不依赖是否有学生参赛）；
//   - phase 不落库，查询时按 start_at/end_at 与 now() 计算后返回（避免存量 phase 过期）；
//   - 排序由 SQL 完成：upcoming=start_at ASC / ongoing=end_at ASC / finished=start_at DESC，
//     并列 platform, platform_contest_id；phase=all 兜底 start_at ASC；
//   - lastSyncedAt = 筛选后的平台集合的 MAX(last_seen_at)（unix 秒，无数据 0，不受 from/to 影响）。

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"
	spiderpkg "jufe-algo/app/core_data/internal/spider"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
)

const (
	contestCalendarDefaultFromDays = 7
	contestCalendarDefaultToDays   = 30
	contestCalendarDefaultLimit    = 50
	contestCalendarMaxLimit        = 200
)

// 合法的 phase 取值（缺省 all）。
var contestCalendarPhases = map[string]struct{}{
	"upcoming": {},
	"ongoing":  {},
	"finished": {},
	"all":      {},
}

// ContestCalendarQuery 是接口查询参数（limit/offset 由 handler 解析后传入）。
type ContestCalendarQuery struct {
	From        int64  // unix 秒；0=缺省 now-7d
	To          int64  // unix 秒；0=缺省 now+30d
	PlatformCSV string // 逗号分隔平台名；空=全部
	Phase       string // upcoming/ongoing/finished/all；空=all
	Limit       int64  // 0=缺省 50；允许 1~200
	Offset      int64
}

// ContestCalendarItem 是响应里的单场比赛（字段与 10 §2.6 一致，时间统一 unix 秒）。
type ContestCalendarItem struct {
	ID                int64  `json:"id"`
	Platform          string `json:"platform"`
	PlatformContestID string `json:"platformContestId"`
	Title             string `json:"title"`
	URL               string `json:"url"`
	StartAt           int64  `json:"startAt"`
	DurationSeconds   int    `json:"durationSeconds"`
	EndAt             int64  `json:"endAt"`
	RuleType          string `json:"ruleType"`
	Kind              string `json:"kind"`
	Phase             string `json:"phase"`
	Source            string `json:"source"`
}

// ContestCalendarData 是响应 data 字段。
type ContestCalendarData struct {
	Items        []ContestCalendarItem `json:"items"`
	Total        int64                 `json:"total"`
	LastSyncedAt int64                 `json:"lastSyncedAt"`
}

// ContestCalendarResponse 是接口响应。
type ContestCalendarResponse struct {
	Code    int64               `json:"code"`
	Message string              `json:"message"`
	Data    ContestCalendarData `json:"data"`
}

// NormalizedContestCalendarQuery 是归一化后的查询条件（时间已转 time.Time）。
type NormalizedContestCalendarQuery struct {
	From      time.Time
	To        time.Time
	Platforms []string
	Phase     string
	Limit     int
	Offset    int
}

// contestCalendarStore 是 service 对 DAL 的最小依赖（单测可 fake）。
type contestCalendarStore interface {
	List(ctx context.Context, filter dal.ContestCalendarListFilter) ([]model.ContestEvent, int64, error)
	LastSyncedAt(ctx context.Context, platforms []string) (*time.Time, error)
}

// ContestCalendarService 是平台赛历查询服务。
type ContestCalendarService struct {
	store contestCalendarStore
	now   func() time.Time
}

// NewContestCalendarService 构造赛历查询服务。
func NewContestCalendarService(store *dal.ContestCalendarDal) *ContestCalendarService {
	return &ContestCalendarService{store: store, now: time.Now}
}

// NormalizeContestCalendarQuery 归一化并校验查询参数（纯函数，单测覆盖缺省/边界/非法值）。
func NormalizeContestCalendarQuery(query ContestCalendarQuery, now time.Time) (NormalizedContestCalendarQuery, error) {
	result := NormalizedContestCalendarQuery{Limit: contestCalendarDefaultLimit}

	if query.From < 0 || query.To < 0 {
		return result, errors.BadRequest("参数错误", "from/to 必须为 unix 秒时间戳")
	}
	if query.From == 0 {
		result.From = now.Add(-contestCalendarDefaultFromDays * 24 * time.Hour)
	} else {
		result.From = time.Unix(query.From, 0)
	}
	if query.To == 0 {
		result.To = now.Add(contestCalendarDefaultToDays * 24 * time.Hour)
	} else {
		result.To = time.Unix(query.To, 0)
	}
	if result.From.After(result.To) {
		return result, errors.BadRequest("参数错误", "from 不能晚于 to")
	}

	phase := strings.ToLower(strings.TrimSpace(query.Phase))
	if phase == "" {
		phase = "all"
	}
	if _, ok := contestCalendarPhases[phase]; !ok {
		return result, errors.BadRequest("参数错误", "phase 仅支持 upcoming/ongoing/finished/all")
	}
	result.Phase = phase

	platforms, err := normalizeContestCalendarPlatforms(query.PlatformCSV)
	if err != nil {
		return result, err
	}
	result.Platforms = platforms

	if query.Limit < 0 || query.Limit > contestCalendarMaxLimit {
		return result, errors.BadRequest("参数错误", fmt.Sprintf("limit 必须在 1~%d 之间", contestCalendarMaxLimit))
	}
	if query.Limit > 0 {
		result.Limit = int(query.Limit)
	}
	if query.Offset < 0 {
		return result, errors.BadRequest("参数错误", "offset 不能为负数")
	}
	result.Offset = int(query.Offset)
	return result, nil
}

// normalizeContestCalendarPlatforms 解析平台 CSV：去空、CanonicalPlatform 归一、去重；非法平台 400。
func normalizeContestCalendarPlatforms(csv string) ([]string, error) {
	raw := strings.TrimSpace(csv)
	if raw == "" {
		return nil, nil
	}
	seen := make(map[string]struct{})
	platforms := make([]string, 0, 3)
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		canonical, ok := spiderpkg.CanonicalPlatform(name)
		if !ok {
			return nil, errors.BadRequest("参数错误", "不支持的 platform: "+name)
		}
		if _, exists := seen[canonical]; exists {
			continue
		}
		seen[canonical] = struct{}{}
		platforms = append(platforms, canonical)
	}
	return platforms, nil
}

// contestCalendarPhase 计算单场比赛的 phase（前后端统一以服务端 now 为准）。
func contestCalendarPhase(startAt, endAt, now time.Time) string {
	if now.Before(startAt) {
		return "upcoming"
	}
	if now.Before(endAt) {
		return "ongoing"
	}
	return "finished"
}

// List 查询赛历：未登录 401；参数非法 400；DB 失败 500（原始错误只进日志）。
func (s *ContestCalendarService) List(ctx context.Context, query ContestCalendarQuery) (*ContestCalendarResponse, error) {
	if _, err := requireSession(ctx); err != nil {
		return nil, err
	}
	now := s.now()
	normalized, err := NormalizeContestCalendarQuery(query, now)
	if err != nil {
		return nil, err
	}
	rows, total, err := s.store.List(ctx, dal.ContestCalendarListFilter{
		From:      normalized.From,
		To:        normalized.To,
		Platforms: normalized.Platforms,
		Phase:     normalized.Phase,
		Now:       now,
		Limit:     normalized.Limit,
		Offset:    normalized.Offset,
	})
	if err != nil {
		log.Errorf("ContestCalendarService.List: %v", err)
		return nil, errors.InternalServer("内部错误", "服务器内部错误，请稍后重试")
	}
	lastSyncedAt, err := s.store.LastSyncedAt(ctx, normalized.Platforms)
	if err != nil {
		log.Errorf("ContestCalendarService.LastSyncedAt: %v", err)
		return nil, errors.InternalServer("内部错误", "服务器内部错误，请稍后重试")
	}

	items := make([]ContestCalendarItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, ContestCalendarItem{
			ID:                row.ID,
			Platform:          row.Platform,
			PlatformContestID: row.PlatformContestID,
			Title:             row.Title,
			URL:               row.URL,
			StartAt:           row.StartAt.Unix(),
			DurationSeconds:   row.DurationSeconds,
			EndAt:             row.EndAt.Unix(),
			RuleType:          row.RuleType,
			Kind:              row.Kind,
			Phase:             contestCalendarPhase(row.StartAt, row.EndAt, now),
			Source:            row.Source,
		})
	}
	return &ContestCalendarResponse{
		Code:    0,
		Message: "获取比赛赛历成功",
		Data: ContestCalendarData{
			Items:        items,
			Total:        total,
			LastSyncedAt: unixOrZeroPtr(lastSyncedAt),
		},
	}, nil
}
