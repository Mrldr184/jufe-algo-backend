package repo

// Contest calendar repository: read/upsert only (rows are never deleted).

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"jufe-algo/internal/ojdata/app"
	ojdatarepo "jufe-algo/internal/ojdata/internal/repo/db"
)

// ── calendar ─────────────────────────────────────────────────────────

// ListCalendar returns the keyset page in C0 order: the not-finished bucket by
// (start_at, platform, external id) ascending, then the finished bucket by the
// same triple descending. snapshot drives the bucket and phase filter.
func (r *Repo) ListCalendar(ctx context.Context, query app.CalendarQuery, snapshot time.Time) ([]app.CalendarEntry, error) {
	params := ojdatarepo.ListCalendarParams{FromAt: query.From.UTC(), ToAt: query.To.UTC(),
		Platform: optionalText(query.Platform), Phase: optionalText(query.Phase),
		NowAt: snapshot.UTC(), RowLimit: int32(query.Limit)}
	if query.After != nil {
		startAt := query.After.StartAt.UTC()
		params.CursorStartAt = &startAt
		params.CursorPlatform = pgtype.Text{String: query.After.Platform, Valid: true}
		params.CursorExternalID = pgtype.Text{String: query.After.ExternalID, Valid: true}
		params.CursorFinished = pgtype.Bool{Bool: query.After.Finished, Valid: true}
	}
	rows, err := r.queriesFor(ctx).ListCalendar(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("ojdata: list calendar: %w", err)
	}
	out := make([]app.CalendarEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, calendarEntryFromRow(row))
	}
	return out, nil
}

// UpsertCalendarEntry inserts or updates one calendar row (never deletes).
func (r *Repo) UpsertCalendarEntry(ctx context.Context, entry app.CalendarEntry, now time.Time) error {
	id, err := uuid.Parse(entry.ID)
	if err != nil {
		id = uuid.Nil
		if generated, genErr := uuid.NewV7(); genErr == nil {
			id = generated
		}
	}
	if err := r.queriesFor(ctx).UpsertCalendarEntry(ctx, ojdatarepo.UpsertCalendarEntryParams{
		ID: id, Platform: entry.Platform, ExternalContestID: entry.ExternalContestID,
		Title: entry.Title, Url: entry.URL, StartAt: entry.StartAt.UTC(),
		DurationSeconds: entry.DurationSeconds, EndAt: entry.EndAt.UTC(),
		RuleType: entry.RuleType, Kind: entry.Kind, Source: entry.Source, NowAt: now.UTC(),
	}); err != nil {
		return fmt.Errorf("ojdata: upsert calendar: %w", err)
	}
	return nil
}

func calendarEntryFromRow(row ojdatarepo.ListCalendarRow) app.CalendarEntry {
	return app.CalendarEntry{ID: row.ID.String(), Platform: row.Platform,
		ExternalContestID: row.ExternalContestID, Title: row.Title, URL: row.Url,
		StartAt: row.StartAt, DurationSeconds: row.DurationSeconds, EndAt: row.EndAt,
		RuleType: row.RuleType, Kind: row.Kind, Source: row.Source, LastSeenAt: row.LastSeenAt}
}

func timeOrNil(value any) *time.Time {
	if typed, ok := value.(time.Time); ok {
		utc := typed.UTC()
		return &utc
	}
	return nil
}

func uuidText(value *uuid.UUID) *string {
	if value == nil {
		return nil
	}
	text := value.String()
	return &text
}

func uuidValue(value uuid.UUID) *string {
	text := value.String()
	return &text
}

func uuidStrings(ids []uuid.UUID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, id.String())
	}
	return out
}

func textOrNilPtr(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}
	text := value.String
	return &text
}

func emptyToNil(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func int4Ptr(value pgtype.Int4) *int32 {
	if !value.Valid {
		return nil
	}
	out := value.Int32
	return &out
}
