package main

// Cross-domain adapters owned by the composition root.
//
// Port types are domain-local by design (《代码怎么组织》: a domain never imports another
// domain's types), so cmd/server owns every mapping. TASK and OJD need DIFFERENT team
// projections from the same TEAM reader — TASK wants LeaderID for the create_team
// SelfOrLeader decision, OJD only the header — and Go cannot give one method name two
// return types, hence two small adapters instead of one leaky shared type.

import (
	"context"
	"fmt"

	iamapp "jufe-algo/internal/iam/app"
	ojdataapp "jufe-algo/internal/ojdata/app"
	ojiapp "jufe-algo/internal/oji/app"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/session"
	taskapp "jufe-algo/internal/task/app"
	teamapp "jufe-algo/internal/team/app"
)

// --- principals ------------------------------------------------------------

// sessionUser is the authenticated caller resolved once from the session + IAM reader.
type sessionUser struct {
	ID       string
	Name     string
	Username string
	Role     authz.Role
}

// resolveSessionUser loads the caller for every principal adapter below so OJD, TASK
// and TEAM cannot drift in how they read the session. A missing IAM row keeps the
// STUDENT fallback (never elevates); a reader error is propagated, not swallowed.
func resolveSessionUser(ctx context.Context, sessions *session.Manager, reader *iamapp.Reader) (sessionUser, error) {
	userID := sessions.UserID(ctx)
	if userID == "" {
		return sessionUser{}, problem.ErrUnauthenticated("请先登录。")
	}
	user := sessionUser{ID: userID, Role: authz.RoleStudent}
	users, err := reader.GetUsersByIDs(ctx, []string{userID})
	if err != nil {
		return sessionUser{}, err
	}
	if len(users) > 0 {
		user.Name = users[0].Name
		user.Username = users[0].Username
		user.Role = authz.Role(users[0].Role)
	}
	return user, nil
}

// ojdataPrincipalResolver maps the session user onto an OJD principal (role from the
// IAM reader; OJD never reads iam.users directly, ADR-019).
func ojdataPrincipalResolver(sessions *session.Manager, reader *iamapp.Reader) func(context.Context) (ojdataapp.Principal, error) {
	return func(ctx context.Context) (ojdataapp.Principal, error) {
		user, err := resolveSessionUser(ctx, sessions, reader)
		if err != nil {
			return ojdataapp.Principal{}, err
		}
		return ojdataapp.Principal{UserID: user.ID, Role: string(user.Role)}, nil
	}
}

// taskPrincipalResolver maps the session user onto TASK's actor. TASK's audit rows
// carry a display-name snapshot and the request id, so both are filled here.
func taskPrincipalResolver(sessions *session.Manager, reader *iamapp.Reader) func(context.Context) (taskapp.Actor, error) {
	return func(ctx context.Context) (taskapp.Actor, error) {
		user, err := resolveSessionUser(ctx, sessions, reader)
		if err != nil {
			return taskapp.Actor{}, err
		}
		name := user.Name
		if name == "" {
			name = user.Username
		}
		return taskapp.Actor{
			ID: user.ID, Name: name, Role: user.Role, RequestID: problem.TraceID(ctx),
		}, nil
	}
}

// teamPrincipalResolver maps the session user onto TEAM's authz principal. TEAM's
// handler loads the audit display name itself (best-effort), so only id + role here.
func teamPrincipalResolver(sessions *session.Manager, reader *iamapp.Reader) func(context.Context) (authz.Principal, error) {
	return func(ctx context.Context) (authz.Principal, error) {
		user, err := resolveSessionUser(ctx, sessions, reader)
		if err != nil {
			return authz.Principal{}, err
		}
		return authz.Principal{UserID: user.ID, Role: user.Role}, nil
	}
}

// --- ORG -> OJD class reader -----------------------------------------------

// orgClassMembers adapts ORG's app Reader to OJD's ClassMemberSource.
//
// OJD's port wants (brief, ok, error): a missing class is ok=false (the handler then
// renders 404) while a real failure stays an error. Without this adapter the
// composition root passed a nil interface and GET /api/classes/{id}/statistics
// panicked at request time (W3 gap, fixed in W4 wiring).
type orgClassMembers struct{ reader *orgapp.Reader }

// ClassBrief loads one class; ORG's NotFound becomes ok=false.
func (a orgClassMembers) ClassBrief(ctx context.Context, classID string) (ojdataapp.ClassBrief, bool, error) {
	brief, err := a.reader.GetClassBrief(ctx, classID)
	if err != nil {
		if orgNotFound(err) {
			return ojdataapp.ClassBrief{}, false, nil
		}
		return ojdataapp.ClassBrief{}, false, err
	}
	return ojdataapp.ClassBrief{ID: brief.ID, Name: brief.Name, Type: brief.Type, Status: brief.Status}, true, nil
}

// ListClassMembers returns the class member user ids (the class type picks the column).
func (a orgClassMembers) ListClassMembers(ctx context.Context, classID, classType string) ([]string, error) {
	return a.reader.ListClassMembers(ctx, classID, classType)
}

// orgNotFound reports whether ORG's error projects to the NOT_FOUND problem code.
func orgNotFound(err error) bool {
	boundary := problem.AsError(orgapp.AsProblem(err))
	return boundary != nil && boundary.Code == problem.NotFound
}

// --- TEAM readers ----------------------------------------------------------

// taskTeamDirectory adapts TEAM's cross-domain Reader to TASK's TeamDirectory port.
type taskTeamDirectory struct{ reader *teamapp.Reader }

// TeamBrief maps TEAM's projection onto TASK's (missing team -> ok=false -> 404).
func (d taskTeamDirectory) TeamBrief(ctx context.Context, teamID string) (taskapp.TeamBrief, bool, error) {
	brief, ok, err := d.reader.TeamBrief(ctx, teamID)
	if err != nil || !ok {
		return taskapp.TeamBrief{}, ok, err
	}
	return taskapp.TeamBrief{
		ID: brief.ID, Name: brief.Name, Status: brief.Status, LeaderID: brief.LeaderID,
	}, true, nil
}

// ListTeamMembers returns the team member ids (TASK's team-target resolution).
func (d taskTeamDirectory) ListTeamMembers(ctx context.Context, teamID string) ([]string, error) {
	return d.reader.ListTeamMembers(ctx, teamID)
}

// ojdTeamLookup adapts TEAM's Reader to OJD's team-statistics port.
//
// Only the header is read here; per-member AC still comes from the ranking read model,
// so the statistics口径 does not change with this swap.
type ojdTeamLookup struct{ reader *teamapp.Reader }

// TeamBrief loads the team header (missing team -> ok=false, which stats map to 404).
func (l ojdTeamLookup) TeamBrief(ctx context.Context, teamID string) (ojdataapp.TeamBrief, bool, error) {
	brief, ok, err := l.reader.TeamBrief(ctx, teamID)
	if err != nil || !ok {
		return ojdataapp.TeamBrief{}, ok, err
	}
	return ojdataapp.TeamBrief{ID: brief.ID, Name: brief.Name, Status: brief.Status}, true, nil
}

// --- IAM account-deletion purgers ------------------------------------------

// purgerHolders is the deferred Purger set IAM captures at construction. newDomains
// fills each holder as the owning domain is built (see deferredPurger).
type purgerHolders struct {
	org  *deferredPurger
	team *deferredPurger
	oji  *deferredPurger
	ojd  *deferredPurger
	task *deferredPurger
}

// deferredPurger breaks the IAM <-> TEAM/TASK/OJD construction cycle.
//
// IAM is built first (TEAM and TASK read IAM's user directory), but IAM's account
// deletion must purge TEAM/TASK rows in the same transaction (《用户与登录》). The holder
// stays empty only during construction: newDomains binds it before the HTTP server
// starts, so no request observes the nil window (same technique as the ORG claim
// registrar).
type deferredPurger struct {
	domain string
	inner  iamapp.Purger
}

// bind attaches the real purger once its domain exists.
func (p *deferredPurger) bind(purger iamapp.Purger) { p.inner = purger }

// DeleteUserData delegates to the bound purger; an unwired holder is a programming
// error and must fail the deletion transaction instead of silently skipping rows.
func (p *deferredPurger) DeleteUserData(ctx context.Context, userID string) error {
	if p.inner == nil {
		return fmt.Errorf("%s: purger is not wired", p.domain)
	}
	return p.inner.DeleteUserData(ctx, userID)
}

// Compile-time contract locks: a port change in any domain breaks the build here
// instead of at runtime in whichever request path forgets to adapt.
var (
	_ ojdataapp.ClassMemberSource = orgClassMembers{}
	_ taskapp.TeamDirectory       = taskTeamDirectory{}
	_ taskapp.StudentIDDirectory  = (*iamapp.Reader)(nil)
	_ ojdataapp.TeamLookup        = ojdTeamLookup{}
	_ iamapp.Purger               = (*deferredPurger)(nil)
	_ iamapp.Purger               = (*orgapp.Purger)(nil)
	_ iamapp.Purger               = (*teamapp.Purger)(nil)
	_ iamapp.Purger               = (*ojiapp.UserPurger)(nil)
	_ iamapp.Purger               = (*taskapp.Purger)(nil)
	_ iamapp.Purger               = (ojdataapp.UserDataPurger)(nil)
)
