package app

// Worker use cases: RunJob advances one queued job through the state machine and
// writes exactly one terminal audit row (success or failure) besides the create row.
//
// 08 §2.15 #2 order: CAS QUEUED->RUNNING (tx commits) -> generate files (zero file
// IO inside a transaction) -> CAS RUNNING->terminal (tx) -> audit. Any failure
// after RUNNING is recorded as FAILED with a stable error_code.

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/problem"
)

// workerPageSize bounds one OJD page while writing a file.
const workerPageSize = 500

// failureMessageMax bounds error_message (internal troubleshooting column).
const failureMessageMax = 500

// RunJob executes one export job. A job that is not QUEUED is skipped: a CAS loss
// means another worker owns it, and terminal jobs are never re-run.
func (s *Service) RunJob(ctx context.Context, jobID string) error {
	id, err := uuid.Parse(jobID)
	if err != nil {
		return fmt.Errorf("export: invalid job id %q: %w", jobID, err)
	}
	job, err := s.deps.Repo.Get(ctx, id)
	if err != nil {
		if boundary := problem.AsError(err); boundary != nil && boundary.Code == problem.NotFound {
			return nil
		}
		return err
	}
	if job.Status != domain.StatusQueued {
		return nil
	}
	started := s.deps.Clock.Now()
	advanced, err := s.deps.Repo.MarkRunning(ctx, id)
	if err != nil {
		return err
	}
	if !advanced {
		return nil
	}
	job.Status = domain.StatusRunning
	job.StartedAt = &started
	result, genErr := s.generate(ctx, job)
	if genErr != nil {
		s.failJob(ctx, job, genErr, started)
		return nil
	}
	advanced, err = s.deps.Repo.MarkSucceeded(ctx, id, result)
	if err != nil {
		return err
	}
	if !advanced {
		// Another worker won the terminal CAS; remove the duplicate artifact.
		_ = s.deps.Files.Delete(ctx, result.FilePath)
		return nil
	}
	s.recordTerminalAudit(ctx, job, result, started, "")
	return nil
}

// failJob records FAILED + the failure audit. It never masks the original error.
func (s *Service) failJob(ctx context.Context, job Job, genErr error, started time.Time) {
	s.logger.WarnContext(ctx, "export: job failed", "job_id", job.ID, "error", genErr)
	code := string(domain.FailureKindOf(genErr))
	message := "导出生成失败，请稍后重试。"
	if boundary := problem.AsError(genErr); boundary != nil && boundary.Detail != "" {
		message = boundary.Detail
	}
	if len(message) > failureMessageMax {
		message = message[:failureMessageMax]
	}
	advanced, err := s.deps.Repo.MarkFailed(ctx, job.ID, code, message)
	if err != nil || !advanced {
		s.logger.WarnContext(ctx, "export: mark failed skipped",
			"job_id", job.ID, "advanced", advanced, "error", err)
		return
	}
	s.recordTerminalAudit(ctx, job, JobResult{}, started, code)
}

// recordTerminalAudit is the C2/C3 audit point from the W5 audit matrix; detail
// only carries counts and the duration, never file contents (08 §2.15 #9).
func (s *Service) recordTerminalAudit(ctx context.Context, job Job, result JobResult,
	started time.Time, failureCode string) {
	detail := map[string]any{
		"jobId":      job.ID.String(),
		"durationMs": s.deps.Clock.Now().Sub(started).Milliseconds(),
	}
	action := "export.job.succeed"
	if failureCode != "" {
		action = "export.job.failed"
		detail["errorCode"] = failureCode
	} else {
		detail["rows"] = result.Rows
		detail["students"] = result.Students
		detail["bytes"] = result.Bytes
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return
	}
	s.audit(ctx, audit.Entry{
		Action: action, TargetType: "export_job", TargetID: job.ID.String(), Detail: raw,
	})
}
