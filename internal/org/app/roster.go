package app

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/org/internal/parser"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/tx"
)

// RosterService is the roster import use case (《班级与名单》).
//
// One upload writes everything at once: parse the whole file, validate every row,
// then in one transaction ensure the named classes, write org.students row by row,
// project already-claimed users into org.memberships and record one import log.
// There is no preview/commit step and no partially written file.
type RosterService struct {
	placement *PlacementService
	classes   ClassRepo
	imports   RosterImportRepo
	iam       IAMReader
	names     NameSyncer
	tx        tx.Runner
	clock     clock.Clock
	audit     audit.Writer
	logger    *slog.Logger
}

// NewRosterService wires the roster import use case.
func NewRosterService(placement *PlacementService, classes ClassRepo, imports RosterImportRepo,
	iam IAMReader, names NameSyncer, tx tx.Runner, clk clock.Clock, writer audit.Writer, logger *slog.Logger) *RosterService {
	return &RosterService{placement: placement, classes: classes, imports: imports, iam: iam,
		names: names, tx: tx, clock: clk, audit: writer, logger: logger}
}

// ImportInput is the upload payload.
//
// The uploader is not part of the payload: uploaded_by is always the
// authenticated operator (actor.ID), never a caller-supplied placeholder.
type ImportInput struct {
	Kind     string
	Source   string // TEMPLATE (default) or JWC
	FileName string
	Data     []byte
}

// ImportResult carries the import log row written for this upload.
type ImportResult struct {
	Import RosterImport
}

// ListImports returns one keyset page of import logs (admin list).
func (s *RosterService) ListImports(ctx context.Context, filter RosterImportFilter) ([]RosterImport, error) {
	if filter.Kind != "" {
		kind, err := domain.ValidateRosterKind(filter.Kind)
		if err != nil {
			return nil, err
		}
		filter.Kind = kind
	}
	if filter.Status != "" {
		status, err := domain.ValidateRosterImportStatus(filter.Status)
		if err != nil {
			return nil, err
		}
		filter.Status = status
	}
	// The HTTP boundary caps the client limit at 1..100 and asks for one extra
	// lookahead row (limit+1 <= 101) to decide has_more; reject anything wider.
	if filter.Limit <= 0 || filter.Limit > 101 {
		return nil, domain.InvalidArgument("limit 必须在 1..100")
	}
	return s.imports.List(ctx, filter)
}

// Import 按 source 选择文件布局（TEMPLATE：平台模板；JWC：教务处导出的班级名册），
// 解析并校验整份文件后，在一个事务里写入学生、班级、成员归属和导入日志。
//
// 解析或行校验失败时留一条 FAILED 导入日志（error_message 带文件名与行号，仅后台可见）
// 并返回 400/422，不写任何学生；请求在进入导入前就被拒绝的（403、413、415、缺少 file
// 字段）不写日志。
func (s *RosterService) Import(ctx context.Context, actor authz.Principal, in ImportInput) (ImportResult, error) {
	kind, err := domain.ValidateRosterKind(in.Kind)
	if err != nil {
		return ImportResult{}, err
	}
	source, err := domain.ValidateRosterSource(in.Source)
	if err != nil {
		return ImportResult{}, err
	}
	// A file field with zero bytes is still an upload attempt and must show up in
	// the admin's failure list. A request without a file field never reaches this
	// use case: the HTTP boundary answers 400 before opening a transaction.
	if len(in.Data) == 0 {
		cause := domain.InvalidArgument("名单文件为空")
		if archiveErr := s.archiveFailed(ctx, actor, kind, in.FileName, cause); archiveErr != nil {
			return ImportResult{}, archiveErr
		}
		return ImportResult{}, cause
	}
	parserForSource, err := parser.For(source)
	if err != nil {
		return ImportResult{}, err
	}
	rows, err := parserForSource.Parse(kind, in.FileName, in.Data)
	if err != nil {
		// An unsupported extension is a request-level rejection (415), not an
		// import attempt: it leaves no FAILED log, like 413 and 403.
		var mediaTypeErr *parser.UnsupportedMediaTypeError
		if errors.As(err, &mediaTypeErr) {
			return ImportResult{}, err
		}
		if archiveErr := s.archiveFailed(ctx, actor, kind, in.FileName, err); archiveErr != nil {
			return ImportResult{}, archiveErr
		}
		return ImportResult{}, err
	}
	result, err := s.importInTx(ctx, actor, kind, in.FileName, rows)
	if err != nil {
		return ImportResult{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, "admin.roster.import", "roster_import", result.Import.ID,
		map[string]any{"kind": kind, "total": result.Import.TotalRows,
			"inserted": result.Import.InsertedRows, "updated": result.Import.UpdatedRows,
			"unchanged": result.Import.UnchangedRows})
	return result, nil
}

// importInTx writes classes, students, memberships and the log in one transaction.
func (s *RosterService) importInTx(ctx context.Context, actor authz.Principal, kind, fileName string, rows []domain.RosterRow) (ImportResult, error) {
	var result ImportResult
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.imports.AcquireLock(ctx); err != nil {
			return err
		}
		classIDs, err := s.ensureClasses(ctx, kind, rows)
		if err != nil {
			return err
		}
		counts, err := s.writeStudents(ctx, kind, rows, classIDs)
		if err != nil {
			return err
		}
		users, err := s.writeMemberships(ctx, kind, rows, classIDs)
		if err != nil {
			return err
		}
		if kind == domain.RosterKindAdmin {
			if err := s.syncNames(ctx, rows, users); err != nil {
				return err
			}
		}
		id, err := newID()
		if err != nil {
			return err
		}
		logged, err := s.imports.Create(ctx, RosterImport{
			ID: id, Kind: kind, FileName: fileName, TotalRows: len(rows),
			InsertedRows: counts.inserted, UpdatedRows: counts.updated, UnchangedRows: counts.unchanged,
			Status: domain.RosterImportStatusSucceeded, UploadedBy: actor.UserID,
		})
		if err != nil {
			return err
		}
		result.Import = logged
		return nil
	})
	return result, err
}

// importCounts is one successful upload's outcome totals.
type importCounts struct {
	inserted  int
	updated   int
	unchanged int
}

// writeStudents writes every row through PlacementService and counts outcomes.
func (s *RosterService) writeStudents(ctx context.Context, kind string, rows []domain.RosterRow, classIDs map[string]string) (importCounts, error) {
	var counts importCounts
	for _, row := range rows {
		outcome, err := s.upsertStudent(ctx, kind, row, classIDs[row.ClassName])
		if err != nil {
			return counts, err
		}
		switch outcome {
		case RowInserted:
			counts.inserted++
		case RowUpdated:
			counts.updated++
		default:
			counts.unchanged++
		}
	}
	return counts, nil
}

func (s *RosterService) upsertStudent(ctx context.Context, kind string, row domain.RosterRow, classID string) (UpsertOutcome, error) {
	if kind == domain.RosterKindElective {
		return s.placement.UpsertElectiveStudent(ctx, row, classID)
	}
	return s.placement.UpsertAdminStudent(ctx, row, classID)
}

// writeMemberships projects roster students that already have an account onto
// org.memberships. Students who have not claimed yet get their row at claim time.
//
// It returns the student_id -> user_id map so the ADMIN branch can reuse it for
// the name projection instead of querying IAM again.
func (s *RosterService) writeMemberships(ctx context.Context, kind string, rows []domain.RosterRow, classIDs map[string]string) (map[string]string, error) {
	studentIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		studentIDs = append(studentIDs, row.StudentID)
	}
	users, err := s.iam.GetUsersByStudentIDs(ctx, studentIDs)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		userID := users[row.StudentID]
		if userID == "" {
			continue
		}
		classID := classIDs[row.ClassName]
		if kind == domain.RosterKindElective {
			if err := s.placement.SetElectiveClass(ctx, userID, classID); err != nil {
				return nil, err
			}
			continue
		}
		if err := s.placement.SetAdminClass(ctx, userID, classID); err != nil {
			return nil, err
		}
	}
	return users, nil
}

// syncNames pushes ADMIN roster names onto claimed accounts in the same
// transaction (《班级与名单》：姓名以 ADMIN 名单为准；ELECTIVE 不改姓名).
func (s *RosterService) syncNames(ctx context.Context, rows []domain.RosterRow, users map[string]string) error {
	if s.names == nil || len(users) == 0 {
		return nil
	}
	updates := make(map[string]string, len(rows))
	for _, row := range rows {
		userID := users[row.StudentID]
		if userID == "" {
			continue
		}
		updates[userID] = row.Name
	}
	if len(updates) == 0 {
		return nil
	}
	return s.names.SyncNamesFromRoster(ctx, updates)
}

// ensureClasses creates/restores every class named in the roster and returns
// name -> class id (《班级与名单》: create missing classes, revive an ARCHIVED same-name one).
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

// archiveFailed records an upload that failed parsing/validation as a FAILED
// import log. A write failure here is a real server error: the caller must
// surface 500 INTERNAL instead of hiding the outage behind the original 4xx
// (《班级与名单》 #4).
func (s *RosterService) archiveFailed(ctx context.Context, actor authz.Principal, kind, fileName string, cause error) error {
	id, err := newID()
	if err != nil {
		s.logArchiveFailure(err, fileName)
		return problem.ErrInternal("导入失败，失败记录也没能保存，请稍后重试。")
	}
	message := cause.Error()
	if fileName != "" && !strings.Contains(message, fileName) {
		message = "文件 " + fileName + "：" + message
	}
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		_, createErr := s.imports.Create(ctx, RosterImport{
			ID: id, Kind: kind, FileName: fileName,
			Status: domain.RosterImportStatusFailed, ErrorMessage: message, UploadedBy: actor.UserID,
		})
		return createErr
	})
	if err != nil {
		s.logArchiveFailure(err, fileName)
		return problem.ErrInternal("导入失败，失败记录也没能保存，请稍后重试。")
	}
	detail := map[string]any{"kind": kind}
	if code, ok := domain.CodeOf(cause); ok {
		detail["error_code"] = code
	}
	writeAudit(ctx, s.logger, s.audit, actor, "admin.roster.import_failed", "roster_import", id, detail)
	return nil
}

func (s *RosterService) logArchiveFailure(err error, fileName string) {
	if s.logger != nil {
		s.logger.Error("无法记录失败的名单导入", "error", err, "file_name", fileName)
	}
}
