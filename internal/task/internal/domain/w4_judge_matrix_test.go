package domain

// W4 独立测试（C1）· A 判定矩阵 golden（06 W4-04 / 08 §2.11-2、§2.11-9）。
//
// 本文件是纯函数矩阵：domain.Aggregate 接收「已取回的事实」（生涯 AC 集合 +
// 窗口 distinct AC 数），把 PROBLEM/COUNT/MANUAL 三类规则、人工覆盖优先、
// 非成员 checks 忽略、多成员/多 item 的完成度与 totals 一次覆盖。
//
// SQL 端口语义（[start_at,due_at) 半开、同题多 AC 去重、LEETCODE 排除、
// 过期后新 AC 不计）由 internal/task/app/w4_judge_integration_test.go 用
// 真 PG + 真 OJD JudgeSource 锁住；这里只锁纯规则。
//
// 规范条款见 .tmp/lead/TEST-PLAN-W4.md 的 T-A01/A02/A10。

import (
	"testing"
)

type w4MemberWant struct {
	done      []string
	sources   map[string]string
	completed bool
	doneItems int
}

type w4MatrixCase struct {
	name     string
	items    []Item
	members  []Member
	checks   []Check
	solved   map[string]map[string]bool
	windowAC map[string]int
	want     map[string]w4MemberWant
	totals   Totals
}

func w4Problem(id, platform, key string) Item {
	return Item{ID: id, Type: ItemTypeProblem, Platform: platform, ProblemKey: key}
}

func w4Count(id string, target int) Item {
	return Item{ID: id, Type: ItemTypeCount, TargetCount: target}
}

func w4Manual(id string) Item {
	return Item{ID: id, Type: ItemTypeManual, ManualTitle: "训练赛"}
}

func w4Solved(platform, key string) map[string]map[string]bool {
	return map[string]map[string]bool{
		"u1": {ProblemRef(platform, key): true},
	}
}

// TestW4JudgeMatrixGolden is the exhaustive pure-function matrix (T-A01/A02/A10).
func TestW4JudgeMatrixGolden(t *testing.T) {
	member := func(id string) Member { return Member{UserID: id} }
	cases := []w4MatrixCase{
		{
			name:  "problem-career-ac-before-start counts (T-A01)",
			items: []Item{w4Problem("p1", "CODEFORCES", "1679-B")},
			// The AC fact is supplied regardless of first_ac_at: the use case reads
			// solved_problems with no time filter, so a pre-assignment AC still counts.
			members: []Member{member("u1")},
			solved:  w4Solved("CODEFORCES", "1679-B"),
			want: map[string]w4MemberWant{
				"u1": {done: []string{"p1"}, sources: map[string]string{"p1": SourceAuto}, completed: true, doneItems: 1},
			},
			totals: Totals{Done: 1, Total: 1, Percent: 100},
		},
		{
			name:    "problem-same-key-different-platform does not count (T-A02)",
			items:   []Item{w4Problem("p1", "CODEFORCES", "1679-B")},
			members: []Member{member("u1")},
			solved:  w4Solved("ATCODER", "1679-B"),
			want: map[string]w4MemberWant{
				"u1": {sources: map[string]string{"p1": SourceNone}},
			},
			totals: Totals{Done: 0, Total: 1, Percent: 0},
		},
		{
			name:    "problem-unsolved",
			items:   []Item{w4Problem("p1", "NOWCODER", "12345")},
			members: []Member{member("u1")},
			want: map[string]w4MemberWant{
				"u1": {sources: map[string]string{"p1": SourceNone}},
			},
			totals: Totals{Done: 0, Total: 1, Percent: 0},
		},
		{
			name:     "count-at-threshold-and-over (T-A04 boundary)",
			items:    []Item{w4Count("c1", 3)},
			members:  []Member{member("u1"), member("u2"), member("u3")},
			windowAC: map[string]int{"u1": 3, "u2": 5, "u3": 2},
			want: map[string]w4MemberWant{
				"u1": {done: []string{"c1"}, sources: map[string]string{"c1": SourceAuto}, completed: true, doneItems: 1},
				"u2": {done: []string{"c1"}, sources: map[string]string{"c1": SourceAuto}, completed: true, doneItems: 1},
				"u3": {sources: map[string]string{"c1": SourceNone}},
			},
			totals: Totals{Done: 2, Total: 3, Percent: 67},
		},
		{
			name:     "count-zero-window",
			items:    []Item{w4Count("c1", 1)},
			members:  []Member{member("u1")},
			windowAC: map[string]int{"u1": 0},
			want: map[string]w4MemberWant{
				"u1": {sources: map[string]string{"c1": SourceNone}},
			},
			totals: Totals{Done: 0, Total: 1, Percent: 0},
		},
		{
			name:    "manual-confirmed completes (T-A08)",
			items:   []Item{w4Manual("m1")},
			members: []Member{member("u1")},
			checks:  []Check{{TaskID: "t1", ItemID: "m1", UserID: "u1", CheckedBy: "staff"}},
			want: map[string]w4MemberWant{
				"u1": {done: []string{"m1"}, sources: map[string]string{"m1": SourceManual}, completed: true, doneItems: 1},
			},
			totals: Totals{Done: 1, Total: 1, Percent: 100},
		},
		{
			name:    "manual-unconfirmed stays open",
			items:   []Item{w4Manual("m1")},
			members: []Member{member("u1")},
			want: map[string]w4MemberWant{
				"u1": {sources: map[string]string{"m1": SourceNone}},
			},
			totals: Totals{Done: 0, Total: 1, Percent: 0},
		},
		{
			name:    "manual-check-wins-over-auto (T-A09)",
			items:   []Item{w4Problem("p1", "CODEFORCES", "1679-B")},
			members: []Member{member("u1")},
			checks:  []Check{{TaskID: "t1", ItemID: "p1", UserID: "u1", CheckedBy: "staff"}},
			solved:  w4Solved("CODEFORCES", "1679-B"),
			want: map[string]w4MemberWant{
				"u1": {done: []string{"p1"}, sources: map[string]string{"p1": SourceManual}, completed: true, doneItems: 1},
			},
			totals: Totals{Done: 1, Total: 1, Percent: 100},
		},
		{
			name:    "manual-revoked-falls-back-to-auto (T-A09)",
			items:   []Item{w4Problem("p1", "CODEFORCES", "1679-B")},
			members: []Member{member("u1")},
			// Revoking a check deletes the row; the auto fact still completes it.
			solved: w4Solved("CODEFORCES", "1679-B"),
			want: map[string]w4MemberWant{
				"u1": {done: []string{"p1"}, sources: map[string]string{"p1": SourceAuto}, completed: true, doneItems: 1},
			},
			totals: Totals{Done: 1, Total: 1, Percent: 100},
		},
		{
			name:    "check-of-non-member-is-ignored",
			items:   []Item{w4Manual("m1")},
			members: []Member{member("u1")},
			checks:  []Check{{TaskID: "t1", ItemID: "m1", UserID: "stranger", CheckedBy: "staff"}},
			want: map[string]w4MemberWant{
				"u1": {sources: map[string]string{"m1": SourceNone}},
			},
			totals: Totals{Done: 0, Total: 1, Percent: 0},
		},
		{
			name:    "progress-partial-is-not-completed (T-A10)",
			items:   []Item{w4Problem("p1", "CODEFORCES", "1679-B"), w4Count("c1", 2), w4Manual("m1")},
			members: []Member{member("u1")},
			solved:  w4Solved("CODEFORCES", "1679-B"),
			windowAC: map[string]int{
				"u1": 10,
			},
			want: map[string]w4MemberWant{
				"u1": {
					done: []string{"p1", "c1"},
					sources: map[string]string{
						"p1": SourceAuto, "c1": SourceAuto, "m1": SourceNone,
					},
					completed: false, doneItems: 2,
				},
			},
			totals: Totals{Done: 2, Total: 3, Percent: 67},
		},
		{
			name:     "progress-all-items-completed (T-A10)",
			items:    []Item{w4Problem("p1", "CODEFORCES", "1679-B"), w4Count("c1", 2), w4Manual("m1")},
			members:  []Member{member("u1")},
			checks:   []Check{{TaskID: "t1", ItemID: "m1", UserID: "u1", CheckedBy: "staff"}},
			solved:   w4Solved("CODEFORCES", "1679-B"),
			windowAC: map[string]int{"u1": 2},
			want: map[string]w4MemberWant{
				"u1": {
					done: []string{"p1", "c1", "m1"},
					sources: map[string]string{
						"p1": SourceAuto, "c1": SourceAuto, "m1": SourceManual,
					},
					completed: true, doneItems: 3,
				},
			},
			totals: Totals{Done: 3, Total: 3, Percent: 100},
		},
		{
			name:    "empty-items-never-completes (boundary)",
			items:   nil,
			members: []Member{member("u1")},
			want: map[string]w4MemberWant{
				"u1": {sources: map[string]string{}, completed: false, doneItems: 0},
			},
			totals: Totals{Done: 0, Total: 0, Percent: 0},
		},
		{
			name:    "empty-members-yield-empty-aggregate (boundary)",
			items:   []Item{w4Problem("p1", "CODEFORCES", "1-A")},
			members: nil,
			solved:  w4Solved("CODEFORCES", "1-A"),
			totals:  Totals{Done: 0, Total: 0, Percent: 0},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			judgement := Aggregate(testCase.items, testCase.members, testCase.checks, testCase.solved, testCase.windowAC)
			if judgement.Totals != testCase.totals {
				t.Fatalf("totals = %+v, want %+v", judgement.Totals, testCase.totals)
			}
			if len(judgement.Members) != len(testCase.members) {
				t.Fatalf("member rows = %d, want %d", len(judgement.Members), len(testCase.members))
			}
			for _, member := range testCase.members {
				want, ok := testCase.want[member.UserID]
				if !ok {
					t.Fatalf("no expectation for member %s", member.UserID)
				}
				progress, found := judgement.ProgressOf(member.UserID)
				if !found {
					t.Fatalf("member %s missing from judgement", member.UserID)
				}
				if progress.Completed != want.completed {
					t.Fatalf("%s completed = %v, want %v (%+v)", member.UserID, progress.Completed, want.completed, progress)
				}
				if progress.DoneItems != want.doneItems {
					t.Fatalf("%s doneItems = %d, want %d", member.UserID, progress.DoneItems, want.doneItems)
				}
				if progress.TotalItems != len(testCase.items) {
					t.Fatalf("%s totalItems = %d, want %d", member.UserID, progress.TotalItems, len(testCase.items))
				}
				for _, item := range testCase.items {
					wantSource, expected := want.sources[item.ID]
					if !expected {
						wantSource = SourceNone
					}
					gotSource := progress.Source[item.ID]
					if wantSource == SourceNone {
						// Source only carries entries for done items; NONE is the absence.
						if gotSource != "" {
							t.Fatalf("%s item %s source = %q, want no source entry", member.UserID, item.ID, gotSource)
						}
					} else if gotSource != wantSource {
						t.Fatalf("%s item %s source = %q, want %q", member.UserID, item.ID, gotSource, wantSource)
					}
					if done := progress.Done[item.ID]; done != (wantSource != SourceNone) {
						t.Fatalf("%s item %s done = %v, source %q", member.UserID, item.ID, done, wantSource)
					}
				}
				if judgement.Completed(member.UserID) != want.completed {
					t.Fatalf("Completed(%s) mismatch", member.UserID)
				}
			}
			// Unknown users must not be reported as members.
			if _, ok := judgement.ProgressOf("nobody"); ok {
				t.Fatal("unknown user must not be in the judgement")
			}
			if judgement.Completed("nobody") {
				t.Fatal("unknown user must not be completed")
			}
			// Item aggregates: Done equals the number of members with that item done.
			for _, aggregate := range judgement.Items {
				wantDone := 0
				for _, memberWant := range testCase.want {
					for _, itemID := range memberWant.done {
						if itemID == aggregate.ItemID {
							wantDone++
						}
					}
				}
				if aggregate.Done != wantDone {
					t.Fatalf("item %s aggregate done = %d, want %d", aggregate.ItemID, aggregate.Done, wantDone)
				}
			}
		})
	}
}

// TestW4AggregateMultiMemberItemAggregates covers cross-member counters used by
// statistics (statistics count done per item; manual checks are counted separately).
func TestW4AggregateMultiMemberItemAggregates(t *testing.T) {
	items := []Item{w4Problem("p1", "CODEFORCES", "1-A"), w4Manual("m1")}
	members := []Member{{UserID: "u1"}, {UserID: "u2"}, {UserID: "u3"}}
	checks := []Check{
		{TaskID: "t1", ItemID: "m1", UserID: "u1", CheckedBy: "staff"},
		{TaskID: "t1", ItemID: "p1", UserID: "u2", CheckedBy: "staff"},
	}
	solved := map[string]map[string]bool{
		"u1": {ProblemRef("CODEFORCES", "1-A"): true},
	}
	judgement := Aggregate(items, members, checks, solved, nil)

	p1 := judgement.Items[0]
	if p1.ItemID != "p1" || p1.Done != 2 || p1.Checked != 1 {
		t.Fatalf("p1 aggregate = %+v, want done=2 checked=1", p1)
	}
	m1 := judgement.Items[1]
	if m1.ItemID != "m1" || m1.Done != 1 || m1.Checked != 1 {
		t.Fatalf("m1 aggregate = %+v, want done=1 checked=1", m1)
	}
	// u2's manual check turns p1 into MANUAL even though only u1 solved it.
	u2, _ := judgement.ProgressOf("u2")
	if u2.Source["p1"] != SourceManual {
		t.Fatalf("u2 p1 source = %q", u2.Source["p1"])
	}
	// Totals count member x item slots: u1 (2) + u2 (1) + u3 (0) = 3 / 6 = 50%.
	if judgement.Totals != (Totals{Done: 3, Total: 6, Percent: 50}) {
		t.Fatalf("totals = %+v", judgement.Totals)
	}
}
