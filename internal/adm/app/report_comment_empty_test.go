package app

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// commentAllEmptyCopy is the frozen all-empty-library wording (copy matrix §1.5, 34/34).
var commentAllEmptyCopy = map[string]string{
	"overview":                    "目前还没有可统计成员，总览先留白，等第一批同学加入后再来填满。",
	"member_scope":                "平台还没有账号，成员范围先留白，等第一批成员加入后再来盘点。",
	"account_roles":               "暂时没有可展示的账号，角色分布先留白，等新成员加入后再来盘点。",
	"daily_activity":              "本期还没有提交，日趋势先是一条安静的地平线，等下一位同学来点亮。",
	"active_day_distribution":     "目前还没有可统计成员，活跃天数分布先留白，等新成员加入后再来点亮。",
	"submit_hour_distribution":    "本期还没有提交，提交时段分布先空着，等第一声键盘敲响。",
	"submit_weekday_distribution": "本月还没有提交记录，星期分布先留白，等下一次提交来把七天填满。",
	"verdict_distribution":        "本期还没有提交记录，判定结果分布先留白，等第一份代码来敲门。",
	"language_distribution":       "本期还没有提交，语言分布先留白，等第一行代码写下名字。",
	"platform_activity":           "本期还没有提交，分平台表现先留白，等第一个平台亮起来。",
	"leetcode_snapshots":          "目前还没有可统计成员，力扣快照也要再等等，等新成员加入后再看。",
	"hot_problems":                "本期还没有提交记录，热门题目榜先留白，等第一道被反复尝试的题出现。",
	"members":                     "目前还没有可统计成员，成员一览先空着，等新面孔加入后再来点名。",
	"ranking_movement":            "本期还没有人上榜，名次变化先留白，等第一位同学来破局。",
	"inactive_members":            "目前还没有可统计成员，零活跃名单也就空着，等新成员加入。",
	"admin_classes":               "目前没有进行中的行政班，行政班表现先留白，等第一间教室亮灯。",
	"elective_classes":            "目前没有进行中的选课班，选课班表现先留白，等第一间教室亮灯。",
	"teams":                       "目前没有进行中的团队，团队表现先留白，等第一支队伍集结。",
	"team_activity":               "目前没有进行中的团队，本期也没有新的组队动静，等第一支队伍出现。",
	"task_overview":               "本期没有新建、到期或归档任务，任务区先安静着，等第一项任务上线。",
	"tasks_due":                   "本期没有到期任务，任务区先松一口气，不用赶截止日。",
	"contests":                    "本期还没有成员参加比赛，赛场先安静着，等下一次开赛。",
	"achievements":                "两个周期都没有新解锁的徽章，成就墙先安静一会儿，等下一次点亮。",
	"achievement_badges":          "本期没有新解锁的徽章，成就墙先安静着，等下一次点亮。",
	"content_culture":             "两个周期都没有新文章、公告或互动，内容区在静静蓄力，等下一次更新。",
	"culture_categories":          "本期没有已发布的文章，分类分布先留白，等第一篇新稿上线。",
	"culture_top_articles":        "本期没有已发布的文章，热门文章榜先空着，等第一篇新稿来暖场。",
	"honors":                      "本期没有新增荣誉，荣誉墙先静候佳音，等下一份喜报。",
	"organization":                "目前还没有班级和名单，组织概况先留白，等第一批班级建起来。",
	"oj_bindings":                 "目前还没有可统计成员，平台绑定覆盖先留白，等新成员加入后再来点亮。",
	"sync_activity":               "两个周期都没有同步、插件运行或绑定动作，同步区安静得像深夜的自习室。",
	"export_activity":             "两个周期都没有导出作业，导出区安静着，等第一份导出需求来敲门。",
	"ops_actions":                 "本期没有新的操作日志，后台安安静静，像按了暂停键。",
	"source_health":               "目前还没有上游健康观测，各数据源的状态先留白，等第一次观测来点亮。",
}

func commentFullEmptyWindow(period PeriodKind) PeriodWindow {
	anchor := "2026-12-14"
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, shanghai)
	if period == PeriodMonth {
		anchor = "2026-11-01"
		now = time.Date(2026, 12, 5, 10, 0, 0, 0, shanghai)
	}
	w, err := ResolvePeriodWindow(period, &anchor, now)
	if err != nil {
		panic(err)
	}
	return w
}

func TestAllEmptyReportCommentsHitExplicitStates(t *testing.T) {
	for _, period := range []PeriodKind{PeriodWeek, PeriodMonth} {
		window := commentFullEmptyWindow(period)
		report := buildPeriodReport(window, window.WindowEnd, reportFacts{})
		wantSections := 34
		if period == PeriodWeek {
			wantSections = 33
		}
		if len(report.Sections) != wantSections {
			t.Fatalf("%s: sections=%d, want %d", period, len(report.Sections), wantSections)
		}
		for _, section := range report.Sections {
			want, ok := commentAllEmptyCopy[section.Key]
			if !ok {
				t.Fatalf("no frozen all-empty copy for %s", section.Key)
			}
			if section.Comment != want {
				t.Errorf("%s/%s: comment=%q, want %q", period, section.Key, section.Comment, want)
			}
			if section.Key == "submit_weekday_distribution" && period == PeriodWeek {
				t.Error("week report must not contain submit_weekday_distribution")
			}
			if strings.Contains(section.Comment, "暂未覆盖") || section.Comment == commentFallback {
				t.Errorf("%s/%s hit a defense tail on empty facts", period, section.Key)
			}
			checkCommentText(t, string(period)+"/"+section.Key, section.Comment)
			if section.Kind == SectionKindMetrics && section.Status != SectionOK {
				t.Errorf("%s/%s metrics status=%s", period, section.Key, section.Status)
			}
		}
		bindings := findSection(t, report, "oj_bindings")
		if bindings.Status != SectionOK || bindings.Rows == nil || len(*bindings.Rows) != 6 {
			t.Errorf("%s/oj_bindings: status=%s rows=%v", period, bindings.Status, bindings.Rows)
		}
	}
}

func TestCommentFormatRejectsBrokenTemplates(t *testing.T) {
	cases := []struct {
		name string
		tpl  string
		vars map[string]string
	}{
		{"empty", "", nil},
		{"unclosed", "本期 {submits 次提交。", map[string]string{"submits": "10"}},
		{"unmatched", "本期 submits} 次提交。", map[string]string{"submits": "10"}},
		{"missing_var", "本期 {submits} 次提交。", nil},
		{"empty_var", "本期 {submits} 次提交。", map[string]string{"submits": ""}},
		{"empty_name", "本期 {} 次提交。", nil},
		{"brace_value", "本期 {submits} 次提交。", map[string]string{"submits": "{x}"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatalf("formatComment(%q) did not panic", tc.tpl)
				}
			}()
			_ = formatComment(tc.tpl, tc.vars)
		})
	}
	if got := formatComment("本期 {submits} 次提交。", map[string]string{"submits": "10"}); got != "本期 10 次提交。" {
		t.Fatalf("formatComment=%q", got)
	}
}

func TestCommentCountFormatting(t *testing.T) {
	cases := map[int64]string{
		0: "0", 999999: "999999", 1000000: "100万", 1200000: "120万", 1234567: "123.5万",
		12345678: "1235万", 99999999: "1亿", 100000000: "1亿", 150000000: "1.5亿",
		1230000000: "12.3亿", 100000000000: "1000亿", 1000000000000: "1万亿",
		9223372036854775807: "922亿亿",
	}
	for input, want := range cases {
		if got := fmtCount(input); got != want {
			t.Errorf("fmtCount(%d)=%q, want %q", input, got, want)
		}
		if n := utf8.RuneCountInString(fmtCount(input)); n > 6 {
			t.Errorf("fmtCount(%d)=%q has %d runes, want <= 6", input, fmtCount(input), n)
		}
	}
	if got := fmtPct(3, 8); got != "37.5%" {
		t.Errorf("fmtPct(3,8)=%q", got)
	}
	if got := truncateCommentLabel("这是一个很长很长的编程语言名称", 10); got != "这是一个很长很长的…" {
		t.Errorf("truncateCommentLabel=%q", got)
	}
}
