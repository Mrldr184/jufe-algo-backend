package app

// TEAM account-deletion purger (《用户与登录》: the 8 domain purgers).
//
// IAM calls Purger inside its soft-delete transaction, so this code is DB-only,
// idempotent and never touches another domain's schema. Disbanding a team here
// follows the same shape as the Disband use case but without confirmName.

import (
	"context"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/tx"
)

// Purger removes one user's TEAM rows.
type Purger struct {
	teams        TeamRepo
	members      MemberRepo
	applications ApplicationRepo
	tx           tx.Runner
	clock        clock.Clock
}

// NewPurger wires the account-deletion purger.
func NewPurger(teams TeamRepo, members MemberRepo, applications ApplicationRepo, tx tx.Runner, clk clock.Clock) *Purger {
	if clk == nil {
		clk = clock.System{}
	}
	return &Purger{teams: teams, members: members, applications: applications, tx: tx, clock: clk}
}

// PurgeUser deletes the user's applications, dissolves every team they lead and
// removes their remaining membership. Calling it twice is a no-op.
func (p *Purger) PurgeUser(ctx context.Context, userID string) error {
	return p.tx.WithTx(ctx, func(txCtx context.Context) error {
		if _, err := p.applications.DeleteByUser(txCtx, userID); err != nil {
			return err
		}
		ledTeams, err := p.teams.ListByLeader(txCtx, userID)
		if err != nil {
			return err
		}
		for _, candidate := range ledTeams {
			if err := p.purgeLedTeam(txCtx, candidate.ID); err != nil {
				return err
			}
		}
		_, err = p.members.DeleteByUser(txCtx, userID)
		return err
	})
}

// DeleteUserData implements iam.app.Purger.
func (p *Purger) DeleteUserData(ctx context.Context, userID string) error {
	return p.PurgeUser(ctx, userID)
}

// purgeLedTeam locks the team, cancels pending applications, clears members and
// flips ACTIVE -> DISBANDED. Disbanded teams still get stray rows cleaned.
func (p *Purger) purgeLedTeam(ctx context.Context, teamID string) error {
	team, err := p.teams.Lock(ctx, teamID)
	if err != nil {
		return err
	}
	if _, err := p.applications.CancelByTeam(ctx, team.ID, p.clock.Now()); err != nil {
		return err
	}
	if _, err := p.members.DeleteByTeam(ctx, team.ID); err != nil {
		return err
	}
	if !team.IsActive() {
		return nil
	}
	_, err = p.teams.Disband(ctx, team.ID)
	return err
}

// iam.app.Purger assertion (compile-time contract for the IAM delete flow).
var _ iamapp.Purger = (*Purger)(nil)
