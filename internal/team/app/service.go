package app

import (
	"context"
	"log/slog"
	"strings"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/tx"
	"jufe-algo/internal/team/internal/domain"
)

// Deps are the collaborators cmd/server (or tests) inject.
type Deps struct {
	Teams        TeamRepo
	Members      MemberRepo
	Applications ApplicationRepo
	Users        iamapp.UserDirectory
	Tx           tx.Runner
	Clock        clock.Clock
	IDs          ids.Source
	Audit        audit.Writer
	Logger       *slog.Logger
}

// Service is the TEAM use-case surface (建队/申请/审批/成员/转让/解散/治理/红点).
type Service struct {
	teams        TeamRepo
	members      MemberRepo
	applications ApplicationRepo
	users        iamapp.UserDirectory
	reader       *Reader
	tx           tx.Runner
	clock        clock.Clock
	ids          ids.Source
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
		users: deps.Users, reader: NewReader(deps.Teams, deps.Members),
		tx: deps.Tx, clock: deps.Clock, ids: deps.IDs,
		audit: deps.Audit, logger: logger,
	}
}

// CreateTeam creates the team and its LEADER membership atomically (《团队》 #1).
func (s *Service) CreateTeam(ctx context.Context, actor authz.Principal, in CreateTeamInput) (domain.Team, error) {
	if err := authz.Authorize(actor, authz.TeamCreateApply, authz.Attrs{}); err != nil {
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
	idUUID, err := s.ids.New()
	if err != nil {
		return domain.Team{}, err
	}
	id := idUUID.String()
	var out domain.Team
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		if _, found, err := s.members.GetByUser(txCtx, actor.UserID); err != nil {
			return err
		} else if found {
			return domain.AlreadyExists("已在团队中，一人只能加入一个团队。")
		}
		created, err := s.teams.Create(txCtx, domain.Team{
			ID: id, Name: name, Intro: intro, Announcement: announcement, LeaderID: actor.UserID,
		})
		if err != nil {
			return err
		}
		if err := s.members.Insert(txCtx, created.ID, actor.UserID, domain.MemberRoleLeader); err != nil {
			return err
		}
		out = created
		return nil
	})
	if err != nil {
		return domain.Team{}, err
	}
	// Creating a team is the first management write of the team lifecycle; the
	// audit row records the id only (the name is mutable and already returned by
	// the API). Best effort after commit, per ADR-009.
	s.auditWrite(ctx, actor, "team.create", "team", out.ID, map[string]any{"teamId": out.ID})
	return out, nil
}

// UpdateTeam renames/updates a team; the leader or an administrator may write.
func (s *Service) UpdateTeam(ctx context.Context, actor authz.Principal, teamID string, in UpdateTeamInput) (domain.Team, error) {
	var out domain.Team
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		team, err := s.teams.Lock(txCtx, teamID)
		if err != nil {
			return err
		}
		if err := authz.Authorize(actor, authz.TeamReview, authz.Attrs{LeaderID: team.LeaderID}); err != nil {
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
	// Field-name list only: intro/announcement are user text and must never enter
	// the audit detail (audit matrix §4.7). The administrator path keeps its
	// historical admin.team.* action name (front-end filter compatibility).
	fields := make([]string, 0, 3)
	if in.Name != nil {
		fields = append(fields, "name")
	}
	if in.Intro != nil {
		fields = append(fields, "intro")
	}
	if in.Announcement != nil {
		fields = append(fields, "announcement")
	}
	action := "team.update"
	if actor.Role == authz.RoleAdmin {
		action = "admin.team.update"
	}
	s.auditWrite(ctx, actor, action, "team", out.ID, map[string]any{"teamId": out.ID, "fields": fields})
	return out, nil
}

// GetUserTeam returns the target user's current team with their role and join
// time (《团队》). Any signed-in caller may read it; the target must be an
// existing, non-deleted user — IAM's directory already hides soft-deleted rows,
// so an empty answer is the 404 signal.
func (s *Service) GetUserTeam(ctx context.Context, targetUserID string) (UserTeamView, bool, error) {
	if s.users != nil {
		users, err := s.users.GetUsersByIDs(ctx, []string{targetUserID})
		if err != nil {
			return UserTeamView{}, false, err
		}
		if len(users) == 0 {
			return UserTeamView{}, false, domain.NotFound("用户不存在。")
		}
	}
	return s.reader.GetUserTeam(ctx, targetUserID)
}

// ListTeams returns one keyset page. Empty status defaults to ACTIVE;
// status=DISBANDED is an explicit filter for the admin team page.
func (s *Service) ListTeams(ctx context.Context, actor authz.Principal, in ListTeamsInput) (TeamPage, error) {
	status, err := domain.ValidateTeamStatusFilter(in.Status)
	if err != nil {
		return TeamPage{}, err
	}
	if status == "" {
		status = domain.TeamStatusActive
	}
	limit, err := pageLimit(in.Limit)
	if err != nil {
		return TeamPage{}, err
	}
	keyword := strings.TrimSpace(in.Keyword)
	if len([]rune(keyword)) > domain.MaxTeamNameLength {
		return TeamPage{}, domain.InvalidArgument("keyword 长度不能超过 %d 个字符。", domain.MaxTeamNameLength)
	}
	cursorAt, cursorID, err := decodeCursor(strings.TrimSpace(in.Cursor))
	if err != nil {
		return TeamPage{}, err
	}
	items, err := s.teams.List(ctx, TeamFilter{
		Keyword: escapeLike(keyword), Status: status,
		CursorCreatedAt: cursorAt, CursorID: cursorID, Limit: limit + 1,
	})
	if err != nil {
		return TeamPage{}, err
	}
	page := TeamPage{}
	if len(items) > limit {
		page.HasMore = true
		items = items[:limit]
	}
	views, err := s.teamViews(ctx, items, actor.UserID)
	if err != nil {
		return TeamPage{}, err
	}
	page.Items = views
	if page.HasMore && len(items) > 0 {
		page.NextCursor = encodeCursor(items[len(items)-1].CreatedAt, items[len(items)-1].ID)
	}
	return page, nil
}

// GetTeam returns the team with members, leader projection and my_role.
func (s *Service) GetTeam(ctx context.Context, actor authz.Principal, teamID string) (TeamDetail, error) {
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
	leader, err := s.leaderSummary(ctx, users, team.LeaderID)
	if err != nil {
		return TeamDetail{}, err
	}
	detail := TeamDetail{
		Team: team, Leader: leader, MemberCount: len(members),
		Members: make([]MemberView, 0, len(members)),
	}
	for _, member := range members {
		user := users[member.UserID]
		if user.ID == "" {
			user = UserSummary{ID: member.UserID}
		}
		detail.Members = append(detail.Members, MemberView{User: user, Role: member.Role, JoinedAt: member.JoinedAt})
		if member.UserID == actor.UserID {
			detail.MyRole = member.Role
		}
	}
	return detail, nil
}

// teamViews enriches a page of teams with counts, leader names and my_role.
func (s *Service) teamViews(ctx context.Context, teams []domain.Team, viewerID string) ([]TeamView, error) {
	if len(teams) == 0 {
		return []TeamView{}, nil
	}
	teamIDs := make([]string, 0, len(teams))
	leaderIDs := make([]string, 0, len(teams))
	for _, team := range teams {
		teamIDs = append(teamIDs, team.ID)
		leaderIDs = append(leaderIDs, team.LeaderID)
	}
	counts, err := s.members.CountByTeams(ctx, teamIDs)
	if err != nil {
		return nil, err
	}
	leaders, err := s.summariesFor(ctx, leaderIDs)
	if err != nil {
		return nil, err
	}
	viewer, inTeam, err := s.members.GetByUser(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	views := make([]TeamView, 0, len(teams))
	for _, team := range teams {
		leader := leaders[team.LeaderID]
		if leader.ID == "" {
			leader = UserSummary{ID: team.LeaderID}
		}
		view := TeamView{Team: team, Leader: leader, MemberCount: counts[team.ID]}
		if inTeam && viewer.TeamID == team.ID {
			view.MyRole = viewer.Role
		}
		views = append(views, view)
	}
	return views, nil
}

// leaderSummary resolves the leader projection even after the member rows were
// deleted by Disband (the contract requires leader on disbanded teams too).
func (s *Service) leaderSummary(ctx context.Context, users map[string]UserSummary, leaderID string) (UserSummary, error) {
	if leader, ok := users[leaderID]; ok {
		return leader, nil
	}
	leaders, err := s.summariesFor(ctx, []string{leaderID})
	if err != nil {
		return UserSummary{}, err
	}
	if leader, ok := leaders[leaderID]; ok {
		return leader, nil
	}
	return UserSummary{ID: leaderID}, nil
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

// pageLimit clamps the contract limit (1..100, default 20).
func pageLimit(raw int) (int, error) {
	if raw == 0 {
		return 20, nil
	}
	if raw < 1 || raw > 100 {
		return 0, domain.InvalidArgument("limit 必须在 1..100 之间。")
	}
	return raw, nil
}

// escapeLike keeps user keywords literal inside the SQL ILIKE pattern.
func escapeLike(keyword string) string {
	replacer := strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_")
	return replacer.Replace(keyword)
}
