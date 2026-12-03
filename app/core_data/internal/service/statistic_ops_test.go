package service

import (
	"reflect"
	"strings"
	"testing"

	"cwxu-algo/app/core_data/internal/data/model"
	spiderpkg "cwxu-algo/app/core_data/internal/spider"
)

// policyText 把口径说明切片拼成一段文本，便于按关键词断言三种动态文案。
func policyText(policy []string) string {
	return strings.Join(policy, "\n")
}

// TestStatisticCountPolicyLeetCodeRecentLogsSource 断言 docs/11 §二 P1#4：
// 力扣口径说明按 user_platform_stats.recent_logs_source 动态生成三种文案，
// 降级为 15 条纯 AC 时绝不误称「最近 30 条全状态」。
func TestStatisticCountPolicyLeetCodeRecentLogsSource(t *testing.T) {
	cases := []struct {
		name    string
		source  string
		needles []string
		absent  []string
	}{
		{
			name:    "recent_submissions 最近 30 条全状态",
			source:  spiderpkg.RecentLogsSourceRecentSubmissions,
			needles: []string{"生涯总数", "最近 30 条提交", "AC/WA/TLE", "不造假行"},
			absent:  []string{"最近 15 条 AC"},
		},
		{
			name:    "recent_ac 兜底最近 15 条 AC",
			source:  spiderpkg.RecentLogsSourceRecentAC,
			needles: []string{"生涯总数", "兜底接口", "最近 15 条 AC"},
			absent:  []string{"最近 30 条提交"},
		},
		{
			name:    "尚未同步",
			source:  "",
			needles: []string{"生涯汇总", "不提供全历史流水", "不造假行"},
			absent:  []string{"最近 30 条提交", "最近 15 条 AC"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := policyText(statisticCountPolicy("LeetCode", tc.source))
			for _, needle := range tc.needles {
				if !strings.Contains(text, needle) {
					t.Fatalf("力扣口径 %q 缺少关键词 %q:\n%s", tc.name, needle, text)
				}
			}
			for _, needle := range tc.absent {
				if strings.Contains(text, needle) {
					t.Fatalf("力扣口径 %q 不应出现 %q:\n%s", tc.name, needle, text)
				}
			}
		})
	}

	// recent_logs_source 入库值理论上只有小写常量，仍做 trim/大小写归一兜底。
	trimmed := policyText(statisticCountPolicy("leetcode", "  RECENT_AC  "))
	if !strings.Contains(trimmed, "最近 15 条 AC") {
		t.Fatalf("recent_logs_source 归一化失败，未命中兜底口径:\n%s", trimmed)
	}
}

// TestStatisticCountPolicyOtherPlatformsUnaffected 断言除力扣外的平台口径保持原文案，
// 不受 recent_logs_source 取值影响（避免把力扣文案误挂到别的平台）。
func TestStatisticCountPolicyOtherPlatformsUnaffected(t *testing.T) {
	platforms := []string{"LuoGu", "CodeForces", "NowCoder", "QOJ", "AtCoder"}
	for _, platform := range platforms {
		unsynced := policyText(statisticCountPolicy(platform, ""))
		synced := policyText(statisticCountPolicy(platform, spiderpkg.RecentLogsSourceRecentSubmissions))
		if unsynced != synced {
			t.Fatalf("非力扣平台 %s 口径不应随 recent_logs_source 变化:\n%s\n---\n%s", platform, unsynced, synced)
		}
		if strings.Contains(unsynced, "力扣") {
			t.Fatalf("非力扣平台 %s 口径不应出现力扣文案:\n%s", platform, unsynced)
		}
	}

	codeforces := policyText(statisticCountPolicy("CodeForces", ""))
	if !strings.Contains(codeforces, "Codeforces 基于 user.status API") {
		t.Fatalf("Codeforces 原文案丢失:\n%s", codeforces)
	}
}

// TestLeetcodeAuditNotesRecentLogsSource 断言 SpiderAudit 的力扣审计说明同样按实际来源动态生成。
func TestLeetcodeAuditNotesRecentLogsSource(t *testing.T) {
	cases := []struct {
		name    string
		source  string
		needles []string
		absent  []string
	}{
		{
			name:    "recent_submissions",
			source:  spiderpkg.RecentLogsSourceRecentSubmissions,
			needles: []string{"最近 30 条提交", "AC/WA/TLE", "不含合成假行"},
			absent:  []string{"最近 15 条 AC"},
		},
		{
			name:    "recent_ac",
			source:  spiderpkg.RecentLogsSourceRecentAC,
			needles: []string{"兜底接口", "最近 15 条 AC"},
			absent:  []string{"最近 30 条提交"},
		},
		{
			name:    "尚未同步",
			source:  "",
			needles: []string{"不提供全历史流水", "不含合成假行"},
			absent:  []string{"最近 30 条提交", "最近 15 条 AC"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := policyText(leetcodeAuditNotes(tc.source))
			for _, needle := range tc.needles {
				if !strings.Contains(text, needle) {
					t.Fatalf("力扣审计说明 %q 缺少关键词 %q:\n%s", tc.name, needle, text)
				}
			}
			for _, needle := range tc.absent {
				if strings.Contains(text, needle) {
					t.Fatalf("力扣审计说明 %q 不应出现 %q:\n%s", tc.name, needle, text)
				}
			}
		})
	}
}

// TestAuditNotesMergeCareerCounts 断言抓取审计说明使用合并后的生涯数，且力扣动态说明会拼进 notes。
func TestAuditNotesMergeCareerCounts(t *testing.T) {
	audit := SpiderAuditItem{
		RawSubmitCount:      1362,
		DistinctSubmitCount: 15,
		AcceptedSubmitCount: 698,
		DistinctAcCount:     394,
	}
	notes := policyText(auditNotes("LeetCode", spiderpkg.RecentLogsSourceRecentSubmissions, audit))
	for _, needle := range []string{"库内原始提交 1362 条", "AC 提交 698 条", "最近 30 条提交"} {
		if !strings.Contains(notes, needle) {
			t.Fatalf("力扣审计说明缺少 %q:\n%s", needle, notes)
		}
	}

	// 非力扣平台不带力扣动态说明。
	notes = policyText(auditNotes("LuoGu", spiderpkg.RecentLogsSourceRecentSubmissions, audit))
	if strings.Contains(notes, "力扣") {
		t.Fatalf("洛谷审计说明不应出现力扣文案:\n%s", notes)
	}
}

// TestMergeLeetCodePlatformDetail 断言 B4：只用 3 个官方生涯精确值覆盖平台明细汇总，
// 去重提交题/去重过滤保持真实 submit_logs 已抓值，且 ups 更小时不缩水。
func TestMergeLeetCodePlatformDetail(t *testing.T) {
	summary := StatisticPlatformSummary{
		RawSubmits:        30,
		AcceptedSubmits:   30,
		DistinctSubmitted: 15,
		DistinctAc:        15,
		FilteredDuplicate: 15,
		FilteredInvalid:   2,
	}
	mergeLeetCodePlatformDetail(&summary, &model.UserPlatformStats{
		TotalSubmits: 1362,
		AcSubmits:    698,
		TotalAc:      394,
	})
	if summary.RawSubmits != 1362 || summary.AcceptedSubmits != 698 || summary.DistinctAc != 394 {
		t.Fatalf("力扣 3 个生涯真实值覆盖错误: %+v", summary)
	}
	if summary.DistinctSubmitted != 15 || summary.FilteredDuplicate != 15 || summary.FilteredInvalid != 2 {
		t.Fatalf("去重提交题/去重过滤/异常记录必须保持真实 submit_logs 口径，不得伪造推算值: %+v", summary)
	}

	// ups 数字小于库内已抓值时保留较大者（防缩水）。
	bigger := StatisticPlatformSummary{RawSubmits: 2000, AcceptedSubmits: 800, DistinctAc: 500}
	mergeLeetCodePlatformDetail(&bigger, &model.UserPlatformStats{TotalSubmits: 1362, AcSubmits: 698, TotalAc: 394})
	if bigger.RawSubmits != 2000 || bigger.AcceptedSubmits != 800 || bigger.DistinctAc != 500 {
		t.Fatalf("合并不得让已抓值缩水: %+v", bigger)
	}

	// nil 安全：未同步 / 调用方误传 nil 时直接返回。
	mergeLeetCodePlatformDetail(nil, &model.UserPlatformStats{TotalSubmits: 1})
	mergeLeetCodePlatformDetail(&bigger, nil)
}

// TestMergeLeetCodeSpiderAudit 断言抓取审计的 3 个生涯计数按同一规则覆盖。
func TestMergeLeetCodeSpiderAudit(t *testing.T) {
	audit := SpiderAuditItem{
		RawSubmitCount:         30,
		DistinctSubmitCount:    15,
		AcceptedSubmitCount:    30,
		DistinctAcCount:        15,
		InvalidRowCount:        1,
		FilteredDuplicateCount: 15,
	}
	mergeLeetCodeSpiderAudit(&audit, &model.UserPlatformStats{TotalSubmits: 1362, AcSubmits: 698, TotalAc: 394})
	if audit.RawSubmitCount != 1362 || audit.AcceptedSubmitCount != 698 || audit.DistinctAcCount != 394 {
		t.Fatalf("力扣审计 3 个生涯真实值覆盖错误: %+v", audit)
	}
	if audit.DistinctSubmitCount != 15 || audit.FilteredDuplicateCount != 15 || audit.InvalidRowCount != 1 {
		t.Fatalf("去重提交题/去重过滤/异常行必须保持真实值: %+v", audit)
	}
	mergeLeetCodeSpiderAudit(nil, &model.UserPlatformStats{TotalSubmits: 1})
	mergeLeetCodeSpiderAudit(&audit, nil)
}

// TestApplySpiderAuditCounts 断言 BUG-01（docs/18 C-03）：计数 SQL 结果只能覆盖 6 个计数字段，
// 不得像 GORM ScanInitialized 那样把 SpiderAuditItem 整体清零，
// 平台/用户名/状态/最近时间/本次抓取/统计口径等展示字段必须原样保留。
func TestApplySpiderAuditCounts(t *testing.T) {
	audit := SpiderAuditItem{
		Platform:            "LeetCode",
		Username:            "fayx",
		Status:              "success",
		LastStartedAt:       1796299265,
		LastFinishedAt:      1796299266,
		LastSuccessAt:       1796299266,
		LastRawFetchedCount: 73,
		LastFetchedCount:    73,
		LastSkippedCount:    0,
		LastError:           "",
		CountPolicy:         []string{"力扣生涯总数取 user_platform_stats", "本次抓取只算本次写入明细"},
		FilterReasons:       []string{"重复提交：同一 problem key 的多次提交只在 AC/提交题维度计为 1。"},
		AuditNotes:          []string{"本次写入 73 条提交明细，不含合成假行"},
		IsStale:             true,
	}
	counts := spiderAuditCounts{
		RawSubmitCount:         2377,
		DistinctSubmitCount:    606,
		AcceptedSubmitCount:    1200,
		DistinctAcCount:        578,
		InvalidRowCount:        3,
		FilteredDuplicateCount: 1771,
	}

	want := audit
	want.RawSubmitCount = counts.RawSubmitCount
	want.DistinctSubmitCount = counts.DistinctSubmitCount
	want.AcceptedSubmitCount = counts.AcceptedSubmitCount
	want.DistinctAcCount = counts.DistinctAcCount
	want.InvalidRowCount = counts.InvalidRowCount
	want.FilteredDuplicateCount = counts.FilteredDuplicateCount

	applySpiderAuditCounts(&audit, counts)
	if !reflect.DeepEqual(audit, want) {
		t.Fatalf("BUG-01 计数合并后审计行不符（展示字段被清空或计数错误）: got=%+v want=%+v", audit, want)
	}
	// 展示字段逐项再断言一遍，失败信息更直观。
	if audit.Platform != "LeetCode" || audit.Username != "fayx" || audit.Status != "success" {
		t.Fatalf("平台/用户名/状态被计数合并清空: %+v", audit)
	}
	if audit.LastStartedAt != 1796299265 || audit.LastFinishedAt != 1796299266 || audit.LastSuccessAt != 1796299266 {
		t.Fatalf("抓取时间被计数合并清空: %+v", audit)
	}
	if audit.LastRawFetchedCount != 73 || audit.LastFetchedCount != 73 {
		t.Fatalf("本次抓取条数被计数合并清空: %+v", audit)
	}
	if len(audit.CountPolicy) != 2 || !strings.Contains(audit.CountPolicy[0], "生涯总数") {
		t.Fatalf("统计口径 countPolicy 被计数合并清空: %+v", audit.CountPolicy)
	}

	// nil 安全：调用方误传 nil 时直接返回，不 panic。
	applySpiderAuditCounts(nil, counts)
}

// TestMergeLeetCodeCareerMetrics 断言 B3：力扣官方生涯总提交/AC 提交合并进成就指标，
// 纯力扣号 AC 率等于 ac_submits/total_submits（不再是 100%），无 submit_logs 行的用户也会补出指标。
func TestMergeLeetCodeCareerMetrics(t *testing.T) {
	metrics := map[int64]*achievementUserMetric{
		1: {UserID: 1, TotalSubmit: 100, AcceptedSubmit: 40},
	}
	mergeLeetCodeCareerMetrics(metrics, []achievementCareerRow{
		{UserID: 1, TotalSubmits: 1362, AcSubmits: 698},
		{UserID: 2, TotalSubmits: 50, AcSubmits: 25},
	})

	first := metrics[1]
	if first.TotalSubmit != 1462 || first.AcceptedSubmit != 738 {
		t.Fatalf("已有指标未正确叠加力扣生涯数: %+v", first)
	}
	rate := float64(first.AcceptedSubmit) / float64(first.TotalSubmit) * 100
	if rate >= 100 || rate <= 0 {
		t.Fatalf("合并后 AC 率应回落到真实区间，实际 %.2f%%", rate)
	}

	second := metrics[2]
	if second == nil {
		t.Fatal("纯力扣（无 submit_logs 行）用户未补出成就指标")
	}
	if second.TotalSubmit != 50 || second.AcceptedSubmit != 25 {
		t.Fatalf("纯力扣号生涯数错误: %+v", second)
	}
	if rate := float64(second.AcceptedSubmit) / float64(second.TotalSubmit) * 100; rate != 50 {
		t.Fatalf("纯力扣号 AC 率应精确等于 ac_submits/total_submits=50%%，实际 %.2f%%", rate)
	}

	// 空行不影响已有指标。
	mergeLeetCodeCareerMetrics(metrics, nil)
	if metrics[1].TotalSubmit != 1462 {
		t.Fatalf("空生涯行不应改动指标: %+v", metrics[1])
	}
}
