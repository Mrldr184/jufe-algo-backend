package achievement

// Rules 25-48 (appendix 《成就规则目录》): daily aggregates, site-wide percentiles,
// team ratios and account events. Pure functions of Signals.

// dailyRules implements #26-30 (日聚合).
func dailyRules() []Definition {
	return []Definition{
		{Key: "daily-small-burst", Name: "单日小爆发", Category: CategoryTiming, Target: 5,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.MaxDailyAC, 5) }},
		{Key: "daily-board-sweep", Name: "单日屠榜", Category: CategoryTiming, Target: 20,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.MaxDailyAC, 20) }},
		{Key: "daily-redline", Name: "单日红温", Category: CategoryTiming, Target: 20,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.MaxDailyWA, 20) }},
		{Key: "problem-marathon", Name: "刷题马拉松", Category: CategoryTiming, Target: 50,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.MaxDailySubmit, 50) }},
		{Key: "high-intensity-training", Name: "高强度训练", Category: CategoryTiming,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.Had3Days20Submits) }},
	}
}

// siteRules implements #34 and #37-44 (全站百分位/排名).
//
// Percentile fields carry the strict-less ratio (0..100). The caller leaves them
// at 0 when the minimum sample size is not met, so "insufficient sample" can
// never fake a 100% unlock (《成就规则目录》).
func siteRules() []Definition {
	return []Definition{
		{Key: "night-limited-skin", Name: "夜间限定皮肤", Category: CategorySite, Hidden: true,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.NightAcPercentile >= 90) }},
		{Key: "volume-king-trainee", Name: "卷王预备役", Category: CategorySite, Target: 80,
			Evaluate: func(s Signals) (bool, int) { return countResult(int(s.SubmitPercentile), 80) }},
		{Key: "reckless-submitter", Name: "莽夫型选手", Category: CategorySite,
			Evaluate: func(s Signals) (bool, int) {
				return binaryResult(s.SubmitPercentile >= 80 && s.AcRate < s.SiteAcRateMedian)
			}},
		{Key: "quiet-master", Name: "低调高手", Category: CategorySite,
			Evaluate: func(s Signals) (bool, int) {
				return binaryResult(s.AcRatePercentile >= 90 && float64(s.TotalSubmit) < s.SiteSubmitMedian)
			}},
		{Key: "one-of-a-kind", Name: "孤品", Category: CategorySite, Hidden: true,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.UniqueAcMinute) }},
		{Key: "site-redest-day", Name: "全站第一红", Category: CategorySite,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.SiteDailyWAFirst) }},
		{Key: "today-volume-king", Name: "今日卷王", Category: CategorySite,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.SiteTodaySubmitFirst) }},
		{Key: "today-lucky-ac", Name: "今日欧皇", Category: CategorySite,
			Evaluate: func(s Signals) (bool, int) {
				return binaryResult(s.TodaySubmit >= 10 && s.TodayAcRatePercentile >= 99)
			}},
		{Key: "off-peak-master", Name: "错峰高手", Category: CategorySite, Target: 95,
			Evaluate: func(s Signals) (bool, int) { return countResult(int(s.OffPeakPercentile), 95) }},
	}
}

// teamRules implements #45-47 (团队).
func teamRules() []Definition {
	return []Definition{
		{Key: "solo-carry-double-pit", Name: "一人牵俩狗", Category: CategoryTeam, Target: 70,
			Evaluate: func(s Signals) (bool, int) {
				if s.TeamAC <= 0 {
					return false, 0
				}
				return countResult(int(ratioPercent(s.MemberAC, s.TeamAC)), 70)
			}},
		{Key: "little-jail-bro", Name: "小牢弟", Category: CategoryTeam, Target: 70,
			Evaluate: func(s Signals) (bool, int) {
				if s.TeamWA < 10 {
					return false, 0
				}
				return countResult(int(ratioPercent(s.MemberWA, s.TeamWA)), 70)
			}},
		{Key: "ququ-chan", Name: "ququ 酱", Category: CategoryTeam, Hidden: true,
			Evaluate: func(s Signals) (bool, int) {
				ok := s.TeamAC >= 10 && s.MemberSubmit >= 1 &&
					ratioPercent(s.MemberAC, s.TeamAC) < 10
				return binaryResult(ok)
			}},
	}
}

// accountRules implements #48 (账号事件).
func accountRules() []Definition {
	return []Definition{
		{Key: "amnesia", Name: "健忘症", Category: CategoryAccount, Hidden: true, Target: 11,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.PasswordChangeCount, 11) }},
	}
}
