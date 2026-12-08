//go:build integration

package repo_test

// Signals job integration: identical inputs twice -> identical Signals, and the
// job writes nothing by itself (distribution is not persisted).

import (
	"context"
	"reflect"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
)

func TestIntegrationSignalsJobIsIdempotent(t *testing.T) {
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, domain.Shanghai)
	ingest, store, pool, _ := newStackWithDB(t, now)
	ctx := context.Background()
	userID := newUser(t, pool)
	subs := []app.NewSubmission{
		{Platform: "CodeForces", ExternalSubmitID: "s1", ProblemKey: "1-A", Verdict: "AC",
			SubmittedAt: now.Add(-48 * time.Hour)},
		{Platform: "CodeForces", ExternalSubmitID: "s2", ProblemKey: "2-B",
			Verdict: "WRONG_ANSWER", SubmittedAt: now.Add(-47 * time.Hour)},
		{Platform: "CodeForces", ExternalSubmitID: "s3", ProblemKey: "2-B", Verdict: "AC",
			SubmittedAt: now.Add(-46 * time.Hour)},
	}
	if _, err := ingest.Ingest(ctx, app.IngestInput{UserID: userID, Platform: "CodeForces",
		FullHistory: true, Submissions: subs}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	service := app.NewSignalsService(store, part2Clock{now: now}, nil, nil)
	first, err := service.ComputeAll(ctx)
	if err != nil {
		t.Fatalf("compute first: %v", err)
	}
	second, err := service.ComputeAll(ctx)
	if err != nil {
		t.Fatalf("compute second: %v", err)
	}
	if len(first) != len(second) || len(first) == 0 {
		t.Fatalf("signals count changed: %d -> %d", len(first), len(second))
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("signals changed between runs:\n%+v\n%+v", first, second)
	}
	var unlocks int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM ojdata.achievement_unlocks").Scan(&unlocks); err != nil {
		t.Fatalf("count unlocks: %v", err)
	}
	if unlocks != 0 {
		t.Fatalf("signals computation wrote %d unlock rows", unlocks)
	}
}
