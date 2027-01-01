package app

// List/Get/Download use cases (《导出》 #3): only the requester can read or
// download a job; a non-owner is always 404 (no existence leak).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// maxListLimit is the shared pagination contract's upper bound (《接口怎么走》 #5).
const maxListLimit = 100

// List returns the requester's jobs, newest first, one keyset page at a time.
func (s *Service) List(ctx context.Context, actor authz.Principal, before *Cursor, limit int) (JobPage, error) {
	callerID, err := actor.UserUUID()
	if err != nil {
		return JobPage{}, err
	}
	if limit < 1 || limit > maxListLimit {
		return JobPage{}, problem.ErrInvalid("limit 必须在 1..100 之间。")
	}
	jobs, err := s.deps.Repo.ListByRequester(ctx, callerID, before, limit+1)
	if err != nil {
		return JobPage{}, err
	}
	now := s.deps.Clock.Now()
	page := JobPage{Items: make([]View, 0, limit)}
	for i := range jobs {
		if i == limit {
			break
		}
		page.Items = append(page.Items, s.view(jobs[i], now))
	}
	if len(jobs) > limit && len(page.Items) > 0 {
		last := page.Items[len(page.Items)-1].Job
		page.Next = &Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	return page, nil
}

// Get returns one owned job (used for polling and for idempotent replay).
func (s *Service) Get(ctx context.Context, actor authz.Principal, jobID uuid.UUID) (View, error) {
	callerID, err := actor.UserUUID()
	if err != nil {
		return View{}, err
	}
	job, err := s.ownedJob(ctx, callerID, jobID)
	if err != nil {
		return View{}, err
	}
	return s.view(job, s.deps.Clock.Now()), nil
}

// Download validates ownership, state and expiry and returns the artifact metadata.
func (s *Service) Download(ctx context.Context, actor authz.Principal, jobID uuid.UUID) (Download, error) {
	requester, err := actor.UserUUID()
	if err != nil {
		return Download{}, err
	}
	job, err := s.ownedJob(ctx, requester, jobID)
	if err != nil {
		return Download{}, err
	}
	if err := domain.DownloadPrecondition(job.Status, job.ExpiresAt, s.deps.Clock.Now()); err != nil {
		return Download{}, err
	}
	if job.FilePath == "" {
		return Download{}, domain.ErrExpired()
	}
	stat, err := s.deps.Files.Stat(job.FilePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Download{}, domain.ErrExpired()
		}
		return Download{}, err
	}
	return Download{
		Job: job, Path: job.FilePath, Filename: filepath.Base(filepath.FromSlash(job.FilePath)),
		ContentType: job.PackageFormat.ContentType(job.Format),
		Size:        stat.Size, ModTime: stat.ModTime, ETag: jobETag(job),
	}, nil
}

// ownedJob loads a job and hides both "missing" and "not yours" behind 404.
func (s *Service) ownedJob(ctx context.Context, requester, jobID uuid.UUID) (Job, error) {
	job, err := s.deps.Repo.Get(ctx, jobID)
	if err != nil {
		return Job{}, err
	}
	if !domain.OwnedBy(requester, job.RequesterID) {
		return Job{}, domain.ErrNotFound()
	}
	return job, nil
}

// OpenArtifact opens one stored artifact for the HTTP download response.
func (s *Service) OpenArtifact(rel string) (*os.File, error) {
	return s.deps.Files.Open(rel)
}

// ArtifactPath resolves one stored artifact to its absolute path (tests/ops).
func (s *Service) ArtifactPath(rel string) (string, error) {
	return s.deps.Files.Path(rel)
}

// jobETag is a strong validator derived from the immutable job identity plus the
// finished artifact's size and finish instant: a regenerated file always has a
// new job id, so two different bodies can never share this value.
func jobETag(job Job) string {
	finished := ""
	if job.FinishedAt != nil {
		finished = job.FinishedAt.UTC().Format(time.RFC3339Nano)
	}
	raw := job.ID.String() + "|" + strconv.FormatInt(job.Bytes, 10) + "|" + finished
	sum := sha256.Sum256([]byte(raw))
	return `"sha256-` + hex.EncodeToString(sum[:8]) + `"`
}
