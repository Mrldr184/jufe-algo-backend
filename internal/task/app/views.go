package app

import (
	"context"
	"fmt"
	"sort"

	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/task/internal/domain"

	"jufe-algo/internal/platform/authz"
)

// userName resolves one display name (best effort: an empty name is rendered).
func (s *Service) userName(ctx context.Context, userID string) string {
	users, err := s.users.GetUsersByIDs(ctx, []string{userID})
	if err != nil {
		s.logger.Warn("task: resolve user name failed", "user_id", userID, "err", err)
		return ""
	}
	if len(users) == 0 {
		return ""
	}
	return users[0].Name
}

// Progress returns the member progress matrix (contract TaskProgress).
// ACTIVE tasks are resolved and judged live; ARCHIVED tasks read the snapshot.
func (s *Service) Progress(ctx context.Context, actor authz.Principal, taskID string) (TaskProgressView, error) {
	task, err := s.tasks.Get(ctx, taskID)
	if err != nil {
		return TaskProgressView{}, err
	}
	if task.Status == domain.StatusArchived {
		return s.archivedProgress(ctx, actor, task.ID)
	}
	scope, err := s.loadScope(ctx, task.ID)
	if err != nil {
		return TaskProgressView{}, err
	}
	if !s.canView(actor, task, scope.Members) {
		return TaskProgressView{}, problem.ErrForbidden("无权查看该任务进度")
	}
	task.Items = scope.Items
	task.Targets = scope.Targets
	judgement, err := s.judge.Judge(ctx, task, scope.Members)
	if err != nil {
		return TaskProgressView{}, err
	}
	rows := memberProgressRows(scope.Items, scope.Members, judgement)
	if err := s.fillStudentIDs(ctx, actor, rows); err != nil {
		return TaskProgressView{}, err
	}
	completed := completedCount(judgement)
	return TaskProgressView{
		TaskID: task.ID, Status: task.Status, GeneratedAt: s.clock.Now(),
		Totals: ProgressTotals{
			Done: completed, Total: len(scope.Members),
			Percent: percentFloat(completed, len(scope.Members)),
		},
		Members: rows,
	}, nil
}

// archivedProgress renders the frozen matrix (from_snapshot=true).
func (s *Service) archivedProgress(ctx context.Context, actor authz.Principal, taskID string) (TaskProgressView, error) {
	snapshot, err := s.archivedSnapshot(ctx, taskID)
	if err != nil {
		return TaskProgressView{}, err
	}
	if !s.canViewSnapshot(actor, snapshot) {
		return TaskProgressView{}, problem.ErrForbidden("无权查看该任务进度")
	}
	view := snapshotProgressView(snapshot)
	if err := s.fillStudentIDs(ctx, actor, view.Members); err != nil {
		return TaskProgressView{}, err
	}
	return view, nil
}

// fillStudentIDs attaches student numbers only for staff callers, in one batch
// over every row. Archived snapshots stay frozen: the number is read from the
// current account by the snapshot's user ids (deleted accounts simply stay nil).
func (s *Service) fillStudentIDs(ctx context.Context, actor authz.Principal, rows []MemberProgress) error {
	if !isStaff(actor) || len(rows) == 0 {
		return nil
	}
	if s.studentIDs == nil {
		return fmt.Errorf("task: student id directory is not wired")
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.UserID)
	}
	studentIDs, err := s.studentIDs.GetStudentIDsByUserIDs(ctx, ids)
	if err != nil {
		return err
	}
	for i := range rows {
		rows[i].StudentID = studentIDs[rows[i].UserID]
	}
	return nil
}

// snapshotProgressView converts the frozen snapshot into the matrix projection.
func snapshotProgressView(snapshot domain.Snapshot) TaskProgressView {
	completed := snapshot.CompletedCount()
	total := snapshot.MemberCount()
	names := snapshotTargetNames(snapshot)
	items := snapshotItems(snapshot)
	rows := make([]MemberProgress, 0, len(snapshot.Members))
	for _, member := range snapshot.Members {
		progress, _ := snapshot.ProgressOf(member.UserID)
		rows = append(rows, MemberProgress{
			UserID: member.UserID, Username: member.Username, Name: member.Name,
			ClassName: names[targetKey(domain.TargetTypeClass, member.ClassID)],
			TeamName:  names[targetKey(domain.TargetTypeTeam, member.TeamID)],
			Done:      progress.DoneItems, Total: progress.TotalItems,
			Percent:   percentFloat(progress.DoneItems, progress.TotalItems),
			Completed: progress.Completed,
			Items:     memberItemRows(items, progress),
		})
	}
	sortMemberRows(rows)
	return TaskProgressView{
		TaskID: snapshot.Task.ID, Status: domain.StatusArchived,
		FromSnapshot: true, GeneratedAt: snapshot.ArchivedAt,
		Totals:  ProgressTotals{Done: completed, Total: total, Percent: percentFloat(completed, total)},
		Members: rows,
	}
}

// snapshotTargetNames maps (type,target id) to its frozen display name.
func snapshotTargetNames(snapshot domain.Snapshot) map[string]string {
	names := make(map[string]string, len(snapshot.Targets))
	for _, target := range snapshot.Targets {
		names[targetKey(target.TargetType, target.TargetID)] = target.Name
	}
	return names
}

// memberProgressRows builds one row per member in the given order.
func memberProgressRows(items []domain.Item, members []domain.Member, judgement domain.Judgement) []MemberProgress {
	rows := make([]MemberProgress, 0, len(members))
	for _, member := range members {
		progress, _ := judgement.ProgressOf(member.UserID)
		rows = append(rows, MemberProgress{
			UserID: member.UserID, Username: member.Username, Name: member.Name,
			ClassName: member.ClassName, TeamName: member.TeamName,
			Done: progress.DoneItems, Total: progress.TotalItems,
			Percent:   percentFloat(progress.DoneItems, progress.TotalItems),
			Completed: progress.Completed,
			Items:     memberItemRows(items, progress),
		})
	}
	sortMemberRows(rows)
	return rows
}

// memberItemRows renders the per-item cells; Checked is only meaningful for MANUAL.
func memberItemRows(items []domain.Item, progress domain.Progress) []MemberItemProgress {
	rows := make([]MemberItemProgress, 0, len(items))
	for _, item := range items {
		cell := MemberItemProgress{ItemID: item.ID, Done: progress.Done[item.ID]}
		if item.Type == domain.ItemTypeManual {
			checked := progress.Source[item.ID] == domain.SourceManual
			cell.Checked = &checked
		}
		rows = append(rows, cell)
	}
	return rows
}

// sortMemberRows orders by completion state then name (contract TaskProgress).
func sortMemberRows(rows []MemberProgress) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Completed != rows[j].Completed {
			return !rows[i].Completed
		}
		return rows[i].Name < rows[j].Name
	})
}
