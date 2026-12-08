package domain

import (
	"encoding/json"
	"testing"
	"time"
)

func buildTestSnapshot(t *testing.T) Snapshot {
	t.Helper()
	archivedAt := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	task := Task{
		ID: "t1", Title: "第五周训练", CreatorID: "c1", CreatorRole: "TEACHER",
		StartAt: archivedAt.Add(-7 * 24 * time.Hour), DueAt: archivedAt,
		CreatedAt: archivedAt.Add(-8 * 24 * time.Hour),
		Items: []Item{
			{ID: "p1", Type: ItemTypeProblem, Platform: "CODEFORCES", ProblemKey: "1679-B"},
			{ID: "m1", Type: ItemTypeManual, ManualTitle: "训练赛"},
		},
		Targets: []Target{{Type: TargetTypeClass, TargetID: "class1", TargetName: "计科2301"}},
	}
	members := []Member{{UserID: "u1", Name: "张三", ClassID: "class1"}, {UserID: "u2", Name: "李四", ClassID: "class1"}}
	checks := []Check{{ItemID: "m1", UserID: "u1"}}
	solved := map[string]map[string]bool{"u1": {ProblemRef("CODEFORCES", "1679-B"): true}}
	judgement := Aggregate(task.Items, members, checks, solved, nil)
	return BuildSnapshot(task, members, judgement, archivedAt)
}

func TestSnapshotRoundTrip(t *testing.T) {
	snapshot := buildTestSnapshot(t)
	if snapshot.AlgorithmVersion != SnapshotAlgorithmVersion {
		t.Fatalf("algorithm version = %q", snapshot.AlgorithmVersion)
	}
	if snapshot.MemberCount() != 2 || snapshot.CompletedCount() != 1 {
		t.Fatalf("members=%d completed=%d", snapshot.MemberCount(), snapshot.CompletedCount())
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	parsed, err := ParseSnapshot(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	progress, ok := parsed.ProgressOf("u1")
	if !ok || !progress.Completed || progress.DoneItems != 2 {
		t.Fatalf("u1 progress lost: %+v", progress)
	}
	if progress.Source["p1"] != SourceAuto || progress.Source["m1"] != SourceManual {
		t.Fatalf("sources not frozen: %+v", progress.Source)
	}
	second, ok := parsed.ProgressOf("u2")
	if !ok || second.Completed || second.DoneItems != 0 {
		t.Fatalf("u2 progress lost: %+v", second)
	}
	if _, ok := parsed.ProgressOf("stranger"); ok {
		t.Fatal("non-member must not be in the snapshot")
	}
	if aggregate := parsed.ItemAggregateOf("p1"); aggregate.Done != 1 {
		t.Fatalf("p1 aggregate = %+v", aggregate)
	}
	if parsed.Totals.Total != 4 || parsed.Totals.Done != 2 || parsed.Totals.Percent != 50 {
		t.Fatalf("totals = %+v", parsed.Totals)
	}
}

func TestSnapshotStableJSON(t *testing.T) {
	first, err := json.Marshal(buildTestSnapshot(t))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for i := 0; i < 5; i++ {
		again, marshalErr := json.Marshal(buildTestSnapshot(t))
		if marshalErr != nil {
			t.Fatalf("marshal: %v", marshalErr)
		}
		if string(first) != string(again) {
			t.Fatalf("snapshot JSON is not deterministic: %s vs %s", first, again)
		}
	}
}

func TestParseSnapshotRejectsUnknownVersion(t *testing.T) {
	raw := []byte(`{"algorithm_version":"task-snapshot-v9","members":[],"items":[]}`)
	if _, err := ParseSnapshot(raw); err == nil {
		t.Fatal("unknown snapshot version must be rejected")
	}
	if _, err := ParseSnapshot([]byte("{")); err == nil {
		t.Fatal("invalid JSON must be rejected")
	}
}
