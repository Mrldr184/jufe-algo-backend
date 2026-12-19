package domain

// C0 list order is a pure rule: not-finished rows (RUNNING/UPCOMING, end_at NULL,
// end_at == snapshot) come first by start_at ASC, then finished rows by start_at
// DESC. Ties invert with the bucket direction: id ASC for open rows, id DESC for
// finished rows (calendar uses its (start_at, platform, external id) triple).

import (
	"slices"
	"testing"
	"time"
)

func sortTestEnd(t time.Time) *time.Time { return &t }

func TestCompareContestOrderC0(t *testing.T) {
	snap := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	rows := []ContestSortKey{
		// 三阶段交错：输入故意打乱，不依赖当前实现的顺序。
		{StartAt: snap.Add(-24 * time.Hour), EndAt: sortTestEnd(snap.Add(-23 * time.Hour)), ID: "fin-new"},
		{StartAt: snap.Add(-2 * time.Hour), EndAt: sortTestEnd(snap.Add(1 * time.Hour)), ID: "run-a"},
		{StartAt: snap.Add(-72 * time.Hour), EndAt: sortTestEnd(snap.Add(-70 * time.Hour)), ID: "fin-old"},
		{StartAt: snap.Add(1 * time.Hour), EndAt: sortTestEnd(snap.Add(2 * time.Hour)), ID: "up-soon"},
		{StartAt: snap.Add(-3 * time.Hour), EndAt: nil, ID: "run-open"},
		{StartAt: snap.Add(-30 * time.Minute), EndAt: sortTestEnd(snap), ID: "end-now"},
		{StartAt: snap, EndAt: sortTestEnd(snap.Add(1 * time.Hour)), ID: "start-now"},
		{StartAt: snap.Add(3 * time.Hour), EndAt: sortTestEnd(snap.Add(4 * time.Hour)), ID: "up-later"},
		{StartAt: snap.Add(-12 * time.Hour), EndAt: sortTestEnd(snap.Add(-11 * time.Hour)), ID: "fin-a"},
		{StartAt: snap.Add(-12 * time.Hour), EndAt: sortTestEnd(snap.Add(-11 * time.Hour)), ID: "fin-b"},
		{StartAt: snap.Add(2 * time.Hour), EndAt: sortTestEnd(snap.Add(3 * time.Hour)), ID: "tie-a"},
		{StartAt: snap.Add(2 * time.Hour), EndAt: sortTestEnd(snap.Add(3 * time.Hour)), ID: "tie-b"},
		{StartAt: snap.Add(-48 * time.Hour), EndAt: sortTestEnd(snap.Add(-47 * time.Hour)), ID: "fin-mid"},
	}
	slices.SortFunc(rows, func(a, b ContestSortKey) int { return CompareContestOrder(a, b, snap) })
	want := []string{
		"run-open", "run-a", "end-now", "start-now", "up-soon", "tie-a", "tie-b", "up-later",
		"fin-b", "fin-a", "fin-new", "fin-mid", "fin-old",
	}
	got := make([]string, 0, len(rows))
	for _, row := range rows {
		got = append(got, row.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("C0 order = %v, want %v", got, want)
	}
}

func TestContestOrderBoundaries(t *testing.T) {
	snap := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	// end_at == snapshot is still RUNNING (not finished); end_at NULL is never finished.
	if ContestFinished(sortTestEnd(snap), snap) {
		t.Fatal("end_at == snapshot must stay in the not-finished bucket")
	}
	if ContestFinished(nil, snap) {
		t.Fatal("end_at NULL must never be finished")
	}
	if !ContestFinished(sortTestEnd(snap.Add(-time.Nanosecond)), snap) {
		t.Fatal("end_at just before snapshot must be finished")
	}
	if got := ContestPhase(snap, sortTestEnd(snap.Add(time.Hour)), snap); got != PhaseRunning {
		t.Fatalf("start_at == snapshot phase = %s, want RUNNING", got)
	}
	if got := ContestPhase(snap.Add(-time.Hour), sortTestEnd(snap), snap); got != PhaseRunning {
		t.Fatalf("end_at == snapshot phase = %s, want RUNNING", got)
	}
	if got := ContestPhase(snap.Add(-time.Hour), nil, snap); got != PhaseRunning {
		t.Fatalf("end_at NULL phase = %s, want RUNNING", got)
	}

	open := ContestSortKey{StartAt: snap, EndAt: sortTestEnd(snap.Add(time.Hour)), ID: "z"}
	laterOpen := ContestSortKey{StartAt: snap.Add(time.Minute), EndAt: nil, ID: "a"}
	finished := ContestSortKey{StartAt: snap.Add(-time.Hour), EndAt: sortTestEnd(snap.Add(-time.Minute)), ID: "a"}
	if CompareContestOrder(open, laterOpen, snap) >= 0 {
		t.Fatal("not-finished rows must sort by start_at ASC")
	}
	if CompareContestOrder(open, finished, snap) >= 0 {
		t.Fatal("not-finished rows must stay before finished rows")
	}
	if CompareContestOrder(finished, open, snap) <= 0 {
		t.Fatal("finished rows must sort after not-finished rows")
	}
}

func TestContestOrderTieDirection(t *testing.T) {
	snap := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	openStart, finStart := snap.Add(time.Hour), snap.Add(-time.Hour)
	openA := ContestSortKey{StartAt: openStart, EndAt: nil, ID: "a"}
	openB := ContestSortKey{StartAt: openStart, EndAt: nil, ID: "b"}
	finA := ContestSortKey{StartAt: finStart, EndAt: sortTestEnd(snap.Add(-time.Minute)), ID: "a"}
	finB := ContestSortKey{StartAt: finStart, EndAt: sortTestEnd(snap.Add(-time.Minute)), ID: "b"}
	if CompareContestOrder(openA, openB, snap) >= 0 {
		t.Fatal("same start_at, not-finished: id must sort ASC")
	}
	if CompareContestOrder(finA, finB, snap) <= 0 {
		t.Fatal("same start_at, finished: id must sort DESC")
	}
	if CompareContestOrder(openA, openA, snap) != 0 {
		t.Fatal("a row must compare equal to itself")
	}
}

func TestCompareCalendarOrderC0(t *testing.T) {
	snap := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	rows := []CalendarSortKey{
		{StartAt: snap.Add(-24 * time.Hour), EndAt: snap.Add(-23 * time.Hour), Platform: "ATCODER", ExternalID: "fin-new"},
		{StartAt: snap.Add(-2 * time.Hour), EndAt: snap.Add(time.Hour), Platform: "NOWCODER", ExternalID: "run"},
		{StartAt: snap.Add(-72 * time.Hour), EndAt: snap.Add(-70 * time.Hour), Platform: "CODEFORCES", ExternalID: "fin-old"},
		{StartAt: snap.Add(1 * time.Hour), EndAt: snap.Add(2 * time.Hour), Platform: "CODEFORCES", ExternalID: "up"},
		{StartAt: snap.Add(-time.Hour), EndAt: snap, Platform: "QOJ", ExternalID: "end-now"},
		{StartAt: snap, EndAt: snap.Add(time.Hour), Platform: "CODEFORCES", ExternalID: "start-now"},
		{StartAt: snap.Add(2 * time.Hour), EndAt: snap.Add(3 * time.Hour), Platform: "CODEFORCES", ExternalID: "tie-b"},
		{StartAt: snap.Add(2 * time.Hour), EndAt: snap.Add(3 * time.Hour), Platform: "CODEFORCES", ExternalID: "tie-a"},
		{StartAt: snap.Add(2 * time.Hour), EndAt: snap.Add(3 * time.Hour), Platform: "ATCODER", ExternalID: "tie-z"},
		{StartAt: snap.Add(-12 * time.Hour), EndAt: snap.Add(-11 * time.Hour), Platform: "CODEFORCES", ExternalID: "fin-tie-z"},
		{StartAt: snap.Add(-12 * time.Hour), EndAt: snap.Add(-11 * time.Hour), Platform: "CODEFORCES", ExternalID: "fin-tie-y"},
		{StartAt: snap.Add(-12 * time.Hour), EndAt: snap.Add(-11 * time.Hour), Platform: "ATCODER", ExternalID: "fin-tie-x"},
	}
	slices.SortFunc(rows, func(a, b CalendarSortKey) int { return CompareCalendarOrder(a, b, snap) })
	want := []string{
		"NOWCODER|run", "QOJ|end-now", "CODEFORCES|start-now", "CODEFORCES|up",
		"ATCODER|tie-z", "CODEFORCES|tie-a", "CODEFORCES|tie-b",
		"CODEFORCES|fin-tie-z", "CODEFORCES|fin-tie-y", "ATCODER|fin-tie-x", "ATCODER|fin-new", "CODEFORCES|fin-old",
	}
	got := make([]string, 0, len(rows))
	for _, row := range rows {
		got = append(got, row.Platform+"|"+row.ExternalID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("calendar C0 order = %v, want %v", got, want)
	}
	if CalendarFinished(snap, snap) {
		t.Fatal("calendar end_at == snapshot must stay not-finished")
	}
}
