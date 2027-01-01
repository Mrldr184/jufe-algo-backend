package app

// Contest aggregates: the OJD-owned read model behind GET /api/contests/{id}/matrix
// (《代码怎么组织》, 《数据从哪里来》).
//
// OJD owns the site side only: the contest row, the per-problem AC counts and the
// per-user AC counts. Display fields (username/name/class_name) are filled through
// the IAM/ORG app Readers instead of joining iam.users/org.memberships in SQL:
// the matrix is a request path, not an ADR-019 derived job. External problem lists
// and official ranks belong to OJI and never flow back into this package.

import (
	"context"

	iamapp "jufe-algo/internal/iam/app"
)

// ContestAggregateService implements ContestAggregateReader (OJD's read port).
type ContestAggregateService struct {
	contests ContestRepo
	users    iamapp.UserDirectory
	orgs     OrgReader
}

// NewContestAggregateService wires the read port. users/orgs are IAM/ORG Readers
// injected by the composition root (OJD never reads their schemas directly).
func NewContestAggregateService(contests ContestRepo, users iamapp.UserDirectory, orgs OrgReader) *ContestAggregateService {
	return &ContestAggregateService{contests: contests, users: users, orgs: orgs}
}

// GetContestAggregates returns one contest plus its site aggregates. Contest ids
// that do not exist (or are not UUIDs) surface as ErrContestNotFound (404);
// storage failures stay 500s.
func (s *ContestAggregateService) GetContestAggregates(ctx context.Context, contestID string) (ContestAggregates, error) {
	contest, err := s.contests.GetContest(ctx, contestID)
	if err != nil {
		return ContestAggregates{}, err
	}
	problems, err := s.contests.ContestMatrixProblems(ctx, contest.Platform, contest.ExternalContestID)
	if err != nil {
		return ContestAggregates{}, err
	}
	rows, err := s.contests.ContestMatrixRows(ctx, contest.Platform, contest.ExternalContestID)
	if err != nil {
		return ContestAggregates{}, err
	}
	aggregates := ContestAggregates{
		ContestID: contest.ID, Platform: contest.Platform,
		ExternalContestID: contest.ExternalContestID, Name: contest.Name,
		StartAt: contest.StartAt, EndAt: contest.EndAt,
		Problems: problems, Rows: rows,
	}
	if len(rows) == 0 {
		return aggregates, nil
	}
	userIDs := distinctUserIDs(rows)
	users, err := s.users.GetUsersByIDs(ctx, userIDs)
	if err != nil {
		return ContestAggregates{}, err
	}
	orgs, err := s.orgs.GetUserOrgs(ctx, userIDs)
	if err != nil {
		return ContestAggregates{}, err
	}
	aggregates.Rows = enrichMatrixRows(rows, users, orgs)
	return aggregates, nil
}

// distinctUserIDs collects the row user ids once (rows are already one per user).
func distinctUserIDs(rows []MatrixRow) []string {
	seen := make(map[string]struct{}, len(rows))
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.UserID == "" {
			continue
		}
		if _, ok := seen[row.UserID]; ok {
			continue
		}
		seen[row.UserID] = struct{}{}
		ids = append(ids, row.UserID)
	}
	return ids
}

// enrichMatrixRows joins the SQL aggregates with the IAM/ORG projections while
// keeping the SQL order (ac_count DESC, user_id ASC) that defines the site rank.
//
// A user missing from the IAM Reader is a soft-deleted account: the IAM Reader
// filters deleted_at, so that row disappears from the matrix instead of leaking a
// stale username (the old SQL JOIN did not filter these).
func enrichMatrixRows(rows []MatrixRow, users []UserSummary, orgs map[string]UserOrg) []MatrixRow {
	byID := make(map[string]UserSummary, len(users))
	for _, user := range users {
		byID[user.ID] = user
	}
	out := make([]MatrixRow, 0, len(rows))
	for _, row := range rows {
		user, ok := byID[row.UserID]
		if !ok {
			continue
		}
		enriched := row
		enriched.Username = user.Username
		enriched.Name = user.Name
		if org, ok := orgs[row.UserID]; ok && org.AdminClass != nil {
			className := org.AdminClass.Name
			enriched.ClassName = &className
		}
		out = append(out, enriched)
	}
	return out
}
