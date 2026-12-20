package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"jufe-algo/test/contractkit"
)

func TestPeriodReportJSONPassesContract(t *testing.T) {
	now := mustRC(t, "2026-12-19T10:00:00+08:00")
	f := &fakeReportSources{
		iam:  IAMReportData{AccountsTotal: 12, EligibleMembers: 4, ExcludedDeleted: 1, ExcludedTest: 1, ExcludedTeacher: 1, ExcludedNonActive: 1, NewMembers: 2, RoleStudent: 8, RoleAssistant: 1, RoleAdmin: 1, RoleTeacher: 2},
		org:  ORGReportData{ClassesActive: 2, ClassesCreated: 1, RosterStudents: 10, RosterClaimed: 3, RosterUnclaimed: 7, RosterImports: 2},
		team: TeamActivityData{TeamsActive: 1, TeamsCreated: 1, MembersJoined: 2, ApplicationsCreated: 3, ApplicationsApproved: 1},
		task: TaskReportData{TasksCreated: 1, TasksDue: 1, TasksArchived: 1, ManualChecks: 2, Due: []TaskDueReportRow{{ID: "t1", Title: "任务", Status: "ACTIVE", DueAt: now, TotalMembers: 2, DoneMembers: 1}}},
		ojd: OJDReportActivity{Submits: 10, ACSubmits: 5, ActiveMembers: 2, ACMembers: 2, SolvedPairs: 3, DistinctACProblems: 2, FirstACPairs: 1, ActiveDaysSum: 4,
			DayCounts: map[int]int64{0: 2, 1: 1, 3: 1}, HourBuckets: [4]int64{1, 2, 3, 4}, Weekdays: [7]int64{1, 2, 3, 4, 0, 0, 0}, Verdicts: map[string]int64{"AC": 5, "WRONG_ANSWER": 5},
			Daily:       []OJDReportDay{{Date: "2026-12-14", Submits: 10}},
			Languages:   []OJDReportLanguage{{Label: "C++", Value: 7}, {Label: "__none__", Value: 3}},
			Platforms:   []OJDReportPlatform{{Platform: "CODEFORCES", ActiveUsers: 2, Submits: 10, ACSubmits: 5, SolvedPairs: 3}},
			HotProblems: []OJDReportHotProblem{{Platform: "CODEFORCES", ProblemKey: "p1", ProblemName: "题", Submitters: 2, ACMembers: 1, Submits: 3}},
			Leetcode:    OJDReportLeetcode{SnapshotUsers: 1, BaselineUsers: 1, SolvedTotal: 10, SolvedIncrease: commentInt64(6), IncreasedUsers: 1}},
		rank:      OJDReportRanking{Members: []OJDReportMember{{UserID: "a", Name: "甲", AdminClass: "一班", Submits: 10, ACSubmits: 5, SolvedPairs: 3, ActiveDays: 4, Rank: 1}}},
		classes:   []OJDReportClass{{Name: "一班", Type: "ADMIN", Members: 1, ActiveMembers: 1, Submits: 10, ACSubmits: 5, SolvedPairs: 3}},
		teams:     []OJDReportTeam{{Name: "队", Members: 1, ActiveMembers: 1, Submits: 10, ACSubmits: 5, SolvedPairs: 3}},
		contests:  []OJDReportContest{{Name: "赛", Platform: "CODEFORCES", StartAt: now, Participants: 1, ACTotal: 3, ACMax: 3}},
		ach:       OJDReportAchievements{Unlocks: 2, UnlockedMembers: 1, Counts: map[string]int64{"first-ac": 1, "ten-ac": 1}},
		ojiState:  OJIReportState{Bindings: []OJIReportBinding{{Platform: "CODEFORCES", BoundMembers: 1}}, SourceHealth: []OJIReportSourceHealth{{Platform: "ATCODER", Status: "ok", ConsecutiveEmpty: 0}}},
		oji:       OJIReportWindow{SyncJobsCreated: 1},
		culture:   CultureReportData{ArticlesPublished: 1, ArticlesCreated: 1, LikesAdded: 1, FavoritesAdded: 1, CategoryCounts: map[string]int64{"NOTE": 1}, TopArticles: []CultureArticleReport{{Title: "文", Category: "NOTE", Views: 2}}, HonorsCount: 1, Honors: []CultureHonorReport{{ContestName: "赛", AwardLevel: "一等奖", AwardedOn: "2026-12-15"}}},
		bulletins: 1, export: ExportReportData{JobsCreated: 1}, ops: OpsReportData{Total: 2, Actors: 1, Actions: []OpsActionReport{{Action: "admin.x", Value: 2}}},
	}
	svc, _, _ := newFakeReport(f, now)
	rep, err := svc.Generate(context.Background(), PeriodReportInput{Period: "MONTH"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatal(err)
	}
	contractkit.AssertResponse(t, spec, "getPeriodReport", http.StatusOK, http.Header{"Content-Type": {"application/json"}}, body)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["notes"]; ok {
		t.Fatal("period report must not emit the removed top-level notes field")
	}
	var sections []map[string]json.RawMessage
	if err := json.Unmarshal(raw["sections"], &sections); err != nil {
		t.Fatal(err)
	}
	if len(sections) != 33 {
		t.Fatalf("month sections=%d, want 33", len(sections))
	}
	for i, section := range sections {
		if _, ok := section["note"]; ok {
			t.Fatalf("section %d still emits the removed note field", i)
		}
		var comment string
		if err := json.Unmarshal(section["comment"], &comment); err != nil {
			t.Fatalf("section %d comment: %v", i, err)
		}
		if strings.TrimSpace(comment) == "" || comment == commentFallback {
			t.Fatalf("section %d comment=%q is empty or the global fallback", i, comment)
		}
		checkCommentText(t, "contract section "+string(rune('0'+i/10))+string(rune('0'+i%10)), comment)
	}
}
