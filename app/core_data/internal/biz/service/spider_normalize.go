package service

import (
	"fmt"
	"jufe-algo/app/core_data/internal/data/model"
	"strings"
)

// NormalizeVerdict 把各平台原始判题状态归一化成 9 值枚举：
// AC/WA/TLE/MLE/RE/CE/OLE/PE/UNKNOWN。
// 未知或判题中状态一律返回 UNKNOWN，原始文本保留在 raw_status 列。
func NormalizeVerdict(raw string) string {
	status := strings.TrimSpace(raw)
	if status == "" {
		return "UNKNOWN"
	}
	upper := strings.ToUpper(status)

	switch {
	// “部分正确/PARTIAL”必须先于“正确→AC”判定，否则会被误判成 AC
	case strings.Contains(status, "部分正确") || strings.Contains(upper, "PARTIAL"):
		return "WA"
	case upper == "AC" || upper == "OK" || upper == "ACCEPTED" || status == "✓":
		return "AC"
	case isFullScoreStatus(upper) || strings.Contains(status, "✓") ||
		strings.Contains(status, "正确") || strings.Contains(status, "通过"):
		return "AC"
	case upper == "WA" || strings.HasPrefix(upper, "WRONG") || strings.Contains(status, "答案错误"):
		return "WA"
	case upper == "TLE" || strings.Contains(upper, "TIME LIMIT") || strings.Contains(upper, "TIME_LIMIT") ||
		strings.Contains(status, "超时"):
		return "TLE"
	case upper == "MLE" || strings.Contains(upper, "MEMORY LIMIT") || strings.Contains(upper, "MEMORY_LIMIT") ||
		strings.Contains(status, "超内存") || strings.Contains(status, "内存超限"):
		return "MLE"
	case upper == "RE" || strings.Contains(upper, "RUNTIME") || strings.Contains(status, "运行错误"):
		return "RE"
	case upper == "CE" || strings.Contains(upper, "COMPIL") || strings.Contains(status, "编译错误"):
		return "CE"
	case upper == "OLE" || strings.Contains(upper, "OUTPUT LIMIT") || strings.Contains(upper, "OUTPUT_LIMIT") ||
		strings.Contains(status, "输出超限"):
		return "OLE"
	case upper == "PE" || strings.Contains(upper, "PRESENTATION") || strings.Contains(status, "格式错误"):
		return "PE"
	default:
		return "UNKNOWN"
	}
}

// isFullScoreStatus 精确匹配 100 分满分状态（入参已 ToUpper）。
// 不能用 strings.HasPrefix(upper, "100")：那会把 "100/200"（部分分）误判成 AC。
func isFullScoreStatus(upper string) bool {
	switch upper {
	case "100", "100/100", "100 PTS", "100 分", "100分":
		return true
	default:
		return false
	}
}

// BuildProblemKey 计算非空题目键：优先 trim 后的题目标识，为空回退 submitID。
func BuildProblemKey(problem, submitID string) string {
	key := strings.TrimSpace(problem)
	if key == "" {
		key = strings.TrimSpace(submitID)
	}
	return key
}

func normalizeFetchedSubmitLogs(userId int64, platform string, logs []model.SubmitLog) ([]model.SubmitLog, int, error) {
	normalized := make([]model.SubmitLog, 0, len(logs))
	indexBySubmitID := make(map[string]int, len(logs))
	skipped := 0

	for _, item := range logs {
		submitID := strings.TrimSpace(item.SubmitID)
		if submitID == "" || item.Time.IsZero() {
			skipped++
			continue
		}

		item.UserID = userId
		item.Platform = platform
		item.SubmitID = submitID
		item.ContestID = strings.TrimSpace(item.ContestID)
		item.ProblemName = strings.TrimSpace(item.ProblemName)
		item.Language = strings.TrimSpace(item.Language)
		item.RawStatus = strings.TrimSpace(item.RawStatus)
		item.Verdict = NormalizeVerdict(item.RawStatus)
		if key := strings.TrimSpace(item.ProblemKey); key != "" {
			item.ProblemKey = key
		} else {
			item.ProblemKey = BuildProblemKey(item.ProblemName, item.SubmitID)
		}

		if existingIndex, ok := indexBySubmitID[submitID]; ok {
			normalized[existingIndex] = item
			skipped++
			continue
		}
		indexBySubmitID[submitID] = len(normalized)
		normalized = append(normalized, item)
	}

	if len(logs) > 0 && len(normalized) == 0 {
		return nil, skipped, fmt.Errorf("%s 抓取结果全部无效，已拒绝写入", platform)
	}
	return normalized, skipped, nil
}
