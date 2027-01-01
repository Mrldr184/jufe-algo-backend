package app_test

// Staff-only student numbers on GET /api/tasks/{id}/progress (no PostgreSQL):
// staff of every role get one batch lookup over all member ids, students get
// null without any IAM lookup, non-members still get 403, archived tasks read
// the frozen snapshot and overlay live student numbers for staff only.

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"
	"time"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
	taskapp "jufe-algo/internal/task/app"
	taskdomain "jufe-algo/internal/task/internal/domain"
)

const (
	progressAliceID = "0192f0c4-7a3b-7c4d-8e9f-100000000001"
	progressBobID   = "0192f0c4-7a3b-7c4d-8e9f-100000000002"
	progressCarolID = "0192f0c4-7a3b-7c4d-8e9f-100000000003"
	progressGhostID = "0192f0c4-7a3b-7c4d-8e9f-100000000004"
	progressDaveID  = "0192f0c4-7a3b-7c4d-8e9f-100000000005"
	progressTaskID  = "0192f0c4-7a3b-7c4d-8e9f-200000000001"
	progressItemID  = "0192f0c4-7a3b-7c4d-8e9f-300000000001"
	progressAliceNo = "2023123456"
)

var progressNow = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

type progressTaskRepo struct{ task taskdomain.Task }

func (r progressTaskRepo) Create(context.Context, taskdomain.Task) (taskdomain.Task, error) {
	return taskdomain.Task{}, nil
}

func (r progressTaskRepo) Get(_ context.Context, taskID string) (taskdomain.Task, error) {
	if taskID != r.task.ID {
		return taskdomain.Task{}, taskdomain.NotFound("任务不存在")
	}
	return r.task, nil
}

func (r progressTaskRepo) Lock(context.Context, string) (taskdomain.Task, error) {
	return taskdomain.Task{}, nil
}

func (r progressTaskRepo) ListAll(context.Context, taskapp.AllTaskQuery) ([]taskdomain.Task, error) {
	return nil, nil
}

func (r progressTaskRepo) ListForMember(context.Context, taskapp.MemberTaskQuery) ([]taskdomain.Task, error) {
	return nil, nil
}

func (r progressTaskRepo) ListByTarget(context.Context, taskapp.TargetTaskQuery) ([]taskdomain.Task, error) {
	return nil, nil
}

func (r progressTaskRepo) MarkArchived(context.Context, string, string, time.Time) (taskdomain.Task, bool, error) {
	return taskdomain.Task{}, false, nil
}

func (r progressTaskRepo) Delete(context.Context, string) (bool, error) { return false, nil }

type progressItemRepo struct{ items []taskdomain.Item }

func (r progressItemRepo) Insert(context.Context, []taskdomain.Item) error { return nil }

func (r progressItemRepo) ListByTask(context.Context, string) ([]taskdomain.Item, error) {
	return r.items, nil
}

func (r progressItemRepo) ListByTasks(context.Context, []string) ([]taskdomain.Item, error) {
	return r.items, nil
}

type progressTargetRepo struct{ targets []taskdomain.Target }

func (r progressTargetRepo) Insert(context.Context, []taskdomain.Target) error { return nil }

func (r progressTargetRepo) ListByTask(context.Context, string) ([]taskdomain.Target, error) {
	return r.targets, nil
}

func (r progressTargetRepo) ListByTasks(context.Context, []string) ([]taskdomain.Target, error) {
	return r.targets, nil
}

func (r progressTargetRepo) Exists(context.Context, string, string) (bool, error) { return true, nil }

func (r progressTargetRepo) ActiveTargetIDs(context.Context, string) ([]string, error) {
	return nil, nil
}

type progressCheckRepo struct{}

func (progressCheckRepo) Insert(context.Context, taskdomain.Check) (bool, error) { return false, nil }

func (progressCheckRepo) Delete(context.Context, string, string, string) (bool, error) {
	return false, nil
}

func (progressCheckRepo) ListByTask(context.Context, string) ([]taskdomain.Check, error) {
	return nil, nil
}

func (progressCheckRepo) ListByTaskUsers(context.Context, string, []string) ([]taskdomain.Check, error) {
	return nil, nil
}

func (progressCheckRepo) CountByTask(context.Context, string) (int64, error) { return 0, nil }

func (progressCheckRepo) DeleteByUser(context.Context, string) (int64, error) { return 0, nil }

type progressArchiveRepo struct {
	snapshot taskdomain.Snapshot
	present  bool
	getCalls int
}

func (r *progressArchiveRepo) Insert(context.Context, string, []byte, string, time.Time) error {
	return nil
}

func (r *progressArchiveRepo) Get(context.Context, string) (taskdomain.Snapshot, bool, error) {
	r.getCalls++
	return r.snapshot, r.present, nil
}

type progressJudgeSource struct{}

func (progressJudgeSource) SolvedKeys(context.Context, []string, string, []string) (map[string]map[string]bool, error) {
	return map[string]map[string]bool{}, nil
}

func (progressJudgeSource) CountDistinctACInWindow(context.Context, []string, time.Time, time.Time) (map[string]int, error) {
	return map[string]int{}, nil
}

// progressDirectory fakes IAM's public user lookup and staff student-number
// lookup, plus the unused ORG/TEAM directories required by the service.
type progressDirectory struct {
	users        map[string]taskapp.User
	studentIDs   map[string]*string
	studentErr   error
	studentCalls [][]string
	userCalls    int
}

func (d *progressDirectory) GetUsersByIDs(_ context.Context, userIDs []string) ([]taskapp.User, error) {
	d.userCalls++
	users := make([]taskapp.User, 0, len(userIDs))
	for _, userID := range userIDs {
		if user, ok := d.users[userID]; ok {
			users = append(users, user)
		}
	}
	return users, nil
}

func (d *progressDirectory) GetStudentIDsByUserIDs(_ context.Context, userIDs []string) (map[string]*string, error) {
	d.studentCalls = append(d.studentCalls, append([]string(nil), userIDs...))
	if d.studentErr != nil {
		return nil, d.studentErr
	}
	result := make(map[string]*string, len(userIDs))
	for _, userID := range userIDs {
		if value, ok := d.studentIDs[userID]; ok {
			result[userID] = value
		}
	}
	return result, nil
}

func (d *progressDirectory) GetClassBrief(context.Context, string) (taskapp.ClassBrief, bool, error) {
	return taskapp.ClassBrief{}, false, nil
}

func (d *progressDirectory) ListClassMembers(context.Context, string, string) ([]string, error) {
	return nil, nil
}

func (d *progressDirectory) GetUserClasses(context.Context, string) (taskapp.UserClasses, error) {
	return taskapp.UserClasses{}, nil
}

func (d *progressDirectory) TeamBrief(context.Context, string) (taskapp.TeamBrief, bool, error) {
	return taskapp.TeamBrief{}, false, nil
}

func (d *progressDirectory) ListTeamMembers(context.Context, string) ([]string, error) {
	return nil, nil
}

func progressDirectoryWithUsers() *progressDirectory {
	number := progressAliceNo
	return &progressDirectory{
		users: map[string]taskapp.User{
			progressAliceID: {ID: progressAliceID, Username: "alice", Name: "Alice", Role: "STUDENT", Status: "ACTIVE"},
			progressBobID:   {ID: progressBobID, Username: "bob", Name: "Bob", Role: "STUDENT", Status: "ACTIVE"},
			progressCarolID: {ID: progressCarolID, Username: "carol", Name: "Carol", Role: "STUDENT", Status: "ACTIVE"},
		},
		studentIDs: map[string]*string{
			progressAliceID: &number,
			progressBobID:   nil,
		},
	}
}

func progressActiveTask(creatorID string) taskdomain.Task {
	return taskdomain.Task{
		ID: progressTaskID, Title: "成员进度", CreatorID: creatorID, CreatorRole: "TEACHER",
		Status: taskdomain.StatusActive, StartAt: progressNow, DueAt: progressNow.Add(time.Hour),
	}
}

func newProgressService(task taskdomain.Task, dir *progressDirectory, snapshot *taskdomain.Snapshot) (*taskapp.Service, *progressArchiveRepo) {
	items := []taskdomain.Item{{ID: progressItemID, TaskID: task.ID, Type: taskdomain.ItemTypeManual, ManualTitle: "完成"}}
	targets := []taskdomain.Target{
		{ID: "target-1", TaskID: task.ID, Type: taskdomain.TargetTypeUser, TargetID: progressAliceID},
		{ID: "target-2", TaskID: task.ID, Type: taskdomain.TargetTypeUser, TargetID: progressBobID},
		{ID: "target-3", TaskID: task.ID, Type: taskdomain.TargetTypeUser, TargetID: progressCarolID},
	}
	archives := &progressArchiveRepo{}
	if snapshot != nil {
		archives.snapshot = *snapshot
		archives.present = true
	}
	checks := progressCheckRepo{}
	service := taskapp.New(taskapp.Deps{
		Tasks: progressTaskRepo{task: task}, Items: progressItemRepo{items: items}, Targets: progressTargetRepo{targets: targets},
		Checks: checks, Archives: archives, Judge: taskapp.NewJudge(checks, progressJudgeSource{}),
		Classes: dir, Teams: dir, Users: dir, StudentIDs: dir,
		Clock: clock.NewFixed(progressNow),
	})
	return service, archives
}

func progressRowsByID(rows []taskapp.MemberProgress) map[string]taskapp.MemberProgress {
	result := make(map[string]taskapp.MemberProgress, len(rows))
	for _, row := range rows {
		result[row.UserID] = row
	}
	return result
}

func progressRequireStudentID(t *testing.T, row taskapp.MemberProgress, want *string) {
	t.Helper()
	if want == nil {
		if row.StudentID != nil {
			t.Fatalf("student_id for %s = %q, want nil", row.UserID, *row.StudentID)
		}
		return
	}
	if row.StudentID == nil || *row.StudentID != *want {
		t.Fatalf("student_id for %s = %v, want %q", row.UserID, row.StudentID, *want)
	}
}

func progressRequireBatchIDs(t *testing.T, calls [][]string, want ...string) {
	t.Helper()
	if len(calls) != 1 {
		t.Fatalf("student id lookup calls = %d, want 1 batch", len(calls))
	}
	got := append([]string(nil), calls[0]...)
	sort.Strings(got)
	expected := append([]string(nil), want...)
	sort.Strings(expected)
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("student id lookup ids = %v, want %v", got, expected)
	}
}

func progressRequireProblem(t *testing.T, err error, status int, code problem.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected problem %s/%d, got nil", code, status)
	}
	perr := problem.AsError(taskapp.AsProblem(err))
	if perr == nil || perr.Status != status || perr.Code != code {
		t.Fatalf("problem = %v, want %s/%d", perr, code, status)
	}
}

func progressArchivedFixture(t *testing.T, dir *progressDirectory) (taskdomain.Task, *taskdomain.Snapshot) {
	t.Helper()
	task := progressActiveTask("0192f0c4-7a3b-7c4d-8e9f-400000000001")
	task.Status = taskdomain.StatusArchived
	task.Items = []taskdomain.Item{{ID: progressItemID, TaskID: task.ID, Type: taskdomain.ItemTypeManual, ManualTitle: "完成"}}
	members := []taskdomain.Member{
		{UserID: progressAliceID, Username: "alice", Name: "Alice"},
		{UserID: progressBobID, Username: "bob", Name: "Bob"},
		{UserID: progressCarolID, Username: "carol", Name: "Carol"},
		{UserID: progressGhostID, Username: "ghost", Name: "Ghost"},
	}
	judgement := taskdomain.Aggregate(task.Items, members, nil, nil, nil)
	snapshot := taskdomain.BuildSnapshot(task, members, judgement, progressNow)
	return task, &snapshot
}

// TestProgressStaffGetsStudentIDs: assistant/teacher/admin all get the right
// student numbers, null for a missing account or an account without a number,
// in one batch over every member id.
func TestProgressStaffGetsStudentIDs(t *testing.T) {
	for _, role := range []authz.Role{authz.RoleAssistant, authz.RoleTeacher, authz.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			dir := progressDirectoryWithUsers()
			service, _ := newProgressService(progressActiveTask("0192f0c4-7a3b-7c4d-8e9f-400000000001"), dir, nil)
			view, err := service.Progress(context.Background(), authz.Principal{UserID: "staff-id", Role: role}, progressTaskID)
			if err != nil {
				t.Fatalf("Progress: %v", err)
			}
			rows := progressRowsByID(view.Members)
			if len(rows) != 3 {
				t.Fatalf("members = %d, want 3", len(rows))
			}
			number := progressAliceNo
			progressRequireStudentID(t, rows[progressAliceID], &number)
			progressRequireStudentID(t, rows[progressBobID], nil)
			progressRequireStudentID(t, rows[progressCarolID], nil)
			progressRequireBatchIDs(t, dir.studentCalls, progressAliceID, progressBobID, progressCarolID)
			if view.Members[0].UserID != progressAliceID || view.Members[1].UserID != progressBobID || view.Members[2].UserID != progressCarolID {
				t.Fatalf("member order = %v, want completion/name order unchanged", []string{view.Members[0].Name, view.Members[1].Name, view.Members[2].Name})
			}
		})
	}
}

// TestProgressStudentNeverGetsStudentIDs: a student member or a student creator
// gets null rows and no IAM student-number lookup at all.
func TestProgressStudentNeverGetsStudentIDs(t *testing.T) {
	cases := []struct {
		name    string
		creator string
		actor   authz.Principal
	}{
		{"student member", "0192f0c4-7a3b-7c4d-8e9f-400000000001", authz.Principal{UserID: progressAliceID, Role: authz.RoleStudent}},
		{"student creator not a member", progressDaveID, authz.Principal{UserID: progressDaveID, Role: authz.RoleStudent}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := progressDirectoryWithUsers()
			service, _ := newProgressService(progressActiveTask(tc.creator), dir, nil)
			view, err := service.Progress(context.Background(), tc.actor, progressTaskID)
			if err != nil {
				t.Fatalf("Progress: %v", err)
			}
			if len(view.Members) != 3 {
				t.Fatalf("members = %d, want 3", len(view.Members))
			}
			for _, row := range view.Members {
				progressRequireStudentID(t, row, nil)
			}
			if len(dir.studentCalls) != 0 {
				t.Fatalf("student id lookup calls = %d, want 0 for a non-staff caller", len(dir.studentCalls))
			}
		})
	}
}

// TestProgressNonMemberStillForbidden: visibility is unchanged and a rejected
// caller never triggers a student-number lookup.
func TestProgressNonMemberStillForbidden(t *testing.T) {
	dir := progressDirectoryWithUsers()
	service, _ := newProgressService(progressActiveTask("0192f0c4-7a3b-7c4d-8e9f-400000000001"), dir, nil)
	_, err := service.Progress(context.Background(), authz.Principal{UserID: progressDaveID, Role: authz.RoleStudent}, progressTaskID)
	progressRequireProblem(t, err, 403, problem.PermissionDenied)
	if len(dir.studentCalls) != 0 {
		t.Fatalf("student id lookup calls = %d, want 0 for forbidden caller", len(dir.studentCalls))
	}
}

// TestProgressArchivedStaffGetsLiveStudentIDs: archived tasks stay snapshot-only
// for members/progress, staff get current student numbers by the snapshot's user
// ids (missing/deleted -> null), and the frozen snapshot itself is not modified.
func TestProgressArchivedStaffGetsLiveStudentIDs(t *testing.T) {
	for _, role := range []authz.Role{authz.RoleAssistant, authz.RoleTeacher, authz.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			dir := progressDirectoryWithUsers()
			task, snapshot := progressArchivedFixture(t, dir)
			before := *snapshot
			service, archives := newProgressService(task, dir, snapshot)
			view, err := service.Progress(context.Background(), authz.Principal{UserID: "staff-id", Role: role}, progressTaskID)
			if err != nil {
				t.Fatalf("Progress: %v", err)
			}
			if !view.FromSnapshot || view.Status != taskdomain.StatusArchived {
				t.Fatalf("archived view = from_snapshot:%v status:%s, want snapshot ARCHIVED", view.FromSnapshot, view.Status)
			}
			rows := progressRowsByID(view.Members)
			if len(rows) != 4 {
				t.Fatalf("members = %d, want 4 frozen members", len(rows))
			}
			number := progressAliceNo
			progressRequireStudentID(t, rows[progressAliceID], &number)
			progressRequireStudentID(t, rows[progressBobID], nil)
			progressRequireStudentID(t, rows[progressCarolID], nil)
			progressRequireStudentID(t, rows[progressGhostID], nil)
			progressRequireBatchIDs(t, dir.studentCalls, progressAliceID, progressBobID, progressCarolID, progressGhostID)
			if dir.userCalls != 0 {
				t.Fatalf("archived progress resolved live users %d times, want 0 (snapshot-only)", dir.userCalls)
			}
			if archives.getCalls != 1 {
				t.Fatalf("archive reads = %d, want 1", archives.getCalls)
			}
			if !reflect.DeepEqual(before, archives.snapshot) || archives.snapshot.AlgorithmVersion != taskdomain.SnapshotAlgorithmVersion {
				t.Fatal("archived snapshot was mutated by progress rendering")
			}
		})
	}
}

// TestProgressArchivedStudentDoesNotGetStudentIDs: archived visibility still
// admits members, they get null student numbers with no lookup, non-members 403.
func TestProgressArchivedStudentDoesNotGetStudentIDs(t *testing.T) {
	dir := progressDirectoryWithUsers()
	task, snapshot := progressArchivedFixture(t, dir)
	service, _ := newProgressService(task, dir, snapshot)
	view, err := service.Progress(context.Background(), authz.Principal{UserID: progressAliceID, Role: authz.RoleStudent}, progressTaskID)
	if err != nil {
		t.Fatalf("archived member Progress: %v", err)
	}
	for _, row := range view.Members {
		progressRequireStudentID(t, row, nil)
	}
	if len(dir.studentCalls) != 0 {
		t.Fatalf("student id lookup calls = %d, want 0 for student member", len(dir.studentCalls))
	}
	_, err = service.Progress(context.Background(), authz.Principal{UserID: progressDaveID, Role: authz.RoleStudent}, progressTaskID)
	progressRequireProblem(t, err, 403, problem.PermissionDenied)
	if len(dir.studentCalls) != 0 {
		t.Fatalf("student id lookup calls = %d, want 0 for archived forbidden caller", len(dir.studentCalls))
	}
}

// TestProgressStaffStudentIDLookupErrorPropagates: a failed staff lookup is an
// error, not silently null rows.
func TestProgressStaffStudentIDLookupErrorPropagates(t *testing.T) {
	dir := progressDirectoryWithUsers()
	dir.studentErr = errors.New("iam unavailable")
	service, _ := newProgressService(progressActiveTask("0192f0c4-7a3b-7c4d-8e9f-400000000001"), dir, nil)
	if _, err := service.Progress(context.Background(), authz.Principal{UserID: "staff-id", Role: authz.RoleAssistant}, progressTaskID); err == nil {
		t.Fatal("expected staff student-id lookup failure to surface")
	}
}
