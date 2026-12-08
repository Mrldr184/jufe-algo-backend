package app

// Export read model (08 §2.15): the EXP domain streams real submission rows and
// never synthesizes them. This file is the only export-facing OJD surface; it
// reads ojdata.submissions directly because OJD owns the schema (ADR-007).

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// ExportQuery filters one export's real submission stream.
//
// Platforms are the stored UPPER_SNAKE values; nil/empty means all platforms.
// The [From, To) window follows the contract (from inclusive, to exclusive).
type ExportQuery struct {
	From      *time.Time
	To        *time.Time
	Platforms []string
	OnlyAC    bool
}

// ExportCursor is the keyset position of (submitted_at, id), ascending.
type ExportCursor struct {
	SubmittedAt time.Time
	ID          string
}

// ExportRow is one real submission row projected for the export file.
type ExportRow struct {
	ID          string
	SubmittedAt time.Time
	Platform    string
	ProblemKey  string
	ProblemName string
	Verdict     string
}

// ExportReadRepo is the persistence seam (implemented by internal/repo).
type ExportReadRepo interface {
	ExportSubmissionsPage(ctx context.Context, userID string, query ExportQuery, after ExportCursor, limit int) ([]ExportRow, error)
	CountExportSubmissions(ctx context.Context, userIDs []string, query ExportQuery) (int64, error)
}

// Export page limits: large enough to amortize round trips, small enough to
// bound one worker's memory while a ZIP member is deflated.
const (
	exportPageSizeDefault = 500
	exportPageSizeMax     = 2000
)

// ExportService serves the two read operations the EXP domain needs.
type ExportService struct {
	repo ExportReadRepo
}

// NewExportService wires the export read model.
func NewExportService(repo ExportReadRepo) *ExportService {
	return &ExportService{repo: repo}
}

// ExportPage returns one ascending page plus the cursor of its last row.
//
// The caller loops until a short page. A zero cursor starts from the beginning;
// an empty result also returns the zero cursor so callers can stop immediately.
func (s *ExportService) ExportPage(ctx context.Context, userID string, query ExportQuery,
	after ExportCursor, limit int) ([]ExportRow, ExportCursor, error) {
	if _, err := uuid.Parse(userID); err != nil {
		return nil, ExportCursor{}, fmt.Errorf("ojdata: invalid export user id %q: %w", userID, err)
	}
	if limit <= 0 || limit > exportPageSizeMax {
		limit = exportPageSizeDefault
	}
	normalized := query
	if len(normalized.Platforms) == 0 {
		normalized.Platforms = nil
	}
	rows, err := s.repo.ExportSubmissionsPage(ctx, userID, normalized, after, limit)
	if err != nil {
		return nil, ExportCursor{}, err
	}
	next := ExportCursor{}
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		next = ExportCursor{SubmittedAt: last.SubmittedAt, ID: last.ID}
	}
	return rows, next, nil
}

// CountExportRows estimates one export's row count before any file is written.
// An empty member list is a zero estimate, not an error (callers precheck it).
func (s *ExportService) CountExportRows(ctx context.Context, userIDs []string, query ExportQuery) (int64, error) {
	if len(userIDs) == 0 {
		return 0, nil
	}
	normalized := query
	if len(normalized.Platforms) == 0 {
		normalized.Platforms = nil
	}
	return s.repo.CountExportSubmissions(ctx, userIDs, normalized)
}
