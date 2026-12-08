//go:build integration

package perfseed

// Submission facts: 200k rows across 4 platforms and 2 years, with a deterministic
// AC/WA mix. Solved problems are derived from AC rows (one row per user/platform/
// key with the earliest AC instant), so the two tables stay consistent.

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// factBatchSize bounds the rows buffered per CopyFrom batch.
const factBatchSize = 20000

type platformSpec struct {
	name string
	key  func(int) string
}

// platformSpecs returns the four non-LeetCode platforms. LeetCode is deliberately
// absent: the fixture must never contain synthetic LeetCode submission rows.
func platformSpecs() []platformSpec {
	return []platformSpec{
		{name: "CODEFORCES", key: func(k int) string { return fmt.Sprintf("%d-%c", 1400+k, 'A'+k%3) }},
		{name: "ATCODER", key: func(k int) string { return fmt.Sprintf("abc%03d_%c", 300+k, 'a') }},
		{name: "NOWCODER", key: func(k int) string { return fmt.Sprintf("%d", 70000+k) }},
		{name: "QOJ", key: func(k int) string { return fmt.Sprintf("%d", 2000+k) }},
	}
}

type solvedRow struct {
	userID    uuid.UUID
	platform  string
	key       string
	firstACAt time.Time
}

func seedSubmissions(ctx context.Context, pool *pgxpool.Pool, cfg Config, fx *fixture) error {
	perUser := cfg.Submissions / cfg.Users
	slots := perUser / (len(fx.platforms) * KeysPerPlatform)
	if slots < 1 || perUser%(len(fx.platforms)*KeysPerPlatform) != 0 {
		return fmt.Errorf("perfseed: submissions/user %d does not fit %d platforms x %d keys",
			perUser, len(fx.platforms), KeysPerPlatform)
	}
	solved := make([]solvedRow, 0, cfg.Users*len(fx.platforms)*KeysPerPlatform)
	for start := 0; start < cfg.Submissions; start += factBatchSize {
		n := cfg.Submissions - start
		if n > factBatchSize {
			n = factBatchSize
		}
		src := pgx.CopyFromSlice(n, func(i int) ([]any, error) {
			return factRow(start+i, cfg, fx, perUser, slots, &solved), nil
		})
		if _, err := pool.CopyFrom(ctx, pgx.Identifier{"ojdata", "submissions"},
			submissionColumns(), src); err != nil {
			return fmt.Errorf("perfseed: copy submissions: %w", err)
		}
	}
	if err := copySolved(ctx, pool, solved); err != nil {
		return err
	}
	return nil
}

// factRow turns a global submission index into one deterministic row.
func factRow(global int, cfg Config, fx *fixture, perUser, slots int, solved *[]solvedRow) []any {
	userIdx := global / perUser
	pos := global % perUser
	keysPerPlatform := KeysPerPlatform * slots
	pIdx := pos / keysPerPlatform
	rem := pos % keysPerPlatform
	keyIdx := rem / slots
	slot := rem % slots
	spec := fx.platforms[pIdx]
	key := spec.key(keyIdx)

	hasAC := (userIdx+pIdx*3+keyIdx)%10 < 7
	verdict := "WRONG_ANSWER"
	if hasAC && (slot == 0 || (slot == 1 && keyIdx%3 == 0)) {
		verdict = "AC"
	}
	at := fx.submissionTime(pos, userIdx, cfg)
	if hasAC && slot == 0 {
		*solved = append(*solved, solvedRow{fx.userIDs[userIdx], spec.name, key, at})
	}
	return []any{
		fixtureID("submission", global), fx.userIDs[userIdx], spec.name,
		fmt.Sprintf("perf-%d-%d", userIdx, pos), key, "perf " + key, verdict, "Go", at, "",
	}
}

// submissionTime spreads every user's submissions uniformly over the 2-year span.
func (f *fixture) submissionTime(pos, userIdx int, cfg Config) time.Time {
	span := f.startedAt.Sub(f.spanStart)
	index := int64(pos*cfg.Users + userIdx)
	offset := time.Duration(float64(span) * float64(index) / float64(cfg.Submissions))
	return f.spanStart.Add(offset)
}

func submissionColumns() []string {
	return []string{
		"id", "user_id", "platform", "external_submit_id", "problem_key",
		"problem_name", "verdict", "language", "submitted_at", "contest_id",
	}
}

func copySolved(ctx context.Context, pool *pgxpool.Pool, solved []solvedRow) error {
	columns := []string{"user_id", "platform", "problem_key", "problem_name", "first_ac_at"}
	src := pgx.CopyFromSlice(len(solved), func(i int) ([]any, error) {
		row := solved[i]
		return []any{row.userID, row.platform, row.key, "perf " + row.key, row.firstACAt}, nil
	})
	if _, err := pool.CopyFrom(ctx, pgx.Identifier{"ojdata", "solved_problems"}, columns, src); err != nil {
		return fmt.Errorf("perfseed: copy solved problems: %w", err)
	}
	return nil
}
