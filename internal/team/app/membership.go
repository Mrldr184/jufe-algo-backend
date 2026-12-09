package app

import (
	"context"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/team/internal/domain"
)

// KickMember removes one non-leader member (leader/admin only).
func (s *Service) KickMember(ctx context.Context, actor Actor, teamID, userID string) error {
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		team, err := s.teams.Lock(txCtx, teamID)
		if err != nil {
			return err
		}
		if err := authz.Authorize(actor.Principal, authz.TeamReview, authz.Attrs{LeaderID: team.LeaderID}); err != nil {
			return err
		}
		if err := domain.CheckTeamActive(team); err != nil {
			return err
		}
		target, found, err := s.members.Get(txCtx, team.ID, userID)
		if err != nil {
			return err
		}
		if !found {
			return domain.NotFound("成员不存在。")
		}
		if err := domain.CheckKickable(target); err != nil {
			return err
		}
		removed, err := s.members.Delete(txCtx, team.ID, target.UserID)
		if err != nil {
			return err
		}
		if !removed {
			return domain.NotFound("成员不存在。")
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Both the leader and the administrator path change another user's state, so
	// both must leave a row. Administrator rows keep admin.team.* (W5-07 ruling).
	action := "team.member.remove"
	if actor.Principal.Role == authz.RoleAdmin {
		action = "admin.team.member.remove"
	}
	s.auditWrite(ctx, actor, action, "team", teamID, map[string]any{"teamId": teamID, "userId": userID})
	return nil
}

// Leave removes the caller from the addressed team; a leader must transfer
// first (08 §2.12 #3).
func (s *Service) Leave(ctx context.Context, actor Actor, teamID string) error {
	member, found, err := s.members.GetByUser(ctx, actor.Principal.UserID)
	if err != nil {
		return err
	}
	if !found || member.TeamID != teamID {
		return domain.NotFound("当前不在该团队。")
	}
	return s.tx.WithTx(ctx, func(txCtx context.Context) error {
		if _, err := s.teams.Lock(txCtx, member.TeamID); err != nil {
			return err
		}
		current, found, err := s.members.Get(txCtx, member.TeamID, actor.Principal.UserID)
		if err != nil {
			return err
		}
		if !found {
			return domain.NotFound("当前不在任何团队。")
		}
		if err := domain.CheckLeaderCanLeave(current); err != nil {
			return err
		}
		_, err = s.members.Delete(txCtx, current.TeamID, current.UserID)
		return err
	})
}

// TransferOwnership repoints teams.leader_id and both member roles atomically.
func (s *Service) TransferOwnership(ctx context.Context, actor Actor, teamID, targetUserID string) (domain.Team, error) {
	var out domain.Team
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		team, err := s.teams.Lock(txCtx, teamID)
		if err != nil {
			return err
		}
		if err := authz.Authorize(actor.Principal, authz.TeamReview, authz.Attrs{LeaderID: team.LeaderID}); err != nil {
			return err
		}
		if err := domain.CheckTeamActive(team); err != nil {
			return err
		}
		target, found, err := s.members.Get(txCtx, team.ID, targetUserID)
		if err != nil {
			return err
		}
		if !found {
			if exists, existsErr := s.userExists(txCtx, targetUserID); existsErr != nil {
				return existsErr
			} else if s.users != nil && !exists {
				return domain.NotFound("目标用户不存在。")
			}
			return domain.Unprocessable("转让目标必须是本队成员。")
		}
		if err := domain.CheckTransferTarget(actor.Principal.UserID, target); err != nil {
			return err
		}
		if err := domain.CheckAlreadyLeader(target); err != nil {
			return err
		}
		if team.LeaderID != target.UserID {
			if err := s.members.SetRole(txCtx, team.ID, team.LeaderID, domain.MemberRoleMember); err != nil {
				return err
			}
		}
		if err := s.members.SetRole(txCtx, team.ID, target.UserID, domain.MemberRoleLeader); err != nil {
			return err
		}
		out, err = s.teams.UpdateLeader(txCtx, team.ID, target.UserID)
		return err
	})
	if err != nil {
		return domain.Team{}, err
	}
	action := "team.owner.transfer"
	if actor.Principal.Role == authz.RoleAdmin {
		action = "admin.team.owner.transfer"
	}
	s.auditWrite(ctx, actor, action, "team", out.ID, map[string]any{"teamId": out.ID, "leaderId": targetUserID})
	return out, nil
}

// Disband deletes members, cancels pending applications and flips the status
// in one transaction after the confirmName check (08 §2.12 #3).
func (s *Service) Disband(ctx context.Context, actor Actor, teamID, confirmName string) (domain.Team, error) {
	var out domain.Team
	var memberCount int64
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		team, err := s.teams.Lock(txCtx, teamID)
		if err != nil {
			return err
		}
		if err := authz.Authorize(actor.Principal, authz.TeamReview, authz.Attrs{LeaderID: team.LeaderID}); err != nil {
			return err
		}
		if err := domain.CheckTeamActive(team); err != nil {
			return err
		}
		if err := domain.CheckDisbandConfirm(team.Name, confirmName); err != nil {
			return err
		}
		if _, err := s.applications.CancelByTeam(txCtx, team.ID, s.clock.Now()); err != nil {
			return err
		}
		if memberCount, err = s.members.DeleteByTeam(txCtx, team.ID); err != nil {
			return err
		}
		out, err = s.teams.Disband(txCtx, team.ID)
		return err
	})
	if err != nil {
		return domain.Team{}, err
	}
	action := "team.disband"
	if actor.Principal.Role == authz.RoleAdmin {
		action = "admin.team.disband"
	}
	s.auditWrite(ctx, actor, action, "team", teamID,
		map[string]any{"teamId": teamID, "memberCount": memberCount})
	return out, nil
}

// userExists reports whether IAM knows the id (nil directory means "unknown").
func (s *Service) userExists(ctx context.Context, userID string) (bool, error) {
	if s.users == nil {
		return true, nil
	}
	users, err := s.summariesFor(ctx, []string{userID})
	if err != nil {
		return false, err
	}
	_, ok := users[userID]
	return ok, nil
}
