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

// TeamPage is one keyset page of teams.
type TeamPage struct {
	Items      []domain.Team
	NextCursor string
}

// MemberView is one member with its IAM summary.
type MemberView struct {
	User     UserSummary
	Role     string
	JoinedAt time.Time
}

// TeamDetail is the team detail projection (members included).
type TeamDetail struct {
	Team    domain.Team
	Members []MemberView
	Leader  *UserSummary
}

// ApplicationView is one application with the applicant's IAM summary.
type ApplicationView struct {
	Application domain.Application
	Applicant   UserSummary
}

// ListApplicationsInput selects a team's queue (TeamID set, leader/admin) or
// the caller's own applications (TeamID empty).
type ListApplicationsInput struct {
	TeamID string
	Status string
}

// Badge is the R-W4-11 red dot: leader = pending applications of their team,
// everyone else = own processed-but-unread applications.
type Badge struct {
	Count  int
	Leader bool
}
