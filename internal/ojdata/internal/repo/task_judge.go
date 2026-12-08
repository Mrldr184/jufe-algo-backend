package repo

// TaskJudgeSource implementation: the two batch reads TASK's judging engine needs
// (08 §2.11-2 / 06 W4-04).
//
// Everything here is read-only and tx-aware through queriesFor, so a judging pass
// that runs inside a caller transaction sees a consistent snapshot. Empty input is
// short-circuited before any query (an empty uuid[] would still cost a round trip).

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
	ojdatarepo "jufe-algo/internal/ojdata/internal/repo/db"
)

var _ app.TaskJudgeSource = (*Repo)(nil)

// SolvedKeys returns each user's AC'd problem keys for one platform.
func (r *Repo) SolvedKeys(ctx context.Context, userIDs []string, platform string, keys []string) (map[string]map[string]bool, error) {
	if len(userIDs) == 0 || platform == "" || len(keys) == 0 {
		return map[string]map[string]bool{}, nil
	}
	ids, err := parseJudgeUserIDs(userIDs)
	if err != nil {
		return nil, err
	}
	return fetchSolvedKeys(ctx, r.queriesFor(ctx), ids, platform, keys)
}

// CountDistinctACInWindow returns each user's distinct AC count in [from, to).
func (r *Repo) CountDistinctACInWindow(ctx context.Context, userIDs []string, from, to time.Time) (map[string]int, error) {
	if len(userIDs) == 0 {
		return map[string]int{}, nil
	}
	ids, err := parseJudgeUserIDs(userIDs)
	if err != nil {
		return nil, err
	}
	return fetchCountDistinctAC(ctx, r.queriesFor(ctx), ids, from, to)
}

// taskJudgeQuerier is the generated-query subset this file needs. It exists so the
// mapping/error paths can be unit-tested without a database.
type taskJudgeQuerier interface {
	SolvedKeys(ctx context.Context, arg ojdatarepo.SolvedKeysParams) ([]ojdatarepo.SolvedKeysRow, error)
	CountDistinctACInWindow(ctx context.Context, arg ojdatarepo.CountDistinctACInWindowParams) ([]ojdatarepo.CountDistinctACInWindowRow, error)
}

// fetchSolvedKeys runs the batch query and groups rows by user.
func fetchSolvedKeys(ctx context.Context, q taskJudgeQuerier, ids []uuid.UUID, platform string, keys []string) (map[string]map[string]bool, error) {
	rows, err := q.SolvedKeys(ctx, ojdatarepo.SolvedKeysParams{
		UserIds: ids, Platform: platform, Keys: keys,
	})
	if err != nil {
		return nil, fmt.Errorf("ojdata: judge solved keys: %w", err)
	}
	return groupSolvedKeys(rows), nil
}

// fetchCountDistinctAC runs the batch aggregate and maps it per user.
func fetchCountDistinctAC(ctx context.Context, q taskJudgeQuerier, ids []uuid.UUID, from, to time.Time) (map[string]int, error) {
	rows, err := q.CountDistinctACInWindow(ctx, ojdatarepo.CountDistinctACInWindowParams{
		UserIds: ids, FromAt: from, ToAt: to,
	})
	if err != nil {
		return nil, fmt.Errorf("ojdata: judge count ac in window: %w", err)
	}
	return groupCountDistinctAC(rows), nil
}

// groupSolvedKeys builds user -> key set from the flat result rows.
func groupSolvedKeys(rows []ojdatarepo.SolvedKeysRow) map[string]map[string]bool {
	out := make(map[string]map[string]bool, len(rows))
	for _, row := range rows {
		userID := row.UserID.String()
		if out[userID] == nil {
			out[userID] = make(map[string]bool)
		}
		out[userID][row.ProblemKey] = true
	}
	return out
}

// groupCountDistinctAC converts the SQL bigint aggregate to the port's int map.
func groupCountDistinctAC(rows []ojdatarepo.CountDistinctACInWindowRow) map[string]int {
	out := make(map[string]int, len(rows))
	for _, row := range rows {
		out[row.UserID.String()] = int(row.AcCount)
	}
	return out
}

// parseJudgeUserIDs converts the port's string ids into uuid values, failing the
// whole batch on the first malformed id (never silently drops a user).
func parseJudgeUserIDs(raw []string) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, 0, len(raw))
	for _, value := range raw {
		id, err := uuid.Parse(value)
		if err != nil {
			return nil, fmt.Errorf("ojdata: judge user id %q: %w", value, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}
