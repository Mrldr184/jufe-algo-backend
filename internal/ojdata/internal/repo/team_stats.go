package repo

// TeamLookup implementation: one-row team read through the ADR-019 whitelist.
//
// LEDGER (W4 must reclaim): ADR-019's whitelist permits OJD reporting to read
// iam/org/team/ojdata only for read-model jobs; TEAM is NOT among the domains
// whose app Reader OJD may skip in normal request paths. This direct read is a
// temporary bridge until internal/team/app exposes TeamBrief/ListTeamMembers;
// when TEAM lands (W4), replace this method with the TEAM app Reader and delete
// this file's raw SQL.

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/tx"
)

var _ app.TeamLookup = (*Repo)(nil)

// TeamBrief loads id/name/status for one team.
func (r *Repo) TeamBrief(ctx context.Context, teamID string) (app.TeamBrief, bool, error) {
	uid, err := uuid.Parse(teamID)
	if err != nil {
		return app.TeamBrief{}, false, fmt.Errorf("ojdata: team id %q: %w", teamID, err)
	}
	const query = `SELECT id, name, status FROM team.teams WHERE id = $1`
	var brief app.TeamBrief
	var id uuid.UUID
	queryRow := r.pool.QueryRow
	if ambient, ok := tx.FromContext(ctx); ok {
		queryRow = ambient.QueryRow
	}
	err = queryRow(ctx, query, uid).Scan(&id, &brief.Name, &brief.Status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return app.TeamBrief{}, false, nil
		}
		return app.TeamBrief{}, false, fmt.Errorf("ojdata: load team brief: %w", err)
	}
	brief.ID = id.String()
	return brief, true, nil
}
