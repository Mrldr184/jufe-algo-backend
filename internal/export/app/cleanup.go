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
// the job rows (07 §6). It first reclaims stale non-terminal jobs (W5-R10c).
// Safe to run repeatedly: missing files are not errors and file_path is cleared
// after the first successful removal.
//
// A reclaim failure is reported only after the expired sweep, so a stuck job can
// never block the file cleanup; the hourly River job retries the whole sweep.
func (s *Service) CleanupExpired(ctx context.Context) (int, error) {
	reclaimErr := s.reclaimStale(ctx)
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
	return deleted, reclaimErr
}

// FailStale reclaims QUEUED/RUNNING jobs stuck past the 2h execution guard
// (W5-R10c). Without it a crashed or killed worker leaves the row non-terminal
// forever, CountInFlight stays at 1 and the requester is pinned to 409.
//
// Each reclaimed job gets one export.job.failed audit row carrying errorCode=
// TIMEOUT; audit is best-effort (ADR-009) and never blocks the sweep.
func (s *Service) FailStale(ctx context.Context) (int, error) {
	reclaimed, err := s.deps.Repo.FailStaleJobs(ctx)
	if err != nil {
		return 0, fmt.Errorf("export: reclaim stale jobs: %w", err)
	}
	for i := range reclaimed {
		s.recordTimeoutAudit(ctx, reclaimed[i])
	}
	return len(reclaimed), nil
}

// reclaimStale runs the timeout reclaim and reports a failure without skipping
// the expired-artifact sweep that follows it.
func (s *Service) reclaimStale(ctx context.Context) error {
	reclaimed, err := s.FailStale(ctx)
	if err != nil {
		s.logger.WarnContext(ctx, "export: reclaim stale jobs failed", "error", err)
		return err
	}
	if reclaimed > 0 {
		s.logger.InfoContext(ctx, "export: stale jobs reclaimed", "count", reclaimed)
	}
	return nil
}

// recordTimeoutAudit is one system-actor export.job.failed row: only the job id
// and the stable code, never a file name or PII (08 §2.15-9).
func (s *Service) recordTimeoutAudit(ctx context.Context, job ReclaimedJob) {
	detail, err := json.Marshal(map[string]any{
		"jobId": job.ID.String(), "errorCode": string(domain.FailureTimeout),
	})
	if err != nil {
		return
	}
	s.audit(ctx, audit.Entry{
		Action: "export.job.failed", TargetType: "export_job", TargetID: job.ID.String(), Detail: detail,
	})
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
