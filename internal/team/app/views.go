package app

import (
	"time"

	"jufe-algo/internal/team/internal/domain"
)

// CreateTeamInput is the create payload.
type CreateTeamInput struct {
	Name         string
	Intro        string
	Announcement string
}

// UpdateTeamInput is the PATCH payload; nil fields keep their current value.
type UpdateTeamInput struct {
	Name         *string
	Intro        *string
	Announcement *string
}

// ListTeamsInput is the list query (keyword/status/cursor).
type ListTeamsInput struct {
	Keyword string
	Status  string
	Cursor  string
	Limit   int
}

// TeamView is the contract Team projection: team row + leader + member count +
// the viewer's own role (08 §2.12; team.yaml Team).
type TeamView struct {
	Team        domain.Team
	Leader      UserSummary
	MemberCount int
	MyRole      string
}

// TeamPage is one keyset page of teams.
type TeamPage struct {
	Items      []TeamView
	NextCursor string
	HasMore    bool
}

// UserTeamView is the user → team lookup projection (08 §2.12-7): team identity
// plus the target user's role and join time. No student id, no email (08 §0.1).
type UserTeamView struct {
	ID       string
	Name     string
	Role     string
	JoinedAt time.Time
}

// MemberView is one member with its IAM summary.
type MemberView struct {
	User     UserSummary
	Role     string
	JoinedAt time.Time
}

// TeamDetail is the team detail projection (members included).
type TeamDetail struct {
	Team        domain.Team
	Members     []MemberView
	Leader      UserSummary
	MemberCount int
	MyRole      string
}

// JoinApplicationInput is the apply payload.
type JoinApplicationInput struct {
	TeamID string
	Reason string
}

// ApplicationView is one application with the applicant summary and the team
// name snapshot the contract exposes (team.yaml TeamApplication).
type ApplicationView struct {
	Application domain.Application
	Applicant   UserSummary
	TeamName    string
}

// ApplicationPage is one keyset page of applications.
type ApplicationPage struct {
	Items      []ApplicationView
	NextCursor string
	HasMore    bool
}

// ListApplicationsInput selects the caller's own applications (MINE, default)
// or the review queue (REVIEW: leader's team, admin = all).
type ListApplicationsInput struct {
	Scope  string
	Status string
	Cursor string
	Limit  int
}

// Badge is the R-W4-11 red dot. Exactly one field is non-zero per caller:
// leader -> PendingApplications; everyone else -> ApplicationUpdates.
type Badge struct {
	PendingApplications int
	ApplicationUpdates  int
}
