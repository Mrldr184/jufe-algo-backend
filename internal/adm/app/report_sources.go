package app

import (
	"context"
	"time"
)

// Each domain contributes a narrow read-only source; the ADM service composes them
// inside one transaction. The SQL implementation is constructed once at the
// composition root and receives only already-validated [from,to) windows.

// IAMReportSource supplies account scope, roles and new-member counts.
type IAMReportSource interface {
	ReportStructure(ctx context.Context, from, to time.Time) (IAMReportData, error)
}

type IAMReportData struct {
	AccountsTotal, EligibleMembers                                    int64
	ExcludedDeleted, ExcludedTest, ExcludedTeacher, ExcludedNonActive int64
	NewMembers                                                        int64
	RoleStudent, RoleAssistant, RoleAdmin, RoleTeacher                int64
}

type ORGReportSource interface {
	ReportOrganization(ctx context.Context, from, to time.Time) (ORGReportData, error)
}

type ORGReportData struct {
	ClassesActive, ClassesCreated                  int64
	MembersWithoutClass                            int64
	RosterStudents, RosterClaimed, RosterUnclaimed int64
	RosterImports, RosterImportFailures            int64
}

type TeamReportSource interface {
	ReportTeamActivity(ctx context.Context, from, to time.Time) (TeamActivityData, error)
}

type TeamActivityData struct {
	TeamsActive, TeamsCreated                                int64
	MembersJoined, ApplicationsCreated, ApplicationsApproved int64
}

type TaskReportSource interface {
	ReportTasks(ctx context.Context, from, to time.Time) (TaskReportData, error)
}

type TaskReportData struct {
	TasksCreated, TasksDue, TasksArchived, ManualChecks int64
	Due                                                 []TaskDueReportRow
}

type TaskDueReportRow struct {
	ID, Title, Status         string
	DueAt                     time.Time
	TotalMembers, DoneMembers int64
}

type OJDReportSource interface {
	ReportActivity(ctx context.Context, from, to time.Time) (OJDReportActivity, error)
	ReportRanking(ctx context.Context, from, to time.Time) (OJDReportRanking, error)
	ReportClasses(ctx context.Context, from, to time.Time) ([]OJDReportClass, error)
	ReportTeams(ctx context.Context, from, to time.Time) ([]OJDReportTeam, error)
	ReportContests(ctx context.Context, from, to time.Time) ([]OJDReportContest, error)
	ReportAchievements(ctx context.Context, from, to time.Time) (OJDReportAchievements, error)
}

type OJDReportActivity struct {
	Submits, ACSubmits, ActiveMembers, ACMembers  int64
	SolvedPairs, DistinctACProblems, FirstACPairs int64
	ActiveDaysSum                                 int64
	Daily                                         []OJDReportDay
	DayCounts                                     map[int]int64
	HourBuckets                                   [4]int64
	Weekdays                                      [7]int64
	Verdicts                                      map[string]int64
	Languages                                     []OJDReportLanguage
	Platforms                                     []OJDReportPlatform
	HotProblems                                   []OJDReportHotProblem
	Leetcode                                      OJDReportLeetcode
}

type OJDReportDay struct {
	Date                                         string
	Submits, ACSubmits, ActiveUsers, SolvedPairs int64
}

type OJDReportLanguage struct {
	Label string
	Value int64
}

type OJDReportPlatform struct {
	Platform                                     string
	ActiveUsers, Submits, ACSubmits, SolvedPairs int64
}

type OJDReportHotProblem struct {
	Platform, ProblemKey, ProblemName string
	Submitters, ACMembers, Submits    int64
}

type OJDReportLeetcode struct {
	SnapshotUsers, BaselineUsers, SolvedTotal int64
	SolvedIncrease                            *int64
	IncreasedUsers                            int64
}

type OJDReportRanking struct {
	Members []OJDReportMember
}

type OJDReportMember struct {
	UserID, Name                                string
	AdminClass                                  string
	Submits, ACSubmits, SolvedPairs, ActiveDays int64
	LastSubmit                                  *time.Time
}

type OJDReportClass struct {
	Name, Type                                              string
	Members, ActiveMembers, Submits, ACSubmits, SolvedPairs int64
}

type OJDReportTeam struct {
	Name                                                    string
	Members, ActiveMembers, Submits, ACSubmits, SolvedPairs int64
}

type OJDReportContest struct {
	Name, Platform               string
	StartAt                      time.Time
	Participants, ACTotal, ACMax int64
}

type OJDReportAchievements struct {
	Unlocks, UnlockedMembers int64
	Counts                   map[string]int64
}

type OJIReportSource interface {
	ReportOJI(ctx context.Context, from, to, now time.Time) (OJIReportData, error)
}

type OJIReportBinding struct {
	Platform     string
	BoundMembers int64
}

type OJIReportSourceHealth struct {
	Platform, Status                    string
	LastUpstreamAt                      *time.Time
	ConsecutiveEmpty, ConsecutiveFailed int64
}

type OJIReportData struct {
	Bindings                                           []OJIReportBinding
	SyncJobsCreated, SyncJobsSucceeded, SyncJobsFailed int64
	PluginRunsStarted, PluginRunsFailed                int64
	BindingsTouched                                    int64
	SourceHealth                                       []OJIReportSourceHealth
}

type CultureReportSource interface {
	ReportCulture(ctx context.Context, from, to, asOf time.Time) (CultureReportData, error)
}

type CultureReportData struct {
	ArticlesPublished, ArticlesCreated, LikesAdded, FavoritesAdded int64
	CategoryCounts                                                 map[string]int64
	TopArticles                                                    []CultureArticleReport
	HonorsCount                                                    int64
	Honors                                                         []CultureHonorReport
}

type CultureArticleReport struct {
	Title, Category         string
	Views, Likes, Favorites int64
}

type CultureHonorReport struct {
	ContestName, AwardLevel, AwardedOn string
}

type ContentReportSource interface {
	ReportBulletins(ctx context.Context, from, to time.Time) (int64, error)
}

type ExportReportSource interface {
	ReportExport(ctx context.Context, from, to time.Time) (ExportReportData, error)
}

type ExportReportData struct {
	JobsCreated, JobsSucceeded, JobsFailed int64
	Rows, Bytes                            int64
}

type OpsReportSource interface {
	ReportOperations(ctx context.Context, from, to time.Time) (OpsReportData, error)
}

type OpsReportData struct {
	Total, Actors int64
	Actions       []OpsActionReport
}

type OpsActionReport struct {
	Action string
	Value  int64
}

// PeriodReportSources groups the ten narrow domain read ports.
type PeriodReportSources struct {
	IAM     IAMReportSource
	ORG     ORGReportSource
	Team    TeamReportSource
	Task    TaskReportSource
	OJD     OJDReportSource
	OJI     OJIReportSource
	Culture CultureReportSource
	Content ContentReportSource
	Export  ExportReportSource
	Ops     OpsReportSource
}
