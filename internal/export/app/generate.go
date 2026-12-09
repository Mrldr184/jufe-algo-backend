package app

// File generation for one job (08 §2.15 #6/#8):
//   USER  -> one CSV/TXT file named 学号-姓名.ext;
//   CLASS -> one ZIP containing exactly one file per member, each named
//            学号-姓名.ext / username-name.ext / user-<id>.ext.
//
// Rows come only from OJD's real submission stream (零假行). A member with zero
// submissions still gets a BOM + header file, so the file count equals the
// member count. Files are streamed to a temp file and renamed (never memory ZIP).

import (
	"context"
	"io"
	"path"
	"path/filepath"
	"time"

	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/export/internal/filefmt"
	"jufe-algo/internal/ojkit"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/studentid"
)

// generate resolves members again (worker double precheck) and writes the artifact.
func (s *Service) generate(ctx context.Context, job Job) (JobResult, error) {
	members, students, scopeName, err := s.resolveJobTarget(ctx, job)
	if err != nil {
		return JobResult{}, err
	}
	if err := domain.CheckStudents(students); err != nil {
		return JobResult{}, err
	}
	if s.deps.Identities == nil {
		return JobResult{}, problem.ErrInternal("导出身份读取端口未接线。")
	}
	identities, err := s.deps.Identities.GetExportIdentities(ctx, members)
	if err != nil {
		return JobResult{}, err
	}
	query := queryFromOptions(job.Options)
	estimate, err := s.deps.Submissions.CountExportRows(ctx, members, query)
	if err != nil {
		return JobResult{}, err
	}
	if err := domain.CheckRows(estimate); err != nil {
		return JobResult{}, err
	}
	jobDir := JobRelDir(job.RequesterID, job.ID)
	if job.PackageFormat == domain.PackageSingleFile {
		return s.generateSingle(ctx, job, members[0], identities, query, jobDir)
	}
	return s.generateZip(ctx, job, members, identities, query, jobDir, scopeName)
}

// resolveJobTarget re-resolves the member set at execution time (08 §2.15 #2).
//
// TEAM/TASK are re-read through their owner readers: a dissolved team or a task
// that no longer allows export fails with TARGET_UNAVAILABLE (rule error), while
// an ARCHIVED task is exported from the frozen snapshot through TaskMembers
// (08 §2.11-4). An unknown target kind keeps the historical UNSUPPORTED_TARGET.
func (s *Service) resolveJobTarget(ctx context.Context, job Job) ([]string, int, string, error) {
	switch job.TargetType {
	case domain.TargetUser:
		member := job.RequesterID
		if job.TargetID != nil {
			member = *job.TargetID
		}
		return []string{member.String()}, 1, "", nil
	case domain.TargetClass:
		if job.TargetID == nil {
			return nil, 0, "", domain.ErrTargetIDRequired()
		}
		brief, err := s.classBrief(ctx, *job.TargetID)
		if err != nil {
			return nil, 0, "", err
		}
		if s.deps.Org == nil {
			return nil, 0, "", problem.ErrInternal("组织读取端口未接线。")
		}
		members, err := s.deps.Org.ListClassMembers(ctx, brief.ID, brief.Type)
		if err != nil {
			return nil, 0, "", err
		}
		return members, len(members), brief.Name, nil
	case domain.TargetTeam:
		if job.TargetID == nil {
			return nil, 0, "", domain.ErrTargetGone()
		}
		if s.deps.Team == nil {
			return nil, 0, "", domain.ErrTargetUnavailable()
		}
		members, name, err := s.teamScope(ctx, *job.TargetID)
		if err != nil {
			return nil, 0, "", workerScopeError(err)
		}
		return members, len(members), name, nil
	case domain.TargetTask:
		if job.TargetID == nil {
			return nil, 0, "", domain.ErrTargetGone()
		}
		if s.deps.Task == nil {
			return nil, 0, "", domain.ErrTargetUnavailable()
		}
		members, name, err := s.taskScope(ctx, *job.TargetID)
		if err != nil {
			return nil, 0, "", workerScopeError(err)
		}
		return members, len(members), name, nil
	default:
		return nil, 0, "", domain.ErrTargetUnavailable()
	}
}

// workerScopeError converts a create-style 403 (missing/invisible/ineligible
// target) into the worker's stable TARGET_UNAVAILABLE classification. Other
// errors (DB faults) stay INTERNAL and are never masked.
func workerScopeError(err error) error {
	if boundary := problem.AsError(err); boundary != nil && boundary.Code == problem.PermissionDenied {
		return domain.ErrTargetGone()
	}
	return err
}

// generateSingle writes the USER single file.
func (s *Service) generateSingle(ctx context.Context, job Job, memberID string,
	identities map[string]ExportIdentity, query ExportQuery, jobDir string) (JobResult, error) {
	rows, err := s.loadRows(ctx, memberID, query)
	if err != nil {
		return JobResult{}, err
	}
	identity, found := identities[memberID]
	rel := path.Join(jobDir, memberFilename(memberID, identity, found, job.Format.Extension()))
	size, err := s.writeSingle(ctx, rel, rows, job.Format)
	if err != nil {
		return JobResult{}, err
	}
	return JobResult{Rows: int64(len(rows)), Students: 1, Bytes: size, FilePath: rel}, nil
}

// generateZip writes one ZIP entry per member, streaming each member's rows.
func (s *Service) generateZip(ctx context.Context, job Job, members []string,
	identities map[string]ExportIdentity, query ExportQuery, jobDir, scopeName string) (JobResult, error) {
	location := s.location()
	entries := make([]filefmt.ZipEntry, 0, len(members))
	total := int64(0)
	for _, member := range members {
		rows, err := s.loadRows(ctx, member, query)
		if err != nil {
			return JobResult{}, err
		}
		total += int64(len(rows))
		if err := domain.CheckRows(total); err != nil {
			return JobResult{}, err
		}
		identity, ok := identities[member]
		name := memberFilename(member, identity, ok, job.Format.Extension())
		memberRows := rows
		format := job.Format
		entries = append(entries, filefmt.ZipEntry{
			Name: name,
			Write: func(w io.Writer) error {
				return writeRows(w, format, memberRows, location)
			},
		})
	}
	dirAbs, err := s.deps.Files.Path(jobDir)
	if err != nil {
		return JobResult{}, err
	}
	zipName := filefmt.ZipName(scopeName, s.deps.Clock.Now().In(location))
	target, size, err := filefmt.WriteZipAtomic(dirAbs, zipName, entries, 0o600)
	if err != nil {
		return JobResult{}, err
	}
	return JobResult{
		Rows: total, Students: len(members), Bytes: size,
		FilePath: path.Join(jobDir, filepath.Base(target)),
	}, nil
}

// loadRows drains every ascending page for one member (bounded by MaxRows+1).
func (s *Service) loadRows(ctx context.Context, memberID string, query ExportQuery) ([]filefmt.Row, error) {
	if s.deps.Submissions == nil {
		return nil, problem.ErrInternal("提交读取端口未接线。")
	}
	rows := make([]filefmt.Row, 0, workerPageSize)
	after := ExportCursor{}
	for {
		page, next, err := s.deps.Submissions.ExportPage(ctx, memberID, query, after, workerPageSize)
		if err != nil {
			return nil, err
		}
		for i := range page {
			rows = append(rows, fileRow(page[i]))
		}
		if int64(len(rows)) > domain.MaxRows {
			return nil, domain.ErrTooLarge()
		}
		if len(page) < workerPageSize {
			return rows, nil
		}
		after = next
	}
}

// writeSingle streams rows into the export store atomically.
func (s *Service) writeSingle(ctx context.Context, rel string, rows []filefmt.Row, format domain.Format) (int64, error) {
	location := s.location()
	reader, writer := io.Pipe()
	writerErr := make(chan error, 1)
	go func() {
		err := writeRows(writer, format, rows, location)
		_ = writer.CloseWithError(err)
		writerErr <- err
	}()
	size, writeErr := s.deps.Files.Write(ctx, rel, reader)
	// Unblock the writer even when the store stopped reading (cancelled request).
	_ = reader.Close()
	if err := <-writerErr; err != nil {
		return 0, err
	}
	return size, writeErr
}

// writeRows dispatches to the filefmt pure core (BOM + fixed 6 columns).
func writeRows(w io.Writer, format domain.Format, rows []filefmt.Row, location *time.Location) error {
	if format == domain.FormatTXT {
		return filefmt.WriteTXT(w, rows, location)
	}
	return filefmt.WriteCSV(w, rows, location)
}

// fileRow maps one real submission row onto the fixed six columns.
func fileRow(row ExportRow) filefmt.Row {
	return filefmt.Row{
		SubmittedAt: row.SubmittedAt, Platform: row.Platform, ProblemKey: row.ProblemKey,
		ProblemName: row.ProblemName, ProblemURL: problemURL(row), Verdict: row.Verdict,
	}
}

// problemURL rebuilds the canonical problem link from (platform, key); an
// unsure link stays empty (ojkit never guesses, 08 §2.15 #6).
func problemURL(row ExportRow) string {
	platform, ok := ojkit.PlatformOf(row.Platform)
	if !ok {
		return ""
	}
	link, ok := ojkit.URL(platform, row.ProblemKey)
	if !ok {
		return ""
	}
	return link
}

// memberFilename builds 学号-姓名.ext: 10-digit student id first, then its
// 7-digit form, then username, then user-<id> (08 §2.15 #8).
func memberFilename(memberID string, identity ExportIdentity, found bool, ext string) string {
	if !found {
		return "user-" + memberID + "." + ext
	}
	student10 := ""
	if identity.StudentID != nil {
		student10 = *identity.StudentID
	}
	student7 := ""
	if student10 != "" {
		if derived, err := studentid.StudentID7(student10); err == nil {
			student7 = derived
		}
	}
	return filefmt.Filename(student10, student7, identity.Name, identity.Username, ext)
}
