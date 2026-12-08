package repo

// Export read adapter (08 §2.15): keyset pages over ojdata.submissions.
// No synthetic rows: the SELECT only returns persisted submission facts.

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
	ojdatarepo "jufe-algo/internal/ojdata/internal/repo/db"
)

// ExportSubmissionsPage returns one ascending page for one student.
func (r *Repo) ExportSubmissionsPage(ctx context.Context, userID string, query app.ExportQuery,
	after app.ExportCursor, limit int) ([]app.ExportRow, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, fmt.Errorf("ojdata: invalid export user id %q: %w", userID, err)
	}
	params := ojdatarepo.ExportSubmissionsPageParams{
		UserID: uid, FromAt: query.From, ToAt: query.To,
		Platforms: query.Platforms, OnlyAc: query.OnlyAC, PageSize: int32(limit),
	}
	if after.ID != "" {
		afterID, err := uuid.Parse(after.ID)
		if err != nil {
			return nil, fmt.Errorf("ojdata: invalid export cursor: %w", err)
		}
		afterAt := after.SubmittedAt
		params.AfterAt = &afterAt
		params.AfterID = &afterID
	}
	rows, err := r.queriesFor(ctx).ExportSubmissionsPage(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("ojdata: export submissions page: %w", err)
	}
	out := make([]app.ExportRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.ExportRow{
			ID: row.ID.String(), SubmittedAt: row.SubmittedAt, Platform: row.Platform,
			ProblemKey: row.ProblemKey, ProblemName: row.ProblemName, Verdict: row.Verdict,
		})
	}
	return out, nil
}

// CountExportSubmissions estimates the row count across every member in one query.
func (r *Repo) CountExportSubmissions(ctx context.Context, userIDs []string, query app.ExportQuery) (int64, error) {
	ids := make([]uuid.UUID, 0, len(userIDs))
	for _, raw := range userIDs {
		id, err := uuid.Parse(raw)
		if err != nil {
			return 0, fmt.Errorf("ojdata: invalid export member id %q: %w", raw, err)
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	count, err := r.queriesFor(ctx).CountExportSubmissions(ctx, ojdatarepo.CountExportSubmissionsParams{
		UserIds: ids, FromAt: query.From, ToAt: query.To,
		Platforms: query.Platforms, OnlyAc: query.OnlyAC,
	})
	if err != nil {
		return 0, fmt.Errorf("ojdata: count export submissions: %w", err)
	}
	return count, nil
}
