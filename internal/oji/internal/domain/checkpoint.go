package domain

// 增量抓取的 checkpoint 口径（《数据从哪里来》；I-168 裁决）。
//
// oj.sync_states.checkpoint 是**平台自己的**增量断点，单位由平台决定，绝不能跨平台复用：
//   - CodeForces：已入库的最新提交号（十进制字符串）。user.status 的 id 单调递增，
//     增量抓取从 1 开始翻页直到遇到 <= checkpoint 的行，再滤掉旧行；
//   - AtCoder：已入库的最新提交 epoch 秒（十进制字符串），即 atcoder-api v3 的
//     from_second 下界（含）。首次全量抓取后必须**立即写回**，否则下一次会退化成全量；
//   - NowCoder：已入库的最新 run 号（十进制字符串）。练习页按 run 号倒序，fetcher
//     翻到出现 <= checkpoint 的页再滤掉旧行，与 CodeForces 同构（run 号单调递增）。
//     不推进就被当成「首轮」：只读最新一页，两次成功同步之间超过一页的提交会丢；
//   - LeetCode：只有生涯汇总与最近提交、没有全量流水，checkpoint 恒为空
//     （每轮都是聚合重算，按快照幂等落库）；
//   - 插件平台（洛谷/QOJ）的断点由插件同步会话维护，服务端抓取不写。
//
// 所有平台的共同规则：**checkpoint 只前进、不回退**。空批次、解析失败、乱序投递都保留
// 旧值——宁可下次多抓，绝不因为一次异常把断点推回过去导致重复全量。
//
// checkpoint 的**推进边界**：只覆盖本轮已判定（终态）的行，且严格停在最早一条仍在评测
// （TESTING / 评测中 / verdict 为空）的行之下。评测中的行照常入库（用户立刻看得到），
// 但以 UNKNOWN 落库后不会被首写覆盖；增量抓取从 checkpoint 之后开始——越过它就再也抓
// 不到，UNKNOWN 永远改不回来。等平台给出终态，下一轮重抓、条件 upsert 改正、再推进断点。

import (
	"strconv"
	"strings"
	"time"

	"jufe-algo/internal/ojcatalog"
)

// CheckpointPlatform* are the stored platform codes whose checkpoint rule is fixed.
const (
	CheckpointPlatformCodeForces = ojcatalog.CodeForces
	CheckpointPlatformAtCoder    = ojcatalog.AtCoder
	CheckpointPlatformNowCoder   = ojcatalog.NowCoder
)

// CheckpointSubmission is the minimum a fetched submission must expose for the
// checkpoint math (the pipeline maps fetch.Submission onto it).
type CheckpointSubmission struct {
	ExternalSubmitID string
	SubmittedAt      time.Time
}

// CheckpointAfter returns the checkpoint to persist after a successful fetch.
//
// previous is the stored value. applied are the rows this round wrote with a final
// verdict — the only rows the checkpoint may cover. pending are rows the fetchers
// returned while the platform was still judging: they were persisted as UNKNOWN
// (visible immediately) but the next incremental fetch must return them again, so
// the advance stays strictly below the oldest of them. Platforms without a defined
// rule keep the previous value (见包注释).
func CheckpointAfter(platform, previous string, applied, pending []CheckpointSubmission) string {
	var value func(CheckpointSubmission) (int64, bool)
	switch normalizePlatform(platform) {
	case CheckpointPlatformCodeForces:
		value = submitIDValue
	case CheckpointPlatformAtCoder:
		value = submittedAtValue
	case CheckpointPlatformNowCoder:
		// 牛客的 run 号与 CF 提交号同构：十进制、单调递增、页面倒序。
		value = submitIDValue
	default:
		return previous
	}
	limit, hasLimit := oldestValue(pending, value)
	return advanceCheckpoint(previous, applied, limit, hasLimit, value)
}

// oldestValue returns the smallest parsable value of a batch: the oldest row, which
// is the first one the next incremental fetch would skip.
func oldestValue(submissions []CheckpointSubmission,
	value func(CheckpointSubmission) (int64, bool)) (int64, bool) {
	oldest, found := int64(0), false
	for _, submission := range submissions {
		current, ok := value(submission)
		if !ok {
			continue
		}
		if !found || current < oldest {
			oldest, found = current, true
		}
	}
	return oldest, found
}

// advanceCheckpoint keeps the maximum numeric value seen, never below previous and
// never at or above limit (limit = the oldest unfinished row; the next fetch starts
// strictly after the checkpoint, so an unfinished row must stay above it).
func advanceCheckpoint(previous string, submissions []CheckpointSubmission,
	limit int64, hasLimit bool, value func(CheckpointSubmission) (int64, bool)) string {
	best, found := parseCheckpointNumber(previous)
	for _, submission := range submissions {
		current, ok := value(submission)
		if !ok || (hasLimit && current >= limit) {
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
