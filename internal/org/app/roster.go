package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"

	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/org/internal/parser"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
)

// RosterService is the roster import use case (W2-10/W2-11/W2-12).
type RosterService struct {
	batches RosterRepo
	classes ClassRepo
	members MembershipRepo
	iam     IAMReader
	tx      TxRunner
	clock   clock.Clock
	audit   audit.Writer
	logger  *slog.Logger
}

// NewRosterService wires the roster use case.
func NewRosterService(batches RosterRepo, classes ClassRepo, members MembershipRepo, iam IAMReader, tx TxRunner, clk clock.Clock, writer audit.Writer, logger *slog.Logger) *RosterService {
	return &RosterService{batches: batches, classes: classes, members: members, iam: iam, tx: tx, clock: clk, audit: writer, logger: logger}
}

// PreviewInput is the upload payload.
//
// The uploader is not part of the payload: uploaded_by is always the
// authenticated operator (actor.ID), never a caller-supplied placeholder.
type PreviewInput struct {
	Kind     string
	FileName string
	Data     []byte
}

// PreviewResult is the batch plus the freshly computed diff.
type PreviewResult struct {
	Batch RosterBatch
	Diff  domain.DiffSummary
}

// GetBatch returns one batch by id (details page / commit response).
func (s *RosterService) GetBatch(ctx context.Context, batchID string) (RosterBatch, error) {
	return s.batches.GetBatch(ctx, batchID)
}

// ListBatches returns one keyset page of roster batches (admin list).
func (s *RosterService) ListBatches(ctx context.Context, filter BatchFilter) ([]RosterBatch, error) {
	if filter.Kind != "" {
		kind, err := domain.ValidateRosterKind(filter.Kind)
		if err != nil {
			return nil, err
		}
		filter.Kind = kind
	}
	if filter.Limit <= 0 || filter.Limit > 101 {
		return nil, domain.InvalidArgument("limit 必须在 1..100")
	}
	return s.batches.ListBatches(ctx, filter)
}

// Preview parses the file, diffs against each student's latest committed entry
// and stores a PREVIEWED batch (08 §2.4 #1).
//
// A parse/validation failure leaves a FAILED batch (no entries, no diff) so the
// admin "failed imports" surface can observe it (08 §3 PREVIEWED→FAILED;
// enums.yaml RosterBatchStatus FAILED=解析/校验失败; 附录 J A01). The request
// still answers 422 with file+line: the archive is an audit trail, not a
// half-written import (08 §2.4 整批失败不半写).
func (s *RosterService) Preview(ctx context.Context, actor Actor, in PreviewInput) (PreviewResult, error) {
	kind, err := domain.ValidateRosterKind(in.Kind)
	if err != nil {
		return PreviewResult{}, err
	}
	rows, err := parser.Parse(kind, in.FileName, in.Data)
	if err != nil {
		s.archiveFailedBatch(ctx, actor, kind, in, err)
		return PreviewResult{}, err
	}
	sha := sha256Hex(in.Data)
	var result PreviewResult
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		if _, found, err := s.batches.FindBatchBySHA(ctx, kind, sha); err != nil {
			return err
		} else if found {
			return domain.AlreadyExists("相同内容的名单文件已导入过")
		}
		diff, err := s.diffAgainstLatest(ctx, kind, rows)
		if err != nil {
			return err
		}
		batchID, err := newID()
		if err != nil {
			return err
		}
		diffJSON, err := json.Marshal(diff)
		if err != nil {
			return err
		}
		batch, err := s.batches.CreateBatch(ctx, RosterBatch{
			ID: batchID, Kind: kind, FileName: in.FileName, FileSizeBytes: int64(len(in.Data)),
			FileSHA256: sha, Status: "PREVIEWED", TotalRows: diff.Total,
			AddedRows: diff.Added, UpdatedRows: diff.Updated, UnchangedRows: diff.Unchanged,
			Diff: diffJSON, UploadedBy: actor.ID,
		})
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := createEntry(ctx, s.batches, batch.ID, row); err != nil {
				return err
			}
		}
		result = PreviewResult{Batch: batch, Diff: diff}
		return nil
	})
	if err != nil {
		return PreviewResult{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, "admin.roster.preview", "roster_batch", result.Batch.ID,
		map[string]any{"kind": kind, "total": result.Diff.Total, "added": result.Diff.Added,
			"updated": result.Diff.Updated, "unchanged": result.Diff.Unchanged})
	return result, nil
}

// archiveFailedBatch records an upload that failed parsing/validation as a FAILED
// roster batch. The state machine is PREVIEWED→FAILED (08 §3) and the row keeps
// the file metadata, so GET /api/roster-imports?status=FAILED is meaningful.
//
// Best effort: the caller must return the original validation error (422) even
// if this archive write fails; a DB outage is logged, never turned into a 500
// that hides the user's real problem. No entries/diff are written.
func (s *RosterService) archiveFailedBatch(ctx context.Context, actor Actor, kind string, in PreviewInput, cause error) {
	id, err := newID()
	if err != nil {
		s.logArchiveFailure(err, in.FileName)
		return
	}
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		batch, err := s.batches.CreateBatch(ctx, RosterBatch{
			ID: id, Kind: kind, FileName: in.FileName,
			FileSizeBytes: int64(len(in.Data)), FileSHA256: sha256Hex(in.Data),
			UploadedBy: actor.ID,
		})
		if err != nil {
			return err
		}
		return s.batches.MarkFailed(ctx, batch.ID)
	})
	if err != nil {
		s.logArchiveFailure(err, in.FileName)
		return
	}
	detail := map[string]any{"kind": kind}
	if code, ok := domain.CodeOf(cause); ok {
		detail["error_code"] = code
	}
	writeAudit(ctx, s.logger, s.audit, actor, "admin.roster.preview_failed", "roster_batch", id, detail)
}

func (s *RosterService) logArchiveFailure(err error, fileName string) {
	if s.logger != nil {
		s.logger.Error("无法记录失败的名单批次", "error", err, "file_name", fileName)
	}
}

// diffAgainstLatest compares rows with the latest committed entry of the same kind.
func (s *RosterService) diffAgainstLatest(ctx context.Context, kind string, rows []domain.RosterRow) (domain.DiffSummary, error) {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.StudentID)
	}
	entries, err := s.batches.LatestCommitted(ctx, ids)
	if err != nil {
		return domain.DiffSummary{}, err
	}
	previous := make(map[string]domain.RosterEntry, len(entries))
	for _, entry := range entries {
		if entry.Kind != kind {
			continue
		}
		if _, exists := previous[entry.StudentID]; exists {
			continue
		}
		previous[entry.StudentID] = domain.RosterEntry{
			StudentID: entry.StudentID, Name: entry.Name, College: entry.College,
			Major: entry.Major, ClassName: entry.ClassName,
		}
	}
	return domain.ComputeDiff(rows, previous), nil
}

func createEntry(ctx context.Context, batches RosterRepo, batchID string, row domain.RosterRow) error {
	id, err := newID()
	if err != nil {
		return err
	}
	sourceRow, err := json.Marshal(row.SourceRow)
	if err != nil {
		return err
	}
	return batches.CreateEntry(ctx, RosterEntry{
		ID: id, BatchID: batchID, RowNo: row.RowNo, StudentID: row.StudentID,
		Name: row.Name, College: row.College, Major: row.Major,
		ClassName: row.ClassName, SourceRow: sourceRow,
	})
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
