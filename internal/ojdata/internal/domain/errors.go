package domain

// OJD domain errors (problem codes per 《接口怎么走》).

import "jufe-algo/internal/platform/problem"

var (
	// ErrInvalidRange means heatmap "to" precedes "from".
	ErrInvalidRange = problem.ErrInvalid("热力图区间非法：to 必须不早于 from。")
	// ErrRangeTooLong means the range exceeds 366 days.
	ErrRangeTooLong = problem.ErrInvalid("热力图区间最多 366 天。")
	// ErrForbiddenView means the caller may not read another user's data.
	ErrForbiddenView = problem.ErrForbidden("没有权限查看该用户的数据。")
	// ErrSubmissionNotFound hides existence from unauthorized callers (《权限与可见性》).
	ErrSubmissionNotFound = problem.ErrNotFound("提交记录不存在。")
	// ErrContestNotFound is the 404 for an unknown or malformed contest id; it
	// replaced the misleading "提交记录不存在" mapping of the old matrix path.
	ErrContestNotFound = problem.ErrNotFound("比赛不存在。")
	// ErrUnsupportedInput is returned by problems/resolve when nothing is usable.
	ErrUnsupportedInput = problem.ErrInvalid("未提供可解析的题目链接或文本。")
)
