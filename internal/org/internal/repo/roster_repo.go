package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"jufe-algo/internal/org/app"
	"jufe-algo/internal/org/internal/domain"
	orgrepo "jufe-algo/internal/org/internal/repo/db"
)

// RosterRepo implements app.RosterRepo on roster_batches/roster_entries.
type RosterRepo struct {
	src func(context.Context) orgrepo.DBTX
}

// NewRosterRepo binds the repo to a query source (pool or ambient tx).
func NewRosterRepo(src func(context.Context) orgrepo.DBTX) *RosterRepo {
	return &RosterRepo{src: src}
}

// q returns queries bound to the pool or the ambient transaction.
func (r *RosterRepo) q(ctx context.Context) *orgrepo.Queries {
	return orgrepo.New(r.src(ctx))
}

// CreateBatch inserts a PREVIEWED batch.
func (r *RosterRepo) CreateBatch(ctx context.Context, batch app.RosterBatch) (app.RosterBatch, error) {
	id, err := parseUUID(batch.ID)
	if err != nil {
		return app.RosterBatch{}, err
	}
	uploadedBy, err := parseUUID(batch.UploadedBy)
	if err != nil {
		return app.RosterBatch{}, err
	}
	row, err := r.q(ctx).CreateRosterBatch(ctx, orgrepo.CreateRosterBatchParams{
		ID: id, Kind: batch.Kind, FileName: batch.FileName, FileSizeBytes: batch.FileSizeBytes,
		FileSha256: batch.FileSHA256, TotalRows: int32(batch.TotalRows),
		AddedRows: int32(batch.AddedRows), UpdatedRows: int32(batch.UpdatedRows),
		UnchangedRows: int32(batch.UnchangedRows), Diff: batch.Diff, UploadedBy: uploadedBy,
	})
	if err != nil {
		return app.RosterBatch{}, mapError(err, "create roster batch")
	}
	return toBatch(row), nil
}

// GetBatch loads a batch by id.
func (r *RosterRepo) GetBatch(ctx context.Context, id string) (app.RosterBatch, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return app.RosterBatch{}, err
	}
	row, err := r.q(ctx).GetRosterBatch(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return app.RosterBatch{}, domain.NotFound("名单批次不存在")
	}
	if err != nil {
		return app.RosterBatch{}, fmt.Errorf("org: get roster batch: %w", err)
	}
	return toBatch(row), nil
}

// LockBatch selects the batch FOR UPDATE (commit CAS serialization).
func (r *RosterRepo) LockBatch(ctx context.Context, id string) (app.RosterBatch, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return app.RosterBatch{}, err
	}
	row, err := r.q(ctx).GetRosterBatchForUpdate(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return app.RosterBatch{}, domain.NotFound("名单批次不存在")
	}
	if err != nil {
		return app.RosterBatch{}, fmt.Errorf("org: lock roster batch: %w", err)
	}
	return toBatch(row), nil
}

// FindBatchBySHA finds a duplicate upload (same kind+sha256).
func (r *RosterRepo) FindBatchBySHA(ctx context.Context, kind, sha string) (app.RosterBatch, bool, error) {
	row, err := r.q(ctx).GetRosterBatchBySHA(ctx, orgrepo.GetRosterBatchBySHAParams{Kind: kind, FileSha256: sha})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.RosterBatch{}, false, nil
	}
	if err != nil {
		return app.RosterBatch{}, false, fmt.Errorf("org: find roster batch by sha: %w", err)
	}
	return toBatch(row), true, nil
}

// UpdatePreview rewrites the preview counts/diff.
func (r *RosterRepo) UpdatePreview(ctx context.Context, id string, counts domain.DiffSummary, diff []byte) error {
	uid, err := parseUUID(id)
	if err != nil {
		return err
	}
	return mapError(r.q(ctx).UpdateRosterBatchPreview(ctx, orgrepo.UpdateRosterBatchPreviewParams{
		ID: uid, TotalRows: int32(counts.Total), AddedRows: int32(counts.Added),
		UpdatedRows: int32(counts.Updated), UnchangedRows: int32(counts.Unchanged), Diff: diff,
	}), "update roster preview")
}

// CommitBatch performs the CAS PREVIEWED -> COMMITTED transition.
func (r *RosterRepo) CommitBatch(ctx context.Context, id string, counts domain.DiffSummary, diff []byte) (app.RosterBatch, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return app.RosterBatch{}, err
	}
	row, err := r.q(ctx).CommitRosterBatch(ctx, orgrepo.CommitRosterBatchParams{
		ID: uid, TotalRows: int32(counts.Total), AddedRows: int32(counts.Added),
		UpdatedRows: int32(counts.Updated), UnchangedRows: int32(counts.Unchanged), Diff: diff,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// CAS 未命中 = 状态已变（并发提交/非 PREVIEWED），按状态冲突回答
		// 409 FAILED_PRECONDITION（08 §0；private.yaml#patchRosterImport）。
		return app.RosterBatch{}, domain.FailedPrecondition("名单批次已提交或状态不允许提交")
	}
	if err != nil {
		return app.RosterBatch{}, mapError(err, "commit roster batch")
	}
	return toBatch(row), nil
}

// MarkFailed records a failed batch upload.
func (r *RosterRepo) MarkFailed(ctx context.Context, id string) error {
	uid, err := parseUUID(id)
	if err != nil {
		return err
	}
	return mapError(r.q(ctx).MarkRosterBatchFailed(ctx, uid), "mark roster batch failed")
}

// CreateEntry inserts one roster line.
func (r *RosterRepo) CreateEntry(ctx context.Context, entry app.RosterEntry) error {
	id, err := parseUUID(entry.ID)
	if err != nil {
		return err
	}
	batchID, err := parseUUID(entry.BatchID)
	if err != nil {
		return err
	}
	return mapError(r.q(ctx).CreateRosterEntry(ctx, orgrepo.CreateRosterEntryParams{
		ID: id, BatchID: batchID, RowNo: int32(entry.RowNo), StudentID: entry.StudentID,
		Name: entry.Name, College: entry.College, Major: entry.Major,
		ClassName: entry.ClassName, SourceRow: entry.SourceRow,
	}), "create roster entry")
}

// MarkEntriesCommitted stamps committed_at on the batch's entries.
func (r *RosterRepo) MarkEntriesCommitted(ctx context.Context, batchID string) (int64, error) {
	uid, err := parseUUID(batchID)
	if err != nil {
		return 0, err
	}
	n, err := r.q(ctx).MarkRosterEntriesCommitted(ctx, uid)
	return n, mapError(err, "mark roster entries committed")
}

// ListEntries returns the batch's rows ordered by row_no.
func (r *RosterRepo) ListEntries(ctx context.Context, batchID string) ([]app.RosterEntry, error) {
	uid, err := parseUUID(batchID)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListRosterEntries(ctx, uid)
	if err != nil {
		return nil, fmt.Errorf("org: list roster entries: %w", err)
	}
	out := make([]app.RosterEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.RosterEntry{
			ID: uuidString(row.ID), BatchID: uuidString(row.BatchID), RowNo: int(row.RowNo),
			StudentID: row.StudentID, Name: row.Name, College: row.College, Major: row.Major,
			ClassName: row.ClassName, SourceRow: row.SourceRow,
		})
	}
	return out, nil
}

// ListBatches returns one keyset page of roster batches (newest first).
func (r *RosterRepo) ListBatches(ctx context.Context, filter app.BatchFilter) ([]app.RosterBatch, error) {
	params := orgrepo.ListRosterBatchesParams{
		Kind:            optionalText(filter.Kind),
		Status:          optionalText(filter.Status),
		BeforeCreatedAt: filter.BeforeCreatedAt,
		PageSize:        int32(filter.Limit),
	}
	if filter.BeforeID != "" {
		beforeID, err := parseUUID(filter.BeforeID)
		if err != nil {
			return nil, err
		}
		params.BeforeID = &beforeID
	}
	rows, err := r.q(ctx).ListRosterBatches(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("org: list roster batches: %w", err)
	}
	out := make([]app.RosterBatch, 0, len(rows))
	for _, row := range rows {
		out = append(out, toBatch(row))
	}
	return out, nil
}

// LatestCommitted returns the latest committed entry per (student, kind).
func (r *RosterRepo) LatestCommitted(ctx context.Context, studentIDs []string) ([]app.CommittedEntry, error) {
	rows, err := r.q(ctx).ListLatestCommittedEntries(ctx, studentIDs)
	if err != nil {
		return nil, fmt.Errorf("org: latest committed entries: %w", err)
	}
	out := make([]app.CommittedEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.CommittedEntry{
			StudentID: row.StudentID, Name: row.Name, College: row.College,
			Major: row.Major, ClassName: row.ClassName, Kind: row.Kind,
			BatchID: uuidString(row.BatchID),
		})
	}
	return out, nil
}

// LatestCommittedForStudent returns per-kind latest committed entries for one student.
func (r *RosterRepo) LatestCommittedForStudent(ctx context.Context, studentID string) ([]app.CommittedEntry, error) {
	rows, err := r.q(ctx).ListLatestCommittedEntriesForStudent(ctx, studentID)
	if err != nil {
		return nil, fmt.Errorf("org: latest committed entry: %w", err)
	}
	out := make([]app.CommittedEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.CommittedEntry{
			StudentID: row.StudentID, Name: row.Name, ClassName: row.ClassName, Kind: row.Kind,
			BatchID: uuidString(row.BatchID),
		})
	}
	return out, nil
}

func toBatch(row orgrepo.OrgRosterBatch) app.RosterBatch {
	return app.RosterBatch{
		ID: uuidString(row.ID), Kind: row.Kind, FileName: row.FileName,
		FileSizeBytes: row.FileSizeBytes, FileSHA256: row.FileSha256, Status: row.Status,
		TotalRows: int(row.TotalRows), AddedRows: int(row.AddedRows),
		UpdatedRows: int(row.UpdatedRows), UnchangedRows: int(row.UnchangedRows),
		Diff: row.Diff, UploadedBy: uuidString(row.UploadedBy),
		CreatedAt: row.CreatedAt, CommittedAt: row.CommittedAt,
	}
}

// app.RosterRepo assertion.
var _ app.RosterRepo = (*RosterRepo)(nil)
