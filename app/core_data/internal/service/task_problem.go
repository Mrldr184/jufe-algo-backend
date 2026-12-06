package service

// Phase 2：题目解析接口 + 判定口径对齐（canonical key ↔ 旧版 problem_key）。
//
// 设计：
//   - 解析（problem.ParseLink/UnifyKey）与「题目是否存在」解耦：解析不联网，存在性由
//     ProblemDal 反查 user_solved_problems 得到（known/solvers/mySolved/题名）；
//   - 判定时先把 task_items 的 canonical key 展开成「真实落库的旧版 key」再查 user_solved_problems，
//     命中后再统一回 canonical key 与 computeTaskProgress 对齐，兼容历史含题名 key 与手填题号。

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/app/core_data/internal/problem"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"golang.org/x/time/rate"
)

const (
	// maxResolveLines 单次解析最多行数（防止一次粘贴超长列表）。
	maxResolveLines = 20
	// resolvePerMinute 每用户每分钟解析次数上限。
	resolvePerMinute = 10
	// legacyLookupChunkSize 与 DAL normalizeLookupKeys 的 200 上限对齐。
	legacyLookupChunkSize = 200
)

// resolveLimiters 按用户维度限流（单进程单体足够，Nginx 再兜底）。
var resolveLimiters sync.Map // map[int64]*rate.Limiter

// problemLegacyLookup 是判定/解析依赖的题目反查能力（生产用 *dal.ProblemDal，单测可注入 fake）。
type problemLegacyLookup interface {
	LookupLegacyKeys(ctx context.Context, platform string, keys []string, userID int64) ([]dal.LegacyRow, error)
}

// ResolveProblemRequest POST /v1/core/problem/resolve 请求体。
type ResolveProblemRequest struct {
	Lines []string `json:"lines"`
}

// ResolveProblemData 解析结果。
type ResolveProblemData struct {
	Items    []problem.Info `json:"items"`
	Resolved int            `json:"resolved"`
	Failed   int            `json:"failed"`
}

// ResolveProblemReply POST /v1/core/problem/resolve 响应。
type ResolveProblemReply struct {
	Code    int64              `json:"code"`
	Message string             `json:"message"`
	Data    ResolveProblemData `json:"data"`
}

// allowResolve 判断某用户当前是否允许解析（每用户 10 次/分钟，burst 10）。
func allowResolve(userID int64) bool {
	if userID <= 0 {
		return true
	}
	value, _ := resolveLimiters.LoadOrStore(userID, rate.NewLimiter(rate.Every(time.Minute/resolvePerMinute), resolvePerMinute))
	return value.(*rate.Limiter).Allow()
}

// ResolveProblem 批量解析题目链接/题号：逐行解析 + 按平台批量反查 DB，返回已知/已做/题名等。
func (s *TaskService) ResolveProblem(ctx context.Context, req *ResolveProblemRequest) (*ResolveProblemReply, error) {
	sess, err := requireTaskSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || len(req.Lines) == 0 {
		return nil, kerrors.BadRequest("参数错误", "请至少粘贴一行链接或题号")
	}
	if len(req.Lines) > maxResolveLines {
		return nil, kerrors.BadRequest("参数错误", "一次最多解析 20 行")
	}
	if !allowResolve(sess.UserID) {
		return nil, kerrors.New(429, "TOO_MANY_REQUESTS", "解析过于频繁，请稍后再试")
	}

	type pendingKey struct {
		index    int
		platform problem.Platform
		key      string
	}
	items := make([]problem.Info, len(req.Lines))
	pending := make([]pendingKey, 0, len(req.Lines))
	keysByPlatform := make(map[problem.Platform][]string, 6)
	for i := range req.Lines {
		raw := strings.TrimSpace(req.Lines[i])
		info := problem.Info{Raw: raw, Source: "parsed"}
		link, parseErr := problem.ParseLink(raw)
		if parseErr != nil {
			info.ErrorCode = problem.CodeOf(parseErr)
			info.ErrorMessage = problem.MessageOf(parseErr)
			items[i] = info
			continue
		}
		info.Platform = link.Platform
		info.ProblemKey = link.Key
		info.ProblemURL = link.URL
		if !problem.IsTaskProblemPlatform(link.Platform) {
			info.ErrorCode = "PLATFORM_UNSUPPORTED"
			if link.Platform == problem.LeetCode {
				info.ErrorMessage = "力扣没有完整提交记录，只能用于刷题量或手动项"
			} else {
				info.ErrorMessage = "该平台不能作为指定题（仅支持 CodeForces/AtCoder/牛客/洛谷/QOJ）"
			}
			items[i] = info
			continue
		}
		info.OK = true
		items[i] = info
		pending = append(pending, pendingKey{index: i, platform: link.Platform, key: link.Key})
		keysByPlatform[link.Platform] = append(keysByPlatform[link.Platform], link.Key)
	}

	rowsByPlatform := make(map[problem.Platform]map[string][]dal.LegacyRow, len(keysByPlatform))
	for platform, keys := range keysByPlatform {
		if s.problemDal == nil {
			break
		}
		rows, lookupErr := s.problemDal.LookupLegacyKeys(ctx, string(platform), keys, sess.UserID)
		if lookupErr != nil {
			return nil, taskMappedError("解析题目失败", "TaskService.ResolveProblem.LookupLegacyKeys", lookupErr)
		}
		rowsByPlatform[platform] = groupRowsByCanonical(string(platform), rows)
	}
	for _, p := range pending {
		info := &items[p.index]
		rows := rowsByPlatform[p.platform][p.key]
		if len(rows) == 0 {
			continue
		}
		info.Known = true
		for _, row := range rows {
			info.Solvers += row.Solvers
			if row.MySolved {
				info.MySolved = true
			}
		}
		if name := legacyDisplayName(string(p.platform), rows); name != "" {
			info.ProblemName = name
			info.Source = "db"
		} else {
			info.Source = "mixed"
		}
	}

	resolved, failed := 0, 0
	for i := range items {
		if items[i].OK {
			resolved++
		} else {
			failed++
		}
	}
	return &ResolveProblemReply{
		Code:    0,
		Message: "解析完成",
		Data:    ResolveProblemData{Items: items, Resolved: resolved, Failed: failed},
	}, nil
}

// ---------------------------------------------------------------- 判定对齐

// canonicalProblemPairs 提取任务中所有指定题的 (platform, canonical key)，已去重。
func canonicalProblemPairs(items []model.TaskItem) [][2]string {
	pairs := make([][2]string, 0, len(items))
	seen := make(map[[2]string]struct{}, len(items))
	for i := range items {
		item := &items[i]
		if item.ItemType != model.TaskItemTypeProblem {
			continue
		}
		key := problem.UnifyKey(problem.Platform(item.Platform), item.ProblemKey)
		if key == "" {
			continue
		}
		pair := [2]string{item.Platform, key}
		if _, ok := seen[pair]; ok {
			continue
		}
		seen[pair] = struct{}{}
		pairs = append(pairs, pair)
	}
	return pairs
}

// expandedProblemPairs 把 canonical pair 展开成「canonical + 真实落库旧版 key」集合。
// 无 problemDal（单测裸装配）时退化为 canonical pairs。
func (s *TaskService) expandedProblemPairs(ctx context.Context, items []model.TaskItem) ([][2]string, error) {
	pairs := canonicalProblemPairs(items)
	if len(pairs) == 0 || s.problemDal == nil {
		return pairs, nil
	}
	rowsByPlatform, err := s.lookupLegacyRowsByPairs(ctx, pairs)
	if err != nil {
		return nil, err
	}
	return expandedPairsFromRows(pairs, rowsByPlatform), nil
}

// lookupLegacyRowsByPairs 按平台分组批量反查旧版 key（每平台 1 条 SQL）。
func (s *TaskService) lookupLegacyRowsByPairs(ctx context.Context, pairs [][2]string) (map[string][]dal.LegacyRow, error) {
	keysByPlatform := make(map[string][]string, len(pairs))
	for _, pair := range pairs {
		keysByPlatform[pair[0]] = append(keysByPlatform[pair[0]], pair[1])
	}
	result := make(map[string][]dal.LegacyRow, len(keysByPlatform))
	for platform, keys := range keysByPlatform {
		// 跨任务判定可能一次收集上千个 canonical key（Badge 最多 200 任务 × 50 items），
		// DAL 单条 SQL 的 IN 上限是 200，这里按块合并，避免静默截断导致误判未完成。
		merged := make([]dal.LegacyRow, 0, len(keys))
		for start := 0; start < len(keys); start += legacyLookupChunkSize {
			end := start + legacyLookupChunkSize
			if end > len(keys) {
				end = len(keys)
			}
			rows, err := s.problemDal.LookupLegacyKeys(ctx, platform, keys[start:end], 0)
			if err != nil {
				return nil, err
			}
			merged = append(merged, rows...)
		}
		result[platform] = merged
	}
	return result, nil
}

// expandedPairsFromRows 纯函数：canonical pairs ∪ 命中旧版 key（只保留 canonical 命中项），排序去重。
func expandedPairsFromRows(pairs [][2]string, rowsByPlatform map[string][]dal.LegacyRow) [][2]string {
	canonical := make(map[[2]string]struct{}, len(pairs))
	for _, pair := range pairs {
		canonical[pair] = struct{}{}
	}
	out := make([][2]string, 0, len(pairs))
	seen := make(map[[2]string]struct{}, len(pairs))
	add := func(pair [2]string) {
		if _, ok := seen[pair]; ok {
			return
		}
		seen[pair] = struct{}{}
		out = append(out, pair)
	}
	for _, pair := range pairs {
		add(pair)
	}
	for platform, rows := range rowsByPlatform {
		for _, row := range rows {
			canonicalKey := problem.UnifyKey(problem.Platform(platform), row.LegacyKey)
			if canonicalKey == "" {
				continue
			}
			if _, ok := canonical[[2]string{platform, canonicalKey}]; !ok {
				continue
			}
			add([2]string{platform, row.LegacyKey})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i][0] != out[j][0] {
			return out[i][0] < out[j][0]
		}
		return out[i][1] < out[j][1]
	})
	return out
}

// canonicalSolvedSet 把 ListSolvedPairs 返回的旧版 key 命中集合统一回 canonical key。
func canonicalSolvedSet(raw map[dal.SolvedPair]struct{}) map[dal.SolvedPair]struct{} {
	out := make(map[dal.SolvedPair]struct{}, len(raw))
	for pair := range raw {
		out[dal.SolvedPair{
			UserID:     pair.UserID,
			Platform:   pair.Platform,
			ProblemKey: problem.UnifyKey(problem.Platform(pair.Platform), pair.ProblemKey),
		}] = struct{}{}
	}
	return out
}

// groupRowsByCanonical 把某平台的旧版行按 canonical key 分组。
func groupRowsByCanonical(platform string, rows []dal.LegacyRow) map[string][]dal.LegacyRow {
	result := make(map[string][]dal.LegacyRow, len(rows))
	for _, row := range rows {
		key := problem.UnifyKey(problem.Platform(platform), row.LegacyKey)
		if key == "" {
			continue
		}
		result[key] = append(result[key], row)
	}
	return result
}

// legacyDisplayName 从旧版行还原题名：CF/牛客取旧版 key 空格后的题名，其余平台用 problem_name。
func legacyDisplayName(platform string, rows []dal.LegacyRow) string {
	for _, row := range rows {
		if platform == string(problem.CodeForces) || platform == string(problem.NowCoder) {
			if i := strings.IndexAny(row.LegacyKey, " 	"); i > 0 {
				if name := strings.TrimSpace(row.LegacyKey[i:]); name != "" {
					return name
				}
			}
		}
		name := strings.TrimSpace(row.ProblemName)
		if name == "" || name == row.LegacyKey {
			continue
		}
		if name == problem.UnifyKey(problem.Platform(platform), row.LegacyKey) {
			continue
		}
		return name
	}
	return ""
}
