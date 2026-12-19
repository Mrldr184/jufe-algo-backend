package app

import (
	"context"
	"fmt"
	"time"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/db"
	taskapp "jufe-algo/internal/task/app"
)

// sqlReportSources implements the ten narrow source ports over one tx-aware
// read querier. It never writes and never calls a per-member query.
type sqlReportSources struct {
	db    *db.DB
	tasks *taskapp.Service
}

// NewSQLPeriodReportSources builds the production source set. tasks is the
// existing TASK read use case so due-task statistics keep their single owner.
func NewSQLPeriodReportSources(database *db.DB, tasks *taskapp.Service) PeriodReportSources {
	src := &sqlReportSources{db: database, tasks: tasks}
	return PeriodReportSources{IAM: src, ORG: src, Team: src, Task: src, OJD: src, OJI: src, Culture: src, Content: src, Export: src, Ops: src}
}

func (s *sqlReportSources) querier(ctx context.Context) db.Querier { return s.db.Querier(ctx) }

// ReportStructure aggregates the account population and exclusion buckets in one SQL.
func (s *sqlReportSources) ReportStructure(ctx context.Context, from, to time.Time) (IAMReportData, error) {
	const query = `SELECT count(*),
		count(*) FILTER (WHERE deleted_at IS NOT NULL),
		count(*) FILTER (WHERE deleted_at IS NULL AND is_test),
		count(*) FILTER (WHERE deleted_at IS NULL AND NOT is_test AND role = 'TEACHER'),
		count(*) FILTER (WHERE deleted_at IS NULL AND NOT is_test AND role <> 'TEACHER' AND status <> 'ACTIVE'),
		count(*) FILTER (WHERE deleted_at IS NULL AND NOT is_test AND role <> 'TEACHER' AND status = 'ACTIVE'),
		count(*) FILTER (WHERE created_at >= $1 AND created_at < $2 AND deleted_at IS NULL AND NOT is_test AND role <> 'TEACHER' AND status = 'ACTIVE'),
		count(*) FILTER (WHERE deleted_at IS NULL AND role = 'STUDENT'),
		count(*) FILTER (WHERE deleted_at IS NULL AND role = 'ASSISTANT'),
		count(*) FILTER (WHERE deleted_at IS NULL AND role = 'ADMIN'),
		count(*) FILTER (WHERE deleted_at IS NULL AND role = 'TEACHER')
	FROM iam.users`
	var d IAMReportData
	err := s.querier(ctx).QueryRow(ctx, query, from, to).Scan(
		&d.AccountsTotal, &d.ExcludedDeleted, &d.ExcludedTest, &d.ExcludedTeacher,
		&d.ExcludedNonActive, &d.EligibleMembers, &d.NewMembers,
		&d.RoleStudent, &d.RoleAssistant, &d.RoleAdmin, &d.RoleTeacher,
	)
	if err != nil {
		return IAMReportData{}, fmt.Errorf("report iam structure: %w", err)
	}
	return d, nil
}

// ReportOrganization aggregates current rosters and window import activity.
func (s *sqlReportSources) ReportOrganization(ctx context.Context, from, to time.Time) (ORGReportData, error) {
	const query = `SELECT
		(SELECT count(*) FROM org.classes WHERE status = 'ACTIVE'),
		(SELECT count(*) FROM org.classes c WHERE c.created_at >= $1 AND c.created_at < $2),
		(SELECT count(*) FROM org.memberships WHERE admin_class_id IS NULL AND elective_class_id IS NULL),
		(SELECT count(*) FROM org.students),
		(SELECT count(DISTINCT st.student_id) FROM org.students st
		  JOIN iam.users u ON u.student_id = st.student_id AND u.deleted_at IS NULL),
		(SELECT count(*) FROM org.roster_imports WHERE created_at >= $1 AND created_at < $2),
		(SELECT count(*) FROM org.roster_imports WHERE created_at >= $1 AND created_at < $2 AND status = 'FAILED')`
	var d ORGReportData
	err := s.querier(ctx).QueryRow(ctx, query, from, to).Scan(
		&d.ClassesActive, &d.ClassesCreated, &d.MembersWithoutClass, &d.RosterStudents,
		&d.RosterClaimed, &d.RosterImports, &d.RosterImportFailures,
	)
	if err != nil {
		return ORGReportData{}, fmt.Errorf("report org organization: %w", err)
	}
	d.RosterUnclaimed = d.RosterStudents - d.RosterClaimed
	return d, nil
}

// ReportTeamActivity aggregates team lifecycle counters without joining members.
func (s *sqlReportSources) ReportTeamActivity(ctx context.Context, from, to time.Time) (TeamActivityData, error) {
	const query = `SELECT
		(SELECT count(*) FROM team.teams WHERE status = 'ACTIVE'),
		(SELECT count(*) FROM team.teams t WHERE t.created_at >= $1 AND t.created_at < $2),
		(SELECT count(*) FROM team.team_members WHERE joined_at >= $1 AND joined_at < $2),
		(SELECT count(*) FROM team.team_applications WHERE created_at >= $1 AND created_at < $2),
		(SELECT count(*) FROM team.team_applications WHERE status = 'APPROVED' AND reviewed_at >= $1 AND reviewed_at < $2)`
	var d TeamActivityData
	err := s.querier(ctx).QueryRow(ctx, query, from, to).Scan(&d.TeamsActive, &d.TeamsCreated,
		&d.MembersJoined, &d.ApplicationsCreated, &d.ApplicationsApproved)
	if err != nil {
		return TeamActivityData{}, fmt.Errorf("report team activity: %w", err)
	}
	return d, nil
}

// ReportTasks reuses TASK's Statistics per due task (batched judge work), never per member.
func (s *sqlReportSources) ReportTasks(ctx context.Context, from, to time.Time) (TaskReportData, error) {
	const countQuery = `SELECT
		(SELECT count(*) FROM task.tasks t WHERE t.created_at >= $1 AND t.created_at < $2),
		(SELECT count(*) FROM task.tasks WHERE due_at >= $1 AND due_at < $2),
		(SELECT count(*) FROM task.tasks WHERE status = 'ARCHIVED' AND archived_at >= $1 AND archived_at < $2),
		(SELECT count(*) FROM task.task_checks WHERE checked_at >= $1 AND checked_at < $2)`
	var d TaskReportData
	err := s.querier(ctx).QueryRow(ctx, countQuery, from, to).Scan(&d.TasksCreated, &d.TasksDue, &d.TasksArchived, &d.ManualChecks)
	if err != nil {
		return TaskReportData{}, fmt.Errorf("report task counts: %w", err)
	}
	rows, err := s.querier(ctx).Query(ctx, `SELECT id, title, status, due_at FROM task.tasks
		WHERE due_at >= $1 AND due_at < $2 ORDER BY due_at ASC, id ASC`, from, to)
	if err != nil {
		return TaskReportData{}, fmt.Errorf("report due tasks: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, title, status string
		var dueAt time.Time
		if err := rows.Scan(&id, &title, &status, &dueAt); err != nil {
			return TaskReportData{}, fmt.Errorf("scan due task: %w", err)
		}
		d.Due = append(d.Due, TaskDueReportRow{ID: id, Title: title, Status: status, DueAt: dueAt})
	}
	if err := rows.Err(); err != nil {
		return TaskReportData{}, fmt.Errorf("report due tasks rows: %w", err)
	}
	rows.Close()
	for i := range d.Due {
		stats, err := s.tasks.Statistics(ctx, taskapp.Actor{Role: authz.RoleAdmin, Name: "周期报告"}, d.Due[i].ID)
		if err != nil {
			return TaskReportData{}, fmt.Errorf("report task %s statistics: %w", d.Due[i].ID, err)
		}
		d.Due[i].TotalMembers = int64(stats.TotalMembers)
		d.Due[i].DoneMembers = int64(stats.CompletedMembers)
	}
	return d, nil
}
