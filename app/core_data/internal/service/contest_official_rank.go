package service

import (
	"context"
	"cwxu-algo/app/core_data/internal/data/model"
	"cwxu-algo/app/core_data/internal/spider"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"golang.org/x/sync/errgroup"
)

const (
	// atCoderOfficialRankConcurrency AtCoder 用户 history 拉取并发度（API-06/07 限速）。
	atCoderOfficialRankConcurrency = 4
	// atCoderOfficialRankRequestTimeout 单个用户 history 请求超时。
	atCoderOfficialRankRequestTimeout = 8 * time.Second
)

// atCoderOfficialRankTimeout 是一场比赛全部参赛者官方名次拉取的整体超时。
// 变量而非常量：单测下调以覆盖超时分支。
var atCoderOfficialRankTimeout = 10 * time.Second

// fetchAtCoderRankFn 拉取单个 AtCoder 用户在指定比赛中的官方名次；单测可替换以免真实网络。
var fetchAtCoderRankFn = fetchAtCoderOfficialRank

var (
	atCoderUserHistoryCache     = newTTLCache[[]atCoderUserHistoryItem](6 * time.Hour)
	codeforcesOfficialRankCache = newTTLCache[map[string]int](6 * time.Hour)
)

type atCoderUserHistoryItem struct {
	Place             int    `json:"Place"`
	ContestScreenName string `json:"ContestScreenName"`
	ContestName       string `json:"ContestName"`
	EndTime           string `json:"EndTime"`
}

func (c ContestLogService) applyAtCoderOfficialRanks(ctx context.Context, contestID string, logs []model.ContestLog) {
	if contestID == "" || len(logs) == 0 {
		return
	}
	userIDs := collectContestUserIDs(logs)
	if len(userIDs) == 0 {
		return
	}

	// 平台名先归一为 PascalCase 再等值匹配，避免 LOWER(platform) 导致索引失效。
	platform, ok := spider.CanonicalPlatform(spider.AtCoder)
	if !ok {
		log.Errorf("applyAtCoderOfficialRanks: invalid platform constant %q", spider.AtCoder)
		return
	}
	var platforms []model.Platform
	if err := c.db.WithContext(ctx).
		Where("platform = ? AND user_id IN ?", platform, userIDs).
		Find(&platforms).Error; err != nil {
		log.Errorf("load atcoder bindings failed: %v", err)
		return
	}
	usernameByUser := map[int64]string{}
	for _, item := range platforms {
		username := strings.TrimSpace(item.Username)
		if username != "" {
			usernameByUser[item.UserID] = username
		}
	}
	if len(usernameByUser) == 0 {
		return
	}

	rankByUser := fetchAtCoderRanksConcurrently(ctx, contestID, usernameByUser)
	if len(rankByUser) == 0 {
		return
	}
	for i := range logs {
		if rank, ok := rankByUser[logs[i].UserID]; ok && rank > 0 {
			logs[i].Rank = rank
		}
	}
}

// fetchAtCoderRanksConcurrently 并发拉取参赛用户的 AtCoder 官方名次。
//
// AtCoder 只能按用户逐个请求 history/json，串行 N 个用户会把尾延迟放大到 8s*N（API-06/07）：
//   - 并发度固定 4（SetLimit），在明显压低耗时同时不给 AtCoder 造成过大压力；
//   - 整体 10s 超时（atCoderOfficialRankTimeout），超时通过 context 取消在途 HTTP 请求；
//   - 单用户失败（网络错误 / 404 / 解析失败）只记录日志并跳过，不影响其他用户与整体响应。
func fetchAtCoderRanksConcurrently(ctx context.Context, contestID string, usernameByUser map[int64]string) map[int64]int {
	rankByUser := make(map[int64]int, len(usernameByUser))
	if len(usernameByUser) == 0 {
		return rankByUser
	}

	timeoutCtx, cancel := context.WithTimeout(ctx, atCoderOfficialRankTimeout)
	defer cancel()
	g, gctx := errgroup.WithContext(timeoutCtx)
	g.SetLimit(atCoderOfficialRankConcurrency)
	client := &http.Client{Timeout: atCoderOfficialRankRequestTimeout}

	var mu sync.Mutex
	for userID, username := range usernameByUser {
		userID, username := userID, username
		g.Go(func() error {
			rank, ok := fetchAtCoderRankFn(gctx, client, contestID, username)
			if !ok {
				// 未参赛 / 请求失败都返回 false：请求错误已在 fetchAtCoderOfficialRank 内 Errorf 记录，
				// 这里是"未取到名次"的常规跳过，用 Debug 避免每场比赛刷大量告警日志。
				log.Debugf("AtCoder 未取到官方名次，跳过 user=%d contest=%s", userID, contestID)
				return nil
			}
			mu.Lock()
			rankByUser[userID] = rank
			mu.Unlock()
			return nil
		})
	}
	// 所有任务恒返回 nil，因此 Wait 只在全部完成或整体超时后返回；超时由 gctx 取消在途请求。
	_ = g.Wait()
	return rankByUser
}

func (c ContestLogService) applyCodeforcesOfficialRanks(ctx context.Context, contestID string, logs []model.ContestLog) {
	if contestID == "" || len(logs) == 0 {
		return
	}
	userIDs := collectContestUserIDs(logs)
	if len(userIDs) == 0 {
		return
	}

	// 平台名先归一为 PascalCase 再等值匹配，避免 LOWER(platform) 导致索引失效。
	platform, ok := spider.CanonicalPlatform(spider.CodeForces)
	if !ok {
		log.Errorf("applyCodeforcesOfficialRanks: invalid platform constant %q", spider.CodeForces)
		return
	}
	var platforms []model.Platform
	if err := c.db.WithContext(ctx).
		Where("platform = ? AND user_id IN ?", platform, userIDs).
		Find(&platforms).Error; err != nil {
		log.Errorf("load codeforces bindings failed: %v", err)
		return
	}
	handleByUser := map[int64]string{}
	for _, item := range platforms {
		handle := normalizeCodeforcesHandle(item.Username)
		if handle != "" {
			handleByUser[item.UserID] = handle
		}
	}
	if len(handleByUser) == 0 {
		return
	}

	rankByHandle, err := fetchCodeforcesOfficialRankMap(contestID)
	if err != nil {
		log.Errorf("fetch codeforces official rank map failed contest=%s: %v", contestID, err)
		return
	}
	if len(rankByHandle) == 0 {
		return
	}
	for i := range logs {
		handle := handleByUser[logs[i].UserID]
		if rank, ok := rankByHandle[handle]; ok && rank > 0 {
			logs[i].Rank = rank
		} else {
			// Codeforces official standings are the source of truth for contest
			// rank. If a bound handle is not in the official standings, the user
			// only has local/upsolve records and must not keep a stale crawled rank.
			logs[i].Rank = 0
		}
	}
}

func fetchCodeforcesOfficialRankMap(contestID string) (map[string]int, error) {
	cacheKey := strings.ToLower(strings.TrimSpace(contestID))
	if cached, ok := codeforcesOfficialRankCache.Get(cacheKey); ok {
		return cached, nil
	}
	standings, err := fetchCodeforcesStandings(contestID)
	if err != nil {
		return nil, err
	}
	rankByHandle := map[string]int{}
	for _, row := range standings.Result.Rows {
		if row.Rank <= 0 {
			continue
		}
		for _, member := range row.Party.Members {
			handle := normalizeCodeforcesHandle(member.Handle)
			if handle == "" {
				continue
			}
			if _, exists := rankByHandle[handle]; !exists {
				rankByHandle[handle] = row.Rank
			}
		}
	}
	codeforcesOfficialRankCache.SetWithTTL(cacheKey, rankByHandle, codeforcesStandingsTTL(standings))
	return rankByHandle, nil
}

func normalizeCodeforcesHandle(handle string) string {
	return strings.ToLower(strings.TrimSpace(handle))
}

func fetchAtCoderOfficialRank(ctx context.Context, client *http.Client, contestID string, username string) (int, bool) {
	history, err := fetchAtCoderUserHistory(ctx, client, username)
	if err != nil {
		log.Errorf("fetch atcoder user history failed user=%s: %v", username, err)
		return 0, false
	}
	for _, item := range history {
		if item.Place <= 0 {
			continue
		}
		if atCoderHistoryMatchesContest(contestID, item) {
			return item.Place, true
		}
	}
	return 0, false
}

func fetchAtCoderUserHistory(ctx context.Context, client *http.Client, username string) ([]atCoderUserHistoryItem, error) {
	cacheKey := strings.ToLower(strings.TrimSpace(username))
	if cached, ok := atCoderUserHistoryCache.Get(cacheKey); ok {
		return cached, nil
	}
	u := "https://atcoder.jp/users/" + url.PathEscape(username) + "/history/json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "WUST-ACM-Tracker/1.1 (+https://github.com/WUSTACM/WUST-Algo-tracker)")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("history status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var history []atCoderUserHistoryItem
	if err := json.Unmarshal(body, &history); err != nil {
		return nil, err
	}
	atCoderUserHistoryCache.Set(cacheKey, history)
	return history, nil
}

func atCoderHistoryMatchesContest(contestID string, item atCoderUserHistoryItem) bool {
	contestID = strings.ToLower(strings.TrimSpace(contestID))
	if contestID == "" {
		return false
	}
	screenName := strings.ToLower(strings.TrimSpace(item.ContestScreenName))
	return screenName == contestID+".contest.atcoder.jp" ||
		strings.HasPrefix(screenName, contestID+".")
}
