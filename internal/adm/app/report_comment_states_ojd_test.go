package app

import "testing"

func commentInt64(v int64) *int64 { return &v }

func commentMembersN(n int, m OJDReportMember) []OJDReportMember {
	out := make([]OJDReportMember, n)
	for i := range out {
		out[i] = m
	}
	return out
}

func TestCommentStatesOJDSections(t *testing.T) {
	t.Run("platform_activity", func(t *testing.T) {
		plat := func(submits, ac, solved int64, platforms ...OJDReportPlatform) *reportContext {
			return &reportContext{facts: reportFacts{OJD: OJDReportActivity{
				Submits: submits, ACSubmits: ac, SolvedPairs: solved, Platforms: platforms,
			}}}
		}
		assertCommentFixtures(t, "platform_activity", platformActivityRules, platformActivityFallback, []commentFixture[platformActivityState]{
			{platformActivityEmpty, plat(0, 0, 0)},
			{platformActivityNoAC, plat(20, 0, 0,
				OJDReportPlatform{Platform: "CODEFORCES", Submits: 12},
				OJDReportPlatform{Platform: "ATCODER", Submits: 8})},
			{platformActivitySingleActive, plat(12, 8, 5,
				OJDReportPlatform{Platform: "CODEFORCES", ActiveUsers: 3, Submits: 12, ACSubmits: 8, SolvedPairs: 5})},
			{platformActivityTopTie, plat(20, 12, 12,
				OJDReportPlatform{Platform: "CODEFORCES", ActiveUsers: 5, Submits: 10, ACSubmits: 6, SolvedPairs: 6},
				OJDReportPlatform{Platform: "ATCODER", ActiveUsers: 5, Submits: 10, ACSubmits: 6, SolvedPairs: 6})},
			{platformActivityTopLead, plat(32, 18, 16,
				OJDReportPlatform{Platform: "CODEFORCES", ActiveUsers: 5, Submits: 20, ACSubmits: 12, SolvedPairs: 10},
				OJDReportPlatform{Platform: "ATCODER", ActiveUsers: 3, Submits: 8, ACSubmits: 4, SolvedPairs: 4},
				OJDReportPlatform{Platform: "NOWCODER", ActiveUsers: 2, Submits: 4, ACSubmits: 2, SolvedPairs: 2})},
		})
	})

	t.Run("leetcode_snapshots", func(t *testing.T) {
		lc := func(eligible int64, value OJDReportLeetcode) *reportContext {
			return &reportContext{facts: reportFacts{IAM: IAMReportData{EligibleMembers: eligible}, OJD: OJDReportActivity{Leetcode: value}}}
		}
		assertCommentFixtures(t, "leetcode_snapshots", leetcodeRules, leetcodeFallback, []commentFixture[leetcodeState]{
			{leetcodeNoEligible, lc(0, OJDReportLeetcode{})},
			{leetcodeNoSnapshots, lc(20, OJDReportLeetcode{})},
			{leetcodeSnapshotNoBaseline, lc(20, OJDReportLeetcode{SnapshotUsers: 12})},
			{leetcodeNoChange, lc(20, OJDReportLeetcode{SnapshotUsers: 8, BaselineUsers: 8, SolvedIncrease: commentInt64(0)})},
			{leetcodeGrowth, lc(20, OJDReportLeetcode{SnapshotUsers: 8, BaselineUsers: 8, SolvedIncrease: commentInt64(9), IncreasedUsers: 3})},
		})
	})

	t.Run("hot_problems", func(t *testing.T) {
		hot := func(rows ...OJDReportHotProblem) *reportContext {
			return &reportContext{facts: reportFacts{OJD: OJDReportActivity{HotProblems: rows}}}
		}
		row := func(ac, submitters, submits int64) OJDReportHotProblem {
			return OJDReportHotProblem{ACMembers: ac, Submitters: submitters, Submits: submits}
		}
		assertCommentFixtures(t, "hot_problems", hotProblemsRules, hotProblemsFallback, []commentFixture[hotProblemsState]{
			{hotProblemsEmpty, hot()},
			{hotProblemsNoAC, hot(row(0, 5, 8), row(0, 3, 4))},
			{hotProblemsSingleProblem, hot(row(3, 8, 12))},
			{hotProblemsTopTie, hot(row(5, 10, 20), row(5, 9, 18), row(2, 4, 5))},
			{hotProblemsSoleLeader, hot(row(8, 12, 20), row(0, 4, 4), row(0, 2, 2))},
			{hotProblemsDominant, hot(row(12, 20, 30), row(5, 10, 15), row(2, 4, 6))},
			{hotProblemsLead, hot(row(9, 24, 30), row(6, 12, 15), row(3, 6, 8))},
		})
	})

	t.Run("members", func(t *testing.T) {
		membersRC := func(list ...OJDReportMember) *reportContext {
			return &reportContext{facts: reportFacts{Rank: OJDReportRanking{Members: list}}}
		}
		assertCommentFixtures(t, "members", membersRules, membersFallback, []commentFixture[membersState]{
			{membersEmpty, membersRC()},
			{membersNoSubmits, membersRC(commentMembersN(5, OJDReportMember{})...)},
			{membersNoAC, membersRC(append(commentMembersN(3, OJDReportMember{Submits: 2}), commentMembersN(2, OJDReportMember{})...)...)},
			{membersLowSample, membersRC(OJDReportMember{Submits: 3, SolvedPairs: 1, Rank: 1}, OJDReportMember{})},
			{membersFullAttendance, membersRC(
				OJDReportMember{Submits: 3, SolvedPairs: 1, Rank: 1}, OJDReportMember{Submits: 2, SolvedPairs: 1, Rank: 2},
				OJDReportMember{Submits: 1, SolvedPairs: 1, Rank: 3}, OJDReportMember{Submits: 1}, OJDReportMember{Submits: 1})},
			{membersPartialAttendance, membersRC(
				OJDReportMember{Submits: 3, SolvedPairs: 1, Rank: 1}, OJDReportMember{Submits: 2, SolvedPairs: 1, Rank: 2},
				OJDReportMember{Submits: 1, SolvedPairs: 1, Rank: 3}, OJDReportMember{Submits: 1}, OJDReportMember{})},
		})
	})

	t.Run("ranking_movement", func(t *testing.T) {
		member := func(id string, rank int64) OJDReportMember { return OJDReportMember{UserID: id, Rank: rank} }
		movement := func(cur, prev []OJDReportMember) *reportContext {
			return &reportContext{facts: reportFacts{
				Rank: OJDReportRanking{Members: cur}, PrevRank: OJDReportRanking{Members: prev},
			}}
		}
		assertCommentFixtures(t, "ranking_movement", rankingMovementRules, rankingMovementFallback, []commentFixture[rankingMovementState]{
			{rankingMovementEmptyNoRanked, movement(nil, nil)},
			{rankingMovementEmptyNoMovement, movement([]OJDReportMember{member("a", 1), member("b", 2)}, []OJDReportMember{member("a", 1), member("b", 2)})},
			{rankingMovementOnlyNewcomers, movement([]OJDReportMember{member("a", 1), member("b", 2), member("c", 3)}, nil)},
			{rankingMovementOnlyRising, movement([]OJDReportMember{member("a", 1)}, []OJDReportMember{member("a", 3)})},
			{rankingMovementMixed, movement([]OJDReportMember{member("a", 1), member("b", 4), member("c", 5)}, []OJDReportMember{member("a", 4)})},
		})
	})

	t.Run("inactive_members", func(t *testing.T) {
		membersRC := func(list ...OJDReportMember) *reportContext {
			return &reportContext{facts: reportFacts{Rank: OJDReportRanking{Members: list}}}
		}
		assertCommentFixtures(t, "inactive_members", inactiveMembersRules, inactiveMembersFallback, []commentFixture[inactiveMembersState]{
			{inactiveMembersNoMembers, membersRC()},
			{inactiveMembersAllActive, membersRC(commentMembersN(5, OJDReportMember{Submits: 1})...)},
			{inactiveMembersAllInactive, membersRC(commentMembersN(5, OJDReportMember{})...)},
			{inactiveMembersMajorityInactive, membersRC(append(commentMembersN(3, OJDReportMember{}), commentMembersN(2, OJDReportMember{Submits: 1})...)...)},
			{inactiveMembersSomeInactive, membersRC(append(commentMembersN(2, OJDReportMember{}), commentMembersN(3, OJDReportMember{Submits: 1})...)...)},
		})
	})

	t.Run("classes", func(t *testing.T) {
		row := func(name, kind string, members, submits, solved int64) OJDReportClass {
			return OJDReportClass{Name: name, Type: kind, Members: members, ActiveMembers: members, Submits: submits, SolvedPairs: solved}
		}
		classesRC := func(rows ...OJDReportClass) *reportContext {
			return &reportContext{facts: reportFacts{Classes: rows}}
		}
		admin := func(name string, members, submits, solved int64) OJDReportClass {
			return row(name, "ADMIN", members, submits, solved)
		}
		elective := func(name string, members, submits, solved int64) OJDReportClass {
			return row(name, "ELECTIVE", members, submits, solved)
		}
		assertCommentFixtures(t, "admin_classes", adminClassesRules, adminClassesFallback, []commentFixture[classStandingState]{
			{classStandingEmpty, classesRC(elective("e1", 10, 30, 9))},
			{classStandingAllZeroMembers, classesRC(admin("a1", 0, 0, 0), admin("a2", 0, 0, 0), elective("e1", 10, 30, 9))},
			{classStandingNoActivity, classesRC(admin("a1", 10, 0, 0), admin("a2", 8, 0, 0), elective("e1", 10, 30, 9))},
			{classStandingNoAC, classesRC(admin("a1", 10, 12, 0), admin("a2", 8, 8, 0), elective("e1", 10, 30, 9))},
			{classStandingSingleClass, classesRC(admin("a1", 10, 30, 5), elective("e1", 10, 30, 9))},
			{classStandingTopTie, classesRC(admin("a1", 10, 25, 8), admin("a2", 10, 25, 8), admin("a3", 10, 10, 3), elective("e1", 10, 30, 9))},
			{classStandingSoleLeader, classesRC(admin("a1", 10, 30, 12), admin("a2", 10, 5, 0), admin("a3", 10, 3, 0), elective("e1", 10, 30, 9))},
			{classStandingDominant, classesRC(admin("a1", 10, 30, 16), admin("a2", 10, 20, 7), admin("a3", 10, 10, 2), elective("e1", 10, 30, 9))},
			{classStandingLead, classesRC(admin("a1", 10, 30, 10), admin("a2", 10, 20, 7), admin("a3", 10, 10, 4), elective("e1", 10, 30, 9))},
		})
		assertCommentFixtures(t, "elective_classes", electiveClassesRules, electiveClassesFallback, []commentFixture[classStandingState]{
			{classStandingEmpty, classesRC(admin("a1", 10, 30, 9))},
			{classStandingAllZeroMembers, classesRC(elective("e1", 0, 0, 0), elective("e2", 0, 0, 0), elective("e3", 0, 0, 0), admin("a1", 10, 30, 16))},
			{classStandingNoActivity, classesRC(elective("e1", 10, 0, 0), elective("e2", 8, 0, 0), admin("a1", 10, 30, 16))},
			{classStandingNoAC, classesRC(elective("e1", 10, 12, 0), elective("e2", 8, 8, 0), admin("a1", 10, 30, 16))},
			{classStandingSingleClass, classesRC(elective("e1", 10, 30, 5), admin("a1", 10, 30, 16))},
			{classStandingTopTie, classesRC(elective("e1", 10, 25, 8), elective("e2", 10, 25, 8), elective("e3", 10, 10, 3), admin("a1", 10, 30, 16))},
			{classStandingSoleLeader, classesRC(elective("e1", 10, 30, 12), elective("e2", 10, 5, 0), elective("e3", 10, 3, 0), admin("a1", 10, 30, 16))},
			{classStandingDominant, classesRC(elective("e1", 10, 30, 16), elective("e2", 10, 20, 7), elective("e3", 10, 10, 2), admin("a1", 10, 30, 30))},
			{classStandingLead, classesRC(elective("e1", 10, 30, 10), elective("e2", 10, 20, 7), elective("e3", 10, 10, 4), admin("a1", 10, 30, 16))},
		})
	})

	t.Run("teams", func(t *testing.T) {
		row := func(name string, members, submits, solved int64) OJDReportTeam {
			return OJDReportTeam{Name: name, Members: members, ActiveMembers: members, Submits: submits, SolvedPairs: solved}
		}
		teamsRC := func(rows ...OJDReportTeam) *reportContext {
			return &reportContext{facts: reportFacts{Teams: rows}}
		}
		assertCommentFixtures(t, "teams", teamsRules, teamsFallback, []commentFixture[teamsState]{
			{teamsEmpty, teamsRC()},
			{teamsAllZeroMembers, teamsRC(row("t1", 0, 0, 0), row("t2", 0, 0, 0), row("t3", 0, 0, 0))},
			{teamsNoActivity, teamsRC(row("t1", 6, 0, 0), row("t2", 4, 0, 0))},
			{teamsNoAC, teamsRC(row("t1", 6, 10, 0), row("t2", 4, 8, 0))},
			{teamsSingleTeam, teamsRC(row("t1", 6, 30, 5))},
			{teamsTopTie, teamsRC(row("t1", 6, 25, 8), row("t2", 6, 25, 8), row("t3", 4, 10, 3))},
			{teamsSoleLeader, teamsRC(row("t1", 6, 30, 12), row("t2", 4, 5, 0), row("t3", 2, 3, 0))},
			{teamsDominant, teamsRC(row("t1", 6, 30, 16), row("t2", 6, 20, 7), row("t3", 4, 10, 2))},
			{teamsLead, teamsRC(row("t1", 6, 30, 10), row("t2", 6, 20, 7), row("t3", 4, 10, 4))},
		})
	})

	t.Run("contests", func(t *testing.T) {
		row := func(acMax, participants int64) OJDReportContest {
			return OJDReportContest{ACMax: acMax, Participants: participants}
		}
		contestsRC := func(rows ...OJDReportContest) *reportContext {
			return &reportContext{facts: reportFacts{Contests: rows}}
		}
		assertCommentFixtures(t, "contests", contestsRules, contestsFallback, []commentFixture[contestsState]{
			{contestsEmpty, contestsRC()},
			{contestsNoAC, contestsRC(row(0, 5), row(0, 6))},
			{contestsSingleContest, contestsRC(row(4, 12))},
			{contestsTopTie, contestsRC(row(5, 10), row(5, 8), row(2, 3))},
			{contestsSoleBest, contestsRC(row(8, 10), row(0, 4), row(0, 2))},
			{contestsDominant, contestsRC(row(12, 10), row(5, 8), row(2, 3))},
			{contestsLead, contestsRC(row(9, 10), row(6, 8), row(3, 3))},
		})
	})

	t.Run("achievements", func(t *testing.T) {
		ach := func(unlocks, members, prev int64) *reportContext {
			return &reportContext{facts: reportFacts{
				Achievements: OJDReportAchievements{Unlocks: unlocks, UnlockedMembers: members},
				PrevAch:      OJDReportAchievements{Unlocks: prev},
			}}
		}
		assertCommentFixtures(t, "achievements", achievementsRules, achievementsFallback, []commentFixture[achievementsState]{
			{achievementsNoneBoth, ach(0, 0, 0)},
			{achievementsNoneNow, ach(0, 0, 6)},
			{achievementsFirstUnlocks, ach(5, 3, 0)},
			{achievementsMore, ach(8, 6, 5)},
			{achievementsFewer, ach(3, 2, 5)},
			{achievementsSame, ach(5, 4, 5)},
		})
	})

	t.Run("achievement_badges", func(t *testing.T) {
		badge := func(unlocks int64, counts map[string]int64) *reportContext {
			return &reportContext{facts: reportFacts{Achievements: OJDReportAchievements{Unlocks: unlocks, UnlockedMembers: 1, Counts: counts}}}
		}
		assertCommentFixtures(t, "achievement_badges", achievementBadgesRules, achievementBadgesFallback, []commentFixture[achievementBadgesState]{
			{achievementBadgesEmpty, badge(0, nil)},
			{achievementBadgesAllHidden, badge(4, map[string]int64{"first-try-soul": 4})},
			{achievementBadgesTopTie, badge(12, map[string]int64{"first-ac": 5, "hundred-ac": 5, "first-try-soul": 2})},
			{achievementBadgesLead, badge(50, map[string]int64{"first-ac": 30, "ten-ac": 10, "first-try-soul": 10})},
		})
	})
}
