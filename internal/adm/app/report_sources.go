package app

import (
	"context"
	"time"

	cultureapp "jufe-algo/internal/culture/app"
	iamapp "jufe-algo/internal/iam/app"
	ojdataapp "jufe-algo/internal/ojdata/app"
	ojiapp "jufe-algo/internal/oji/app"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/authz"
	taskapp "jufe-algo/internal/task/app"
	teamapp "jufe-algo/internal/team/app"
)

// Each owner domain exposes a read-only source; the ADM service composes them
// inside one transaction. The DTO names below remain aliases so builders do not
// depend on persistence layout while the actual structs live in each owner app.

type IAMReportSource interface {
	ReportStructure(ctx context.Context, from, to time.Time) (iamapp.ReportStructure, error)
	EligibleUserIDs(ctx context.Context) ([]string, error)
}

type ORGReportSource interface {
	ReportOrganization(ctx context.Context, from, to time.Time) (orgapp.ReportOrganization, error)
}

type TeamReportSource interface {
	ReportTeamActivity(ctx context.Context, from, to time.Time) (teamapp.ReportTeamActivity, error)
}

type TaskReportSource interface {
	ReportTasks(ctx context.Context, actor authz.Principal, from, to time.Time) (taskapp.ReportTasksData, error)
}

type OJDReportSource interface {
	ReportActivity(ctx context.Context, from, to time.Time) (ojdataapp.ReportActivity, error)
	ReportRanking(ctx context.Context, from, to time.Time) (ojdataapp.ReportRanking, error)
	ReportClasses(ctx context.Context, from, to time.Time) ([]ojdataapp.ReportClass, error)
	ReportTeams(ctx context.Context, from, to time.Time) ([]ojdataapp.ReportTeam, error)
	ReportContests(ctx context.Context, from, to time.Time) ([]ojdataapp.ReportContest, error)
	ReportAchievements(ctx context.Context, from, to time.Time) (ojdataapp.ReportAchievements, error)
}

type OJIReportSource interface {
	ReportOJIState(ctx context.Context, eligibleUserIDs []string, now time.Time) (ojiapp.ReportOJIState, error)
	ReportOJIWindow(ctx context.Context, eligibleUserIDs []string, from, to time.Time) (ojiapp.ReportOJIWindow, error)
}

type CultureReportSource interface {
	ReportCulture(ctx context.Context, from, to, asOf time.Time) (cultureapp.ReportCultureData, error)
}

type ContentReportSource interface {
	ReportBulletins(ctx context.Context, from, to time.Time) (int64, error)
}

// Domain DTO aliases used by the pure builders.
type IAMReportData = iamapp.ReportStructure
type ORGReportData = orgapp.ReportOrganization
type TeamActivityData = teamapp.ReportTeamActivity
type TaskReportData = taskapp.ReportTasksData
type TaskDueReportRow = taskapp.ReportDueTaskRow
type OJDReportActivity = ojdataapp.ReportActivity
type OJDReportDay = ojdataapp.ReportDay
type OJDReportLanguage = ojdataapp.ReportLanguage
type OJDReportPlatform = ojdataapp.ReportPlatform
type OJDReportHotProblem = ojdataapp.ReportHotProblem
type OJDReportLeetcode = ojdataapp.ReportLeetcode
type OJDReportRanking = ojdataapp.ReportRanking
type OJDReportMember = ojdataapp.ReportMember
type OJDReportClass = ojdataapp.ReportClass
type OJDReportTeam = ojdataapp.ReportTeam
type OJDReportContest = ojdataapp.ReportContest
type OJDReportAchievements = ojdataapp.ReportAchievements
type OJIReportBinding = ojiapp.ReportBinding
type OJIReportState = ojiapp.ReportOJIState
type OJIReportWindow = ojiapp.ReportOJIWindow
type CultureReportData = cultureapp.ReportCultureData
type CultureArticleReport = cultureapp.ReportArticle
type CultureHonorReport = cultureapp.ReportHonor

// PeriodReportSources groups the eight narrow domain read ports.
type PeriodReportSources struct {
	IAM     IAMReportSource
	ORG     ORGReportSource
	Team    TeamReportSource
	Task    TaskReportSource
	OJD     OJDReportSource
	OJI     OJIReportSource
	Culture CultureReportSource
	Content ContentReportSource
}
