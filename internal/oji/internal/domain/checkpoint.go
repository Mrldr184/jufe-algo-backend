package domain

// 增量抓取的 checkpoint 口径（08 §2.7-2；I-168 裁决）。
//
// oj.sync_states.checkpoint 是**平台自己的**增量断点，单位由平台决定，绝不能跨平台复用：
//   - CodeForces：已入库的最新提交号（十进制字符串）。user.status 的 id 单调递增，
//     增量抓取从 1 开始翻页直到遇到 <= checkpoint 的行，再滤掉旧行；
//   - AtCoder：已入库的最新提交 epoch 秒（十进制字符串），即 atcoder-api v3 的
//     from_second 下界（含）。首次全量抓取后必须**立即写回**，否则下一次会退化成全量；
//   - NowCoder / LeetCode：由各自的 fetcher 约定（I-168 待定）。LeetCode 只有生涯汇总
//     与最近提交，没有全量流水，因此 checkpoint 恒为空（每次都是聚合重算，幂等）；
//   - 插件平台（洛谷/QOJ）的断点由插件同步会话维护，服务端抓取不写。
//
// 所有平台的共同规则：**checkpoint 只前进、不回退**。空批次、解析失败、乱序投递都保留
// 旧值——宁可下次多抓，绝不因为一次异常把断点推回过去导致重复全量。

import (
	"strconv"
	"strings"
	"time"
)

// CheckpointPlatform* are the stored platform codes whose checkpoint rule is fixed.
const (
	CheckpointPlatformCodeForces = "CODEFORCES"
	CheckpointPlatformAtCoder    = "ATCODER"
)

// CheckpointSubmission is the minimum a fetched submission must expose for the
// checkpoint math (the pipeline maps fetch.Submission onto it).
type CheckpointSubmission struct {
	ExternalSubmitID string
	SubmittedAt      time.Time
}

// CheckpointAfter returns the checkpoint to persist after a successful fetch.
//
// previous is the stored value, submissions is the batch just applied. Platforms
// without a defined rule keep the previous value (见包注释).
func CheckpointAfter(platform, previous string, submissions []CheckpointSubmission) string {
	switch normalizePlatform(platform) {
	case CheckpointPlatformCodeForces:
		return advanceCheckpoint(previous, submissions, submitIDValue)
	case CheckpointPlatformAtCoder:
		return advanceCheckpoint(previous, submissions, submittedAtValue)
	default:
		return previous
	}
}

// advanceCheckpoint keeps the maximum numeric value seen, never below previous.
func advanceCheckpoint(previous string, submissions []CheckpointSubmission,
	value func(CheckpointSubmission) (int64, bool)) string {
	best, found := parseCheckpointNumber(previous)
	for _, submission := range submissions {
		current, ok := value(submission)
		if !ok {
			continue
		}
		if !found || current > best {
			best, found = current, true
		}
	}
	if !found {
		return previous
	}
	return strconv.FormatInt(best, 10)
}

// submitIDValue is the CodeForces rule: the decimal submission id.
func submitIDValue(submission CheckpointSubmission) (int64, bool) {
	return parseCheckpointNumber(submission.ExternalSubmitID)
}

// submittedAtValue is the AtCoder rule: the submission epoch second.
func submittedAtValue(submission CheckpointSubmission) (int64, bool) {
	if submission.SubmittedAt.IsZero() {
		return 0, false
	}
	return submission.SubmittedAt.Unix(), true
}

// parseCheckpointNumber parses one non-negative decimal checkpoint value.
func parseCheckpointNumber(raw string) (int64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	value, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || value < 0 {
		return 0, false
	}
	return value, true
}

// normalizePlatform upper-cases a stored or canonical platform code: the fetch
// pipeline holds the DB enum ("CODEFORCES") while a fetcher reports "CodeForces".
func normalizePlatform(platform string) string {
	return strings.ToUpper(strings.TrimSpace(platform))
}
