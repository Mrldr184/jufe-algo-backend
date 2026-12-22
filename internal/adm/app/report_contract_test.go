package app

import (
	"context"
	"encoding/json"
	"fmt"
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
	raw := assertCompatPlaceholders(t, body, 31)
	sections := rawSections(t, raw)
	seenKeys := map[string]bool{}
	for i, section := range sections {
		var key string
		if err := json.Unmarshal(section["key"], &key); err == nil {
			seenKeys[key] = true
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
	for _, removed := range []string{"export_activity", "ops_actions", "source_health", "classes"} {
		if seenKeys[removed] {
			t.Fatalf("removed section %q leaked into the report", removed)
		}
	}
	for _, want := range []string{"admin_classes", "elective_classes"} {
		if !seenKeys[want] {
			t.Fatalf("class section %q missing", want)
		}
	}

	// An old client that only knows notes/note still parses the 200 body.
	var legacy struct {
		Notes    []string `json:"notes"`
		Sections []struct {
			Key  string  `json:"key"`
			Note *string `json:"note"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(body, &legacy); err != nil {
		t.Fatalf("legacy client cannot parse report: %v", err)
	}
	if legacy.Notes == nil || len(legacy.Notes) != 0 {
		t.Fatalf("legacy notes=%#v, want non-nil empty slice", legacy.Notes)
	}
	if len(legacy.Sections) != 31 {
		t.Fatalf("legacy sections=%d, want 31", len(legacy.Sections))
	}
	for i, section := range legacy.Sections {
		if section.Note != nil {
			t.Fatalf("legacy section %d note=%q, want null", i, *section.Note)
		}
	}

	// The restored schema keeps the old shape; empty placeholders are enforced by the semantic check.
	negative := []struct {
		name         string
		schemaReject bool
		mutate       func(map[string]json.RawMessage)
	}{
		{"notes non-empty", false, func(m map[string]json.RawMessage) { m["notes"] = json.RawMessage(`["旧口径哨兵"]`) }},
		{"notes null", true, func(m map[string]json.RawMessage) { m["notes"] = json.RawMessage(`null`) }},
		{"notes missing", true, func(m map[string]json.RawMessage) { delete(m, "notes") }},
		{"note non-null", false, func(m map[string]json.RawMessage) {
			sections := rawSections(t, m)
			sections[0]["note"] = json.RawMessage(`"旧口径哨兵"`)
			encoded, err := json.Marshal(sections)
			if err != nil {
				t.Fatal(err)
			}
			m["sections"] = encoded
		}},
		{"note missing", true, func(m map[string]json.RawMessage) {
			sections := rawSections(t, m)
			delete(sections[0], "note")
			encoded, err := json.Marshal(sections)
			if err != nil {
				t.Fatal(err)
			}
			m["sections"] = encoded
		}},
	}
	for _, tc := range negative {
		mutated := make(map[string]json.RawMessage, len(raw))
		for key, value := range raw {
			mutated[key] = value
		}
		tc.mutate(mutated)
		encoded, err := json.Marshal(mutated)
		if err != nil {
			t.Fatal(err)
		}
		schemaErr := contractkit.CheckResponse(spec, "getPeriodReport", http.StatusOK, http.Header{"Content-Type": {"application/json"}}, encoded)
		if tc.schemaReject && schemaErr == nil {
			t.Fatalf("%s: schema accepted a structurally invalid placeholder", tc.name)
		}
		if !tc.schemaReject && schemaErr != nil {
			t.Fatalf("%s: restored old schema unexpectedly rejected the old shape: %v", tc.name, schemaErr)
		}
		if err := checkCompatPlaceholders(encoded, 31); err == nil {
			t.Fatalf("%s: compatibility assertion accepted a non-empty placeholder", tc.name)
		}
	}
}

// assertCompatPlaceholders locks the deprecated notes=[] / note=null wire shape.
func assertCompatPlaceholders(t *testing.T, body []byte, wantSections int) map[string]json.RawMessage {
	t.Helper()
	if err := checkCompatPlaceholders(body, wantSections); err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func checkCompatPlaceholders(body []byte, wantSections int) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return err
	}
	notesRaw, ok := raw["notes"]
	if !ok {
		return fmt.Errorf("period report is missing the required top-level notes field")
	}
	if strings.TrimSpace(string(notesRaw)) != "[]" {
		return fmt.Errorf("top-level notes=%s, want exact []", string(notesRaw))
	}
	var decodedNotes []string
	if err := json.Unmarshal(notesRaw, &decodedNotes); err != nil || decodedNotes == nil || len(decodedNotes) != 0 {
		return fmt.Errorf("top-level notes must decode to a non-nil empty []string: %#v err=%v", decodedNotes, err)
	}
	var sections []map[string]json.RawMessage
	if err := json.Unmarshal(raw["sections"], &sections); err != nil {
		return err
	}
	if len(sections) != wantSections {
		return fmt.Errorf("sections=%d, want %d", len(sections), wantSections)
	}
	for i, section := range sections {
		noteRaw, ok := section["note"]
		if !ok {
			return fmt.Errorf("section %d is missing the required note field", i)
		}
		if strings.TrimSpace(string(noteRaw)) != "null" {
			return fmt.Errorf("section %d note=%s, want exact null", i, string(noteRaw))
		}
	}
	return nil
}

func rawSections(t *testing.T, raw map[string]json.RawMessage) []map[string]json.RawMessage {
	t.Helper()
	var sections []map[string]json.RawMessage
	if err := json.Unmarshal(raw["sections"], &sections); err != nil {
		t.Fatal(err)
	}
	return sections
}
