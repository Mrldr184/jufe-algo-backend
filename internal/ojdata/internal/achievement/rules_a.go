package achievement

// Rules 1-24 (appendix 《成就规则目录》): lifetime totals, submission behaviour, timing
// events and streaks. Every rule is a pure function of Signals.

// binaryResult reports a boolean badge (progress 1/0).
func binaryResult(unlocked bool) (bool, int) {
	if unlocked {
		return true, 1
	}
	return false, 0
}

// totalRules implements #1-6 (总量).
func totalRules() []Definition {
	return []Definition{
		{Key: "first-ac", Name: "Hello AC", Category: CategoryTotal, Target: 1,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.TotalAC, 1) }},
		{Key: "ten-ac", Name: "AC 小登", Category: CategoryTotal, Target: 10,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.TotalAC, 10) }},
		{Key: "hundred-ac", Name: "百题斩", Category: CategoryTotal, Target: 100,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.TotalAC, 100) }},
		{Key: "thousand-ac", Name: "千题修罗", Category: CategoryTotal, Target: 1000,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.TotalAC, 1000) }},
		{Key: "oj-wanderer", Name: "OJ 流浪汉", Category: CategoryTotal, Target: 3,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.PlatformCount, 3) }},
		{Key: "cross-server", Name: "跨服作战", Category: CategoryTotal, Target: 5,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.PlatformCount, 5) }},
	}
}

// submissionRules implements #7-12 and #17-19 (submission behaviour).
func submissionRules() []Definition {
	return []Definition{
		{Key: "wa-until-dawn", Name: "WA 到天亮", Category: CategoryTiming,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.HadWA10ThenAC) }},
		{Key: "penalty-sitter", Name: "罚坐选手", Category: CategoryTiming,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.WAtoACOver24h) }},
		{Key: "red-temperature", Name: "红温战士", Category: CategoryTiming,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.MaxSameProblemIn30m >= 8) }},
		{Key: "rush-wa", Name: "急急急急急", Category: CategoryTiming, Target: 10,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.MaxWAIn5m, 10) }},
		{Key: "compiler-victim", Name: "编译器受害者", Category: CategoryTiming, Target: 10,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.TotalCE, 10) }},
		{Key: "first-try-soul", Name: "一发入魂", Category: CategoryTiming, Hidden: true,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.FirstTryAC) }},
		{Key: "hands-off", Name: "手感没了", Category: CategoryTiming, Target: 8,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.MaxWAIn1h, 8) }},
		{Key: "sus-cannot", Name: "疑似不会", Category: CategoryTiming, Target: 15,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.MaxConsecutiveWA, 15) }},
		{Key: "last-stand", Name: "绝地翻盘", Category: CategoryTiming, Hidden: true,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.HadWA7ThenAC) }},
	}
}

// timingRules implements #13-16, #31-36 (clock events and long gaps).
func timingRules() []Definition {
	return []Definition{
		{Key: "zero-legend", Name: "零点传说", Category: CategoryTiming, Hidden: true,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.MidnightACIn10m) }},
		{Key: "luogu-at-four", Name: "凌晨四点的武汉", Category: CategoryTiming, Hidden: true,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.SubmitAt4) }},
		{Key: "hands-on", Name: "手感来了", Category: CategoryTiming, Target: 5,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.MaxAcIn1h, 5) }},
		{Key: "sus-opened", Name: "疑似开了", Category: CategoryTiming, Target: 15,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.MaxConsecutiveAC, 15) }},
		{Key: "new-year-ac", Name: "跨年 AC", Category: CategoryTiming, Hidden: true,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.NewYearHourAC) }},
		{Key: "three-line-love-letter", Name: "三行情书", Category: CategoryTiming, Hidden: true,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.ThreeLoveLetterDays) }},
		{Key: "midnight-judge", Name: "凌晨判官", Category: CategoryTiming, Target: 100,
			Evaluate: func(s Signals) (bool, int) { return countResult(s.MidnightSubmitCount, 100) }},
		{Key: "undead-revival", Name: "死者苏生", Category: CategoryTiming, Hidden: true,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.WAtoACOver30d) }},
		{Key: "not-bro", Name: "不是哥们", Category: CategoryTiming, Hidden: true,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.WAtoACOver100d) }},
	}
}

// streakRules implements #20-25 (gaps and day streaks).
func streakRules() []Definition {
	return []Definition{
		{Key: "retirement-failed", Name: "退役失败", Category: CategoryTiming, Hidden: true,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.Retirement30dThenAC) }},
		{Key: "seven-day-practice", Name: "七日修行", Category: CategoryTiming,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.StreakAc7Days) }},
		{Key: "monthly-ascetic", Name: "月度苦行僧", Category: CategoryTiming,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.StreakSubmit30) }},
		{Key: "streak-rehab", Name: "断签复健", Category: CategoryTiming,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.NoSubmit14dThenAC) }},
		{Key: "retirement-edge", Name: "退役边缘", Category: CategoryTiming,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.NoAC30dThenAC) }},
		{Key: "three-days-fishing", Name: "三天打鱼", Category: CategoryTiming,
			Evaluate: func(s Signals) (bool, int) { return binaryResult(s.FishingMonth) }},
	}
}
