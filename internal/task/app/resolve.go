package app

import (
	"context"
	"strings"

	"jufe-algo/internal/task/internal/domain"

	iamapp "jufe-algo/internal/iam/app"
)

// resolver resolves assignment targets to their CURRENT members (《任务》 #3).
//
// The memo maps live for one request only: they are not a cache (no TTL, no
// cross-request state) but they keep a list page from re-resolving the same
// class/team target per row.
type resolver struct {
	classes ClassDirectory
	teams   TeamDirectory
	users   iamapp.UserDirectory

	classBriefs  map[string]ClassBrief
	classMembers map[string][]string
	teamBriefs   map[string]TeamBrief
	teamMembers  map[string][]string
	userCache    map[string]User
}

// resolvedScope is one task's (or one request's) resolved membership.
type resolvedScope struct {
	Targets         []domain.Target
	Members         []domain.Member
	MembersByTarget map[string][]string
}

func newResolver(classes ClassDirectory, teams TeamDirectory, users iamapp.UserDirectory) *resolver {
	return &resolver{
		classes: classes, teams: teams, users: users,
		classBriefs:  make(map[string]ClassBrief),
		classMembers: make(map[string][]string),
		teamBriefs:   make(map[string]TeamBrief),
		teamMembers:  make(map[string][]string),
		userCache:    make(map[string]User),
	}
}

// resolve loads target display names and their active members.
func (r *resolver) resolve(ctx context.Context, targets []domain.Target) (resolvedScope, error) {
	unique := uniqueTargets(targets)
	memberIDs, names, allIDs, err := r.targetMembers(ctx, unique)
	if err != nil {
		return resolvedScope{}, err
	}
	users, err := r.usersByIDs(ctx, allIDs)
	if err != nil {
		return resolvedScope{}, err
	}
	return assemble(unique, memberIDs, names, users), nil
}

// uniqueTargets de-duplicates by (type,id) keeping the first appearance order.
func uniqueTargets(targets []domain.Target) []domain.Target {
	unique := make([]domain.Target, 0, len(targets))
	seen := make(map[string]bool, len(targets))
	for _, target := range targets {
		key := targetKey(target.Type, target.TargetID)
		if seen[key] {
			continue
		}
		seen[key] = true
		unique = append(unique, target)
	}
	return unique
}

// targetMembers resolves each unique target to its member ids and display name.
func (r *resolver) targetMembers(ctx context.Context, unique []domain.Target) (map[string][]string, map[string]string, []string, error) {
	memberIDs := make(map[string][]string, len(unique))
	names := make(map[string]string, len(unique))
	allIDs := make([]string, 0, len(unique))
	for _, target := range unique {
		ids, name, err := r.resolveTarget(ctx, target)
		if err != nil {
			return nil, nil, nil, err
		}
		key := targetKey(target.Type, target.TargetID)
		memberIDs[key] = ids
		names[key] = name
		allIDs = append(allIDs, ids...)
	}
	return memberIDs, names, allIDs, nil
}

// assemble filters to ACTIVE users and attributes members to their target.
func assemble(unique []domain.Target, memberIDs map[string][]string, names map[string]string, users map[string]User) resolvedScope {
	scope := resolvedScope{
		Targets:         make([]domain.Target, 0, len(unique)),
		MembersByTarget: make(map[string][]string, len(unique)),
	}
	members := make(map[string]*domain.Member, len(users))
	for _, target := range unique {
		key := targetKey(target.Type, target.TargetID)
		if target.Type == domain.TargetTypeUser {
			if user, ok := users[target.TargetID]; ok {
				names[key] = user.Name
			}
		}
		active := make([]string, 0, len(memberIDs[key]))
		for _, userID := range memberIDs[key] {
			user, ok := users[userID]
			if !ok || user.Status != "ACTIVE" {
				continue
			}
			active = append(active, userID)
			member := members[userID]
			if member == nil {
				member = &domain.Member{
					UserID: userID, Username: user.Username, Name: user.Name, Role: user.Role,
				}
				members[userID] = member
			}
			attribute(member, target, names[key])
		}
		scope.MembersByTarget[key] = active
		scope.Targets = append(scope.Targets, domain.Target{
			ID: target.ID, TaskID: target.TaskID, Type: target.Type,
			TargetID: target.TargetID, TargetName: names[key],
		})
	}
	for _, member := range members {
		scope.Members = append(scope.Members, *member)
	}
	sortMembers(scope.Members)
	return scope
}

// attribute records which class/team brought the member in (display + snapshot).
func attribute(member *domain.Member, target domain.Target, targetName string) {
	switch target.Type {
	case domain.TargetTypeClass:
		if member.ClassID == "" {
			member.ClassID = target.TargetID
			member.ClassName = targetName
		}
	case domain.TargetTypeTeam:
		if member.TeamID == "" {
			member.TeamID = target.TargetID
			member.TeamName = targetName
		}
	}
}

// resolveTarget returns one target's current member ids plus its display name.
func (r *resolver) resolveTarget(ctx context.Context, target domain.Target) ([]string, string, error) {
	switch target.Type {
	case domain.TargetTypeClass:
		brief, ok, err := r.classBrief(ctx, target.TargetID)
		if err != nil || !ok {
			return nil, "", err
		}
		ids, err := r.classMemberIDs(ctx, brief)
		return ids, brief.Name, err
	case domain.TargetTypeTeam:
		brief, ok, err := r.teamBrief(ctx, target.TargetID)
		if err != nil || !ok {
			return nil, "", err
		}
		ids, err := r.teamMemberIDs(ctx, target.TargetID)
		return ids, brief.Name, err
	case domain.TargetTypeUser:
		return []string{target.TargetID}, "", nil
	default:
		return nil, "", domain.Unprocessable("布置对象类型仅支持 CLASS/TEAM/USER")
	}
}

func (r *resolver) classBrief(ctx context.Context, classID string) (ClassBrief, bool, error) {
	if brief, ok := r.classBriefs[classID]; ok {
		return brief, true, nil
	}
	brief, ok, err := r.classes.GetClassBrief(ctx, classID)
	if err != nil || !ok {
		return ClassBrief{}, ok, err
	}
	r.classBriefs[classID] = brief
	return brief, true, nil
}

func (r *resolver) classMemberIDs(ctx context.Context, brief ClassBrief) ([]string, error) {
	if ids, ok := r.classMembers[brief.ID]; ok {
		return ids, nil
	}
	ids, err := r.classes.ListClassMembers(ctx, brief.ID, brief.Type)
	if err != nil {
		return nil, err
	}
	r.classMembers[brief.ID] = ids
	return ids, nil
}

func (r *resolver) teamBrief(ctx context.Context, teamID string) (TeamBrief, bool, error) {
	if brief, ok := r.teamBriefs[teamID]; ok {
		return brief, true, nil
	}
	brief, ok, err := r.teams.TeamBrief(ctx, teamID)
	if err != nil || !ok {
		return TeamBrief{}, ok, err
	}
	r.teamBriefs[teamID] = brief
	return brief, true, nil
}

func (r *resolver) teamMemberIDs(ctx context.Context, teamID string) ([]string, error) {
	if ids, ok := r.teamMembers[teamID]; ok {
		return ids, nil
	}
	ids, err := r.teams.ListTeamMembers(ctx, teamID)
	if err != nil {
		return nil, err
	}
	r.teamMembers[teamID] = ids
	return ids, nil
}

// usersByIDs loads public user projections, reusing already fetched ids.
func (r *resolver) usersByIDs(ctx context.Context, userIDs []string) (map[string]User, error) {
	result := make(map[string]User, len(userIDs))
	missing := make([]string, 0, len(userIDs))
	seen := make(map[string]bool, len(userIDs))
	for _, userID := range userIDs {
		if seen[userID] {
			continue
		}
		seen[userID] = true
		if user, ok := r.userCache[userID]; ok {
			result[userID] = user
			continue
		}
		missing = append(missing, userID)
	}
	if len(missing) == 0 {
		return result, nil
	}
	users, err := r.users.GetUsersByIDs(ctx, missing)
	if err != nil {
		return nil, err
	}
	for _, user := range users {
		r.userCache[user.ID] = user
		result[user.ID] = user
	}
	return result, nil
}

func targetKey(targetType, targetID string) string {
	return strings.ToUpper(strings.TrimSpace(targetType)) + ":" + targetID
}

// memberByID returns one member or false.
func memberByID(members []domain.Member, userID string) (domain.Member, bool) {
	for _, member := range members {
		if member.UserID == userID {
			return member, true
		}
	}
	return domain.Member{UserID: userID}, false
}

func hasMember(members []domain.Member, userID string) bool {
	_, ok := memberByID(members, userID)
	return ok
}
