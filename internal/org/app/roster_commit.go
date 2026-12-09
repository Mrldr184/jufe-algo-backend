package app

import (
	"context"
	"encoding/json"

	"jufe-algo/internal/org/internal/domain"
)

// Commit commits a PREVIEWED roster batch (W2-12 / 08 §2.4 #2).
//
// One transaction: lock batch -> recompute diff -> ensure classes -> write
// memberships for existing users (student_id -> user_id via IAMReader) ->
// stamp entries.committed_at -> CAS PREVIEWED->COMMITTED -> audit.
func (s *RosterService) Commit(ctx context.Context, actor Actor, batchID string) (PreviewResult, error) {
	var result PreviewResult
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		batch, err := s.batches.LockBatch(ctx, batchID)
		if err != nil {
			return err
		}
		if batch.Status != "PREVIEWED" {
			// 状态机冲突，不是重复资源（08 §0：409 状态冲突用 FAILED_PRECONDITION；
			// private.yaml#patchRosterImport 明文要求该码）。
			return domain.FailedPrecondition("名单批次已提交或状态不允许提交")
		}
		rows, err := s.loadRows(ctx, batch)
		if err != nil {
			return err
		}
		diff, err := s.diffAgainstLatest(ctx, batch.Kind, rows)
		if err != nil {
			return err
		}
		diffJSON, err := json.Marshal(diff)
		if err != nil {
			return err
		}
		classIDs, err := s.ensureClasses(ctx, batch.Kind, rows)
		if err != nil {
			return err
		}
		if err := s.writeMemberships(ctx, batch, rows, classIDs); err != nil {
			return err
		}
		if _, err := s.batches.MarkEntriesCommitted(ctx, batch.ID); err != nil {
			return err
		}
		committed, err := s.batches.CommitBatch(ctx, batch.ID, diff, diffJSON)
		if err != nil {
			return err
		}
		result = PreviewResult{Batch: committed, Diff: diff}
		return nil
	})
	if err != nil {
		return PreviewResult{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, "admin.roster.commit", "roster_batch", result.Batch.ID,
		map[string]any{"kind": result.Batch.Kind, "total": result.Diff.Total,
			"added": result.Diff.Added, "updated": result.Diff.Updated,
			"unchanged": result.Diff.Unchanged})
	return result, nil
}

// loadRows rehydrates the batch's stored entries into domain rows.
func (s *RosterService) loadRows(ctx context.Context, batch RosterBatch) ([]domain.RosterRow, error) {
	entries, err := s.batches.ListEntries(ctx, batch.ID)
	if err != nil {
		return nil, err
	}
	rows := make([]domain.RosterRow, 0, len(entries))
	for _, entry := range entries {
		sourceRow := map[string]string{}
		if len(entry.SourceRow) > 0 {
			_ = json.Unmarshal(entry.SourceRow, &sourceRow)
		}
		rows = append(rows, domain.RosterRow{
			RowNo: entry.RowNo, StudentID: entry.StudentID, Name: entry.Name,
			College: entry.College, Major: entry.Major, ClassName: entry.ClassName,
			SourceRow: sourceRow,
		})
	}
	if len(rows) == 0 {
		return nil, domain.InvalidArgument("名单批次没有数据行")
	}
	return rows, nil
}

// ensureClasses creates/restores every class named in the roster and returns
// name -> class id (08 §2.4 #2: 建缺失班级，同名归档恢复).
func (s *RosterService) ensureClasses(ctx context.Context, kind string, rows []domain.RosterRow) (map[string]string, error) {
	classType := domain.ClassTypeAdmin
	if kind == domain.RosterKindElective {
		classType = domain.ClassTypeElective
	}
	ids := make(map[string]string, len(rows))
	for _, row := range rows {
		if _, done := ids[row.ClassName]; done {
			continue
		}
		id, err := s.ensureClass(ctx, classType, row)
		if err != nil {
			return nil, err
		}
		ids[row.ClassName] = id
	}
	return ids, nil
}

// ensureClass resolves one class name, restoring ARCHIVED rows.
func (s *RosterService) ensureClass(ctx context.Context, classType string, row domain.RosterRow) (string, error) {
	existing, found, err := s.classes.GetByTypeAndName(ctx, classType, row.ClassName)
	if err != nil {
		return "", err
	}
	if found {
		if existing.IsActive() {
			return existing.ID, nil
		}
		restored, err := s.classes.SetStatus(ctx, existing.ID, domain.ClassStatusActive)
		if err != nil {
			return "", err
		}
		return restored.ID, nil
	}
	id, err := newID()
	if err != nil {
		return "", err
	}
	created, err := s.classes.Create(ctx, domain.Class{
		ID: id, Type: classType, Name: row.ClassName, College: row.College, Major: row.Major,
	})
	if err != nil {
		return "", err
	}
	return created.ID, nil
}

// writeMemberships upserts memberships for roster students that already have a
// user account; students who have not claimed yet get theirs at claim time.
func (s *RosterService) writeMemberships(ctx context.Context, batch RosterBatch, rows []domain.RosterRow, classIDs map[string]string) error {
	students := make([]string, 0, len(rows))
	for _, row := range rows {
		students = append(students, row.StudentID)
	}
	users, err := s.iam.GetUsersByStudentIDs(ctx, students)
	if err != nil {
		return err
	}
	for _, row := range rows {
		userID, ok := users[row.StudentID]
		if !ok || userID == "" {
			continue
		}
		classID := classIDs[row.ClassName]
		if batch.Kind == domain.RosterKindElective {
			if err := s.members.UpsertElective(ctx, userID, classID, batch.ID); err != nil {
				return err
			}
			continue
		}
		if err := s.members.UpsertAdmin(ctx, userID, classID, batch.ID); err != nil {
			return err
		}
	}
	return nil
}
