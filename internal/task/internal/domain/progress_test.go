package domain

import (
	"testing"
)

func problemItems() []Item {
	return []Item{
		{ID: "p1", Type: ItemTypeProblem, Platform: "CODEFORCES", ProblemKey: "1679-B"},
		{ID: "c1", Type: ItemTypeCount, TargetCount: 3},
		{ID: "m1", Type: ItemTypeManual, ManualTitle: "手动项"},
	}
}

func TestAggregateManualOverridesAuto(t *testing.T) {
	items := problemItems()
	members := []Member{{UserID: "u1"}}
	// u1 did not solve p1 but a manual check exists -> done with MANUAL source.
	checks := []Check{{TaskID: "t1", ItemID: "p1", UserID: "u1", CheckedBy: "staff"}}
	judgement := Aggregate(items, members, checks, nil, nil)
	progress, ok := judgement.ProgressOf("u1")
	if !ok || !progress.Done["p1"] {
		t.Fatalf("manual check must complete the item: %+v", progress)
	}
	if progress.Source["p1"] != SourceManual {
		t.Fatalf("source = %q, want MANUAL", progress.Source["p1"])
	}
	if progress.Completed {
		t.Fatal("task must not be complete (count/manual still open)")
	}
}

func TestAggregateCountThreshold(t *testing.T) {
	items := []Item{{ID: "c1", Type: ItemTypeCount, TargetCount: 3}}
	members := []Member{{UserID: "u1"}, {UserID: "u2"}}
	windowAC := map[string]int{"u1": 3, "u2": 2}
	judgement := Aggregate(items, members, nil, nil, windowAC)
	done, _ := judgement.ProgressOf("u1")
	if !done.Done["c1"] || done.Source["c1"] != SourceAuto {
		t.Fatalf("u1 reached the target: %+v", done)
	}
	notDone, _ := judgement.ProgressOf("u2")
	if notDone.Done["c1"] {
		t.Fatalf("u2 below target must not complete: %+v", notDone)
	}
}

func TestAggregateProblemSolved(t *testing.T) {
	items := []Item{{ID: "p1", Type: ItemTypeProblem, Platform: "CODEFORCES", ProblemKey: "1679-B"}}
	members := []Member{{UserID: "u1"}}
	solved := map[string]map[string]bool{
		"u1": {ProblemRef("CODEFORCES", "1679-B"): true},
	}
	judgement := Aggregate(items, members, nil, solved, nil)
	progress, _ := judgement.ProgressOf("u1")
	if !progress.Completed || progress.Source["p1"] != SourceAuto {
		t.Fatalf("solved problem must complete the single-item task: %+v", progress)
	}
	if judgement.Totals.Done != 1 || judgement.Totals.Total != 1 || judgement.Totals.Percent != 100 {
		t.Fatalf("unexpected totals: %+v", judgement.Totals)
	}
}

func TestAggregateCompletesWhenEveryItemDone(t *testing.T) {
	items := problemItems()
	members := []Member{{UserID: "u1"}}
	checks := []Check{{TaskID: "t1", ItemID: "m1", UserID: "u1", CheckedBy: "staff"}}
	solved := map[string]map[string]bool{"u1": {ProblemRef("CODEFORCES", "1679-B"): true}}
	windowAC := map[string]int{"u1": 10}
	judgement := Aggregate(items, members, checks, solved, windowAC)
	progress, _ := judgement.ProgressOf("u1")
	if !progress.Completed || progress.DoneItems != 3 {
		t.Fatalf("all items done: %+v", progress)
	}
	if judgement.Totals.Percent != 100 {
		t.Fatalf("percent = %d, want 100", judgement.Totals.Percent)
	}
	// per-item aggregates: each item done by the single member.
	for _, aggregate := range judgement.Items {
		if aggregate.Done != 1 {
			t.Fatalf("item %s done = %d, want 1", aggregate.ItemID, aggregate.Done)
		}
	}
}

func TestAggregateIgnoresChecksOfNonMembers(t *testing.T) {
	items := problemItems()
	members := []Member{{UserID: "u1"}}
	checks := []Check{{TaskID: "t1", ItemID: "m1", UserID: "stranger", CheckedBy: "staff"}}
	judgement := Aggregate(items, members, checks, nil, nil)
	progress, _ := judgement.ProgressOf("u1")
	if progress.Done["m1"] {
		t.Fatalf("check from a non-member leaked: %+v", progress)
	}
}

func TestPercentRounding(t *testing.T) {
	cases := []struct{ done, total, want int }{
		{0, 0, 0}, {0, 3, 0}, {1, 3, 33}, {2, 3, 67}, {3, 3, 100}, {1, 2, 50},
	}
	for _, testCase := range cases {
		if got := Percent(testCase.done, testCase.total); got != testCase.want {
			t.Fatalf("Percent(%d,%d) = %d, want %d", testCase.done, testCase.total, got, testCase.want)
		}
	}
}
