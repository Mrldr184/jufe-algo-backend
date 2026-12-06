package dal

// Phase 2：题目解析的 DAL 反查层。
//
// 任务判定需要把「统一题号（canonical key）」映射回 user_solved_problems 里真实落库的
// 旧版 problem_key（CF/牛客的 key 含题名，如 "1679-B Problem Name"）。本文件只做只读反查，
// 不 JOIN user 模块的表、不联网。

import (
	"context"
	"fmt"
	"strings"

	"jufe-algo/app/core_data/internal/data"

	"gorm.io/gorm"
)

// LegacyRow 是 user_solved_problems 中与某个 canonical key 对应的旧版题号聚合行。
type LegacyRow struct {
	LegacyKey   string `gorm:"column:problem_key"`
	ProblemName string `gorm:"column:problem_name"`
	Solvers     int64  `gorm:"column:solvers"`
	MySolved    bool   `gorm:"column:my_solved"`
}

// ProblemDal 题目反查数据访问。
type ProblemDal struct {
	db *gorm.DB
}

// NewProblemDal 构造题目反查 DAL。
func NewProblemDal(d *data.Data) *ProblemDal {
	return &ProblemDal{db: d.DB}
}

// LookupLegacyKeys 按 canonical key 反查 user_solved_problems 中真实落库的旧版 key。
//
// 匹配规则（参数化，不拼用户输入）：
//   - problem_key 精确命中 keys；或
//   - CF / 牛客追加「key + 空格 + %」前缀匹配（这两个平台旧版 key 形如 "1679-B 题名"）；
//   - 其他平台不做 LIKE，避免 AtCoder/Luogu 的 "_" 等被当成通配符。
//
// 返回按 problem_key 聚合的行：problem_name 取最小非空值、solvers 为去重人数、
// mySolved 表示 userID 本人是否 AC（userID<=0 时恒 false）。
func (d *ProblemDal) LookupLegacyKeys(ctx context.Context, platform string, keys []string, userID int64) ([]LegacyRow, error) {
	if d == nil || d.db == nil {
		return nil, fmt.Errorf("problem dal: 数据库未初始化")
	}
	platform = strings.TrimSpace(platform)
	normalized := normalizeLookupKeys(keys)
	if platform == "" || len(normalized) == 0 {
		return nil, nil
	}
	query, args := buildLegacyLookupQuery(platform, normalized, userID)
	rows := make([]LegacyRow, 0)
	if err := d.db.WithContext(ctx).Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// buildLegacyLookupQuery 构造反查 SQL 与参数（纯函数，便于单测校验占位符/参数顺序）。
func buildLegacyLookupQuery(platform string, keys []string, userID int64) (string, []any) {
	prefixes := legacyKeyPrefixes(platform, keys)
	conds := make([]string, 0, 1+len(prefixes))
	args := make([]any, 0, 2+len(keys)+len(prefixes))
	// SELECT 里的 user_id 参数排在最前，其次是 platform。
	args = append(args, userID, platform)
	conds = append(conds, "problem_key IN ("+placeholders(len(keys))+")")
	for _, key := range keys {
		args = append(args, key)
	}
	for _, prefix := range prefixes {
		conds = append(conds, "problem_key LIKE ?")
		args = append(args, prefix)
	}
	query := "SELECT problem_key, MIN(problem_name) AS problem_name, " +
		"COUNT(DISTINCT user_id) AS solvers, BOOL_OR(user_id = ?) AS my_solved " +
		"FROM user_solved_problems WHERE platform = ? AND (" + strings.Join(conds, " OR ") + ") " +
		"GROUP BY problem_key ORDER BY problem_key"
	return query, args
}

// legacyKeyPrefixes 返回需要「前缀 + 空格」匹配的平台前缀；仅 CF / 牛客。
func legacyKeyPrefixes(platform string, keys []string) []string {
	switch platform {
	case "CodeForces", "NowCoder":
	default:
		return nil
	}
	prefixes := make([]string, 0, len(keys))
	for _, key := range keys {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		prefixes = append(prefixes, trimmed+" %")
	}
	return prefixes
}

// normalizeLookupKeys 去空白、去重并限制上限（防超长 IN 列表）。
func normalizeLookupKeys(keys []string) []string {
	const maxLookupKeys = 200
	out := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
		if len(out) >= maxLookupKeys {
			break
		}
	}
	return out
}
