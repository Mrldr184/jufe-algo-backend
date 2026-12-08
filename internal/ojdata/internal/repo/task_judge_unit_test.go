package repo

// Unit coverage for the pure parts of the TASK judging port: empty-input
// short-circuit (must not touch the DB), id parsing, result grouping and error
// wrapping. The SQL semantics themselves are covered by the integration test.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	ojdatarepo "jufe-algo/internal/ojdata/internal/repo/db"
)

type fakeJudgeQuerier struct {
	solvedRows []ojdatarepo.SolvedKeysRow
	countRows  []ojdatarepo.CountDistinctACInWindowRow
	solvedErr  error
	countErr   error
	calls      int
}

func (f *fakeJudgeQuerier) SolvedKeys(context.Context, ojdatarepo.SolvedKeysParams) ([]ojdatarepo.SolvedKeysRow, error) {
	f.calls++
	return f.solvedRows, f.solvedErr
}

func (f *fakeJudgeQuerier) CountDistinctACInWindow(context.Context, ojdatarepo.CountDistinctACInWindowParams) ([]ojdatarepo.CountDistinctACInWindowRow, error) {
	f.calls++
	return f.countRows, f.countErr
}

var errSentinel = errors.New("sentinel db failure")

// TestTaskJudgeEmptyInputSkipsDatabase proves empty input returns an empty map
// without any DB access: a zero Repo has a nil pool and would panic otherwise.
func TestTaskJudgeEmptyInputSkipsDatabase(t *testing.T) {
	var store Repo
	ctx := context.Background()

	solved, err := store.SolvedKeys(ctx, nil, "CODEFORCES", []string{"1-A"})
	if err != nil || solved == nil || len(solved) != 0 {
		t.Fatalf("empty users: map=%v err=%v", solved, err)
	}
	solved, err = store.SolvedKeys(ctx, []string{uuid.NewString()}, "", []string{"1-A"})
	if err != nil || len(solved) != 0 {
		t.Fatalf("empty platform: map=%v err=%v", solved, err)
	}
	solved, err = store.SolvedKeys(ctx, []string{uuid.NewString()}, "CODEFORCES", nil)
	if err != nil || len(solved) != 0 {
		t.Fatalf("empty keys: map=%v err=%v", solved, err)
	}
	counts, err := store.CountDistinctACInWindow(ctx, nil, time.Now(), time.Now())
	if err != nil || counts == nil || len(counts) != 0 {
		t.Fatalf("empty users (count): map=%v err=%v", counts, err)
	}
}

// TestTaskJudgeRejectsMalformedUserID proves a bad id fails the batch loudly.
func TestTaskJudgeRejectsMalformedUserID(t *testing.T) {
	var store Repo
	ctx := context.Background()

	_, err := store.SolvedKeys(ctx, []string{"not-a-uuid"}, "CODEFORCES", []string{"1-A"})
	if err == nil || !strings.Contains(err.Error(), "judge user id") {
		t.Fatalf("solved keys malformed id: err=%v", err)
	}
	_, err = store.CountDistinctACInWindow(ctx, []string{uuid.NewString(), "bad"}, time.Now(), time.Now())
	if err == nil || !strings.Contains(err.Error(), "judge user id") {
		t.Fatalf("count malformed id: err=%v", err)
	}
}

// TestTaskJudgeWrapsQueryErrors proves query failures keep their cause.
func TestTaskJudgeWrapsQueryErrors(t *testing.T) {
	ctx := context.Background()
	ids := []uuid.UUID{uuid.New()}

	_, err := fetchSolvedKeys(ctx, &fakeJudgeQuerier{solvedErr: errSentinel}, ids, "CODEFORCES", []string{"1-A"})
	if !errors.Is(err, errSentinel) || !strings.Contains(err.Error(), "judge solved keys") {
		t.Fatalf("solved keys error not wrapped: %v", err)
	}
	_, err = fetchCountDistinctAC(ctx, &fakeJudgeQuerier{countErr: errSentinel}, ids, time.Now(), time.Now())
	if !errors.Is(err, errSentinel) || !strings.Contains(err.Error(), "judge count ac in window") {
		t.Fatalf("count ac error not wrapped: %v", err)
	}
}

// TestGroupSolvedKeysBuildsPerUserSets covers multi-user grouping and key dedupe.
func TestGroupSolvedKeysBuildsPerUserSets(t *testing.T) {
	alice, bob := uuid.New(), uuid.New()
	rows := []ojdatarepo.SolvedKeysRow{
		{UserID: alice, ProblemKey: "1-A"},
		{UserID: alice, ProblemKey: "1-B"},
		{UserID: bob, ProblemKey: "2-C"},
	}
	got := groupSolvedKeys(rows)
	if len(got) != 2 || !got[alice.String()]["1-A"] || !got[alice.String()]["1-B"] || got[alice.String()]["2-C"] {
		t.Fatalf("alice set = %v", got[alice.String()])
	}
	if len(got[bob.String()]) != 1 || !got[bob.String()]["2-C"] {
		t.Fatalf("bob set = %v", got[bob.String()])
	}
	if empty := groupSolvedKeys(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("nil rows -> %v", empty)
	}
}

// TestGroupCountDistinctACConvertsToInt covers the bigint -> int mapping.
func TestGroupCountDistinctACConvertsToInt(t *testing.T) {
	alice, bob := uuid.New(), uuid.New()
	got := groupCountDistinctAC([]ojdatarepo.CountDistinctACInWindowRow{
		{UserID: alice, AcCount: 3},
		{UserID: bob, AcCount: 1},
	})
	if got[alice.String()] != 3 || got[bob.String()] != 1 || len(got) != 2 {
		t.Fatalf("counts = %v", got)
	}
	if empty := groupCountDistinctAC(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("nil rows -> %v", empty)
	}
}
