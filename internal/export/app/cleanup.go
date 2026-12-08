package app

// EXP cleanup and account-deletion hooks (08 §2.15 #4, §2.18).
//
// File IO is never performed inside a database transaction: CleanupExpired runs
// in its own job, while IAM's account deletion calls DeleteUserData (DB-only,
// ambient tx) and registers DeleteUserFiles as an AfterCommit hook.

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/platform/audit"
)

// cleanupBatch bounds one expired-jobs sweep.
const cleanupBatch = 200

// CleanupExpired deletes expired artifacts and, 30 days after the file window,
// the job rows (07 §6). Safe to run repeatedly: missing files are not errors and
// file_path is cleared after the first successful removal.
func (s *Service) CleanupExpired(ctx context.Context) (int, error) {
	jobs, err := s.deps.Repo.ListExpired(ctx, cleanupBatch)
	if err != nil {
		return 0, fmt.Errorf("export: list expired jobs: %w", err)
	}
	now := s.deps.Clock.Now()
	deleted := 0
	for i := range jobs {
		job := jobs[i]
		if job.FilePath != "" {
			if err := s.deps.Files.Delete(ctx, job.FilePath); err != nil {
				s.logger.WarnContext(ctx, "export: delete expired file failed",
					"job_id", job.ID, "error", err)
				continue
			}
			if err := s.deps.Repo.ClearFilePath(ctx, job.ID); err != nil {
				return deleted, err
			}
		}
		if !domain.RetentionElapsed(job.ExpiresAt, now) {
			continue
		}
		removed, err := s.deps.Repo.Delete(ctx, job.ID)
		if err != nil {
			return deleted, err
		}
		if removed {
			deleted++
		}
	}
	if deleted > 0 {
		s.recordCleanupAudit(ctx, deleted)
	}
	return deleted, nil
}

// DeleteUserData is IAM's DB-only Purger: it removes the requester's job rows in
// the caller's transaction and never touches the filesystem (08 §2.18 #2).
func (s *Service) DeleteUserData(ctx context.Context, userID string) error {
	id, err := uuid.Parse(userID)
	if err != nil {
		return fmt.Errorf("export: purge invalid user id %q: %w", userID, err)
	}
	if _, err := s.deps.Repo.DeleteByRequester(ctx, id); err != nil {
		return fmt.Errorf("export: purge export jobs: %w", err)
	}
	return nil
}

// DeleteUserFiles is IAM's AfterCommit FilePurger: it removes EXPORT_DIR/<user>
// and is idempotent (a missing directory is success).
func (s *Service) DeleteUserFiles(ctx context.Context, userID string) error {
	if s.deps.Files == nil {
		return fmt.Errorf("export: file store is not configured")
	}
	if err := s.deps.Files.DeleteUserDir(ctx, userID); err != nil {
		return fmt.Errorf("export: purge user export files: %w", err)
	}
	return nil
}

// recordCleanupAudit records one system action for a non-empty sweep; the entry
// carries only the count (no file names or paths).
func (s *Service) recordCleanupAudit(ctx context.Context, deleted int) {
	detail, err := json.Marshal(map[string]any{"deleted": deleted})
	if err != nil {
		return
	}
	s.audit(ctx, audit.Entry{
		Action: "export.job.cleanup", TargetType: "export_job", Detail: detail,
	})
}
