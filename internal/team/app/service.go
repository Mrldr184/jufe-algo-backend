package app

import (
	"context"
	"log/slog"
	"strings"

	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/team/internal/domain"
)

// Deps are the collaborators cmd/server (or tests) inject.
type Deps struct {
	Teams        TeamRepo
	Members      MemberRepo
	Applications ApplicationRepo
	Users        UserDirectory
	Tx           TxRunner
	Clock        clock.Clock
	IDs          IDGenerator
	Audit        audit.Writer
	Logger       *slog.Logger
}

// Service is the TEAM use-case surface (建队/申请/审批/成员/转让/解散/治理/红点).
type Service struct {
	teams        TeamRepo
	members      MemberRepo
	applications ApplicationRepo
	users        UserDirectory
	tx           TxRunner
	clock        clock.Clock
	ids          IDGenerator
	audit        audit.Writer
	logger       *slog.Logger
}

// NewService wires the TEAM use cases.
func NewService(deps Deps) *Service {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		teams: deps.Teams, members: deps.Members, applications: deps.Applications,
		users: deps.Users, tx: deps.Tx, clock: deps.Clock, ids: deps.IDs,
		audit: deps.Audit, logger: logger,
	}
}

// CreateTeam creates the team and its LEADER membership atomically (08 §2.12 #1).
func (s *Service) CreateTeam(ctx context.Context, actor Actor, in CreateTeamInput) (domain.Team, error) {
	if err := authz.Authorize(actor.Principal, authz.TeamCreateApply, authz.Attrs{}); err != nil {
		return domain.Team{}, err
	}
	name, err := domain.ValidateTeamName(in.Name)
	if err != nil {
		return domain.Team{}, err
	}
	intro, err := domain.ValidateIntro(in.Intro)
	if err != nil {
		return domain.Team{}, err
	}
	announcement, err := domain.ValidateAnnouncement(in.Announcement)
	if err != nil {
		return domain.Team{}, err
	}
	id, err := s.ids.NewID()
	if err != nil {
		return domain.Team{}, err
	}
	var out domain.Team
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		if _, found, err := s.members.GetByUser(txCtx, actor.Principal.UserID); err != nil {
			return err
		} else if found {
			return domain.AlreadyExists("已在团队中，一人只能加入一个团队。")
		}
		created, err := s.teams.Create(txCtx, domain.Team{
			ID: id, Name: name, Intro: intro, Announcement: announcement, LeaderID: actor.Principal.UserID,
		})
		if err != nil {
			return err
		}
		if err := s.members.Insert(txCtx, created.ID, actor.Principal.UserID, domain.MemberRoleLeader); err != nil {
			return err
		}
		out = created
		return nil
	})
	if err != nil {
		return domain.Team{}, err
	}
	return out, nil
}

// UpdateTeam renames/updates a team; the leader or an administrator may write.
func (s *Service) UpdateTeam(ctx context.Context, actor Actor, teamID string, in UpdateTeamInput) (domain.Team, error) {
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
		name := team.Name
		if in.Name != nil {
			if name, err = domain.ValidateTeamName(*in.Name); err != nil {
				return err
			}
		}
		intro := team.Intro
		if in.Intro != nil {
			if intro, err = domain.ValidateIntro(*in.Intro); err != nil {
				return err
			}
		}
		announcement := team.Announcement
		if in.Announcement != nil {
			if announcement, err = domain.ValidateAnnouncement(*in.Announcement); err != nil {
				return err
			}
		}
		out, err = s.teams.Update(txCtx, TeamUpdate{
			ID: team.ID, Name: name, Intro: intro, Announcement: announcement,
		})
		return err
	})
	if err != nil {
		return domain.Team{}, err
	}
	if actor.Principal.Role == authz.RoleAdmin {
		s.auditAdmin(ctx, actor, "admin.team.update", out.ID, map[string]string{"name": out.Name})
	}
	return out, nil
}

// ListTeams returns one keyset page. Empty status defaults to ACTIVE;
// status=DISBANDED is an explicit filter for the admin team page.
func (s *Service) ListTeams(ctx context.Context, in ListTeamsInput) (TeamPage, error) {
	status, err := domain.ValidateTeamStatusFilter(in.Status)
	if err != nil {
		return TeamPage{}, err
	}
	if status == "" {
		status = domain.TeamStatusActive
	}
	limit := in.Limit
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 {
		return TeamPage{}, domain.Unprocessable("每页数量必须在 1..100 之间。")
	}
	cursorAt, cursorID, err := decodeTeamCursor(strings.TrimSpace(in.Cursor))
	if err != nil {
		return TeamPage{}, err
	}
	items, err := s.teams.List(ctx, TeamFilter{
		Keyword: escapeLike(strings.TrimSpace(in.Keyword)), Status: status,
		CursorCreatedAt: cursorAt, CursorID: cursorID, Limit: limit,
	})
	if err != nil {
		return TeamPage{}, err
	}
	page := TeamPage{Items: items}
	if len(items) == limit {
		page.NextCursor = encodeTeamCursor(items[len(items)-1])
	}
	return page, nil
}

// GetTeam returns the team with member summaries and the leader projection.
func (s *Service) GetTeam(ctx context.Context, teamID string) (TeamDetail, error) {
	team, err := s.teams.Get(ctx, teamID)
	if err != nil {
		return TeamDetail{}, err
	}
	members, err := s.members.List(ctx, team.ID)
	if err != nil {
		return TeamDetail{}, err
	}
	users, err := s.loadUsers(ctx, members)
	if err != nil {
		return TeamDetail{}, err
	}
	detail := TeamDetail{Team: team, Members: make([]MemberView, 0, len(members))}
	for _, member := range members {
		user, ok := users[member.UserID]
		if !ok {
			user = UserSummary{ID: member.UserID}
		}
		detail.Members = append(detail.Members, MemberView{User: user, Role: member.Role, JoinedAt: member.JoinedAt})
		if member.Role == domain.MemberRoleLeader {
			leader := user
			detail.Leader = &leader
		}
	}
	return detail, nil
}

// loadUsers batches IAM summaries for member rows (no N+1).
func (s *Service) loadUsers(ctx context.Context, members []domain.Member) (map[string]UserSummary, error) {
	ids := make([]string, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.UserID)
	}
	return s.summariesFor(ctx, ids)
}

// summariesFor loads IAM projections by id (nil directory tolerated in tests).
func (s *Service) summariesFor(ctx context.Context, ids []string) (map[string]UserSummary, error) {
	users := make(map[string]UserSummary, len(ids))
	if s.users == nil || len(ids) == 0 {
		return users, nil
	}
	list, err := s.users.GetUsersByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, user := range list {
		users[user.ID] = user
	}
	return users, nil
}

// escapeLike keeps user keywords literal inside the SQL ILIKE pattern.
func escapeLike(keyword string) string {
	replacer := strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_")
	return replacer.Replace(keyword)
}
