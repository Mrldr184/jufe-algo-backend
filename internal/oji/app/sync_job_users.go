package app

// 同步作业的用户身份与姓名/用户名筛选（跨域只读走 IAM 的 app.Reader）。

import (
	"context"
	"fmt"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// maxSyncJobUserCandidates bounds how many users one name/username keyword may
// resolve to. A broader keyword is rejected instead of silently hiding jobs.
const maxSyncJobUserCandidates = 200

// normalizeCreateInput applies the default target, authorization and enum
// normalization shared by every create path.
func normalizeCreateInput(actor authz.Principal, input *CreateSyncJobInput) (string, *string, error) {
	// An omitted target means "my own account" (the HTTP handler always resolves it).
	if input.UserID == "" {
		input.UserID = actor.UserID
	}
	if err := authorizeCreate(actor, *input); err != nil {
		return "", nil, err
	}
	kind := domain.NormalizeJobKind(input.Kind)
	if err := domain.ValidateJobKind(kind); err != nil {
		return "", nil, err
	}
	platform := domain.NormalizePlatformPtr(input.Platform)
	if err := domain.ValidateJobPlatform(platform); err != nil {
		return "", nil, err
	}
	return kind, platform, nil
}

// enrichCreatedJob attaches identity after commit; an IAM hiccup must not turn
// a queued job into a failed create response, so it degrades to empty names.
func (s *SyncJobService) enrichCreatedJob(ctx context.Context, result CreateResult) CreateResult {
	enriched, err := s.enrichJob(ctx, result.Job)
	if err != nil {
		s.logger.WarnContext(ctx, "oji: resolve sync job user failed",
			"job_id", result.Job.ID, "err", err)
		return result
	}
	result.Job = enriched
	return result
}

// prepareListFilter validates the keyword/status and applies the caller's scope.
func prepareListFilter(actor authz.Principal, filter SyncJobFilter) (SyncJobFilter, error) {
	if filter.Limit < 1 || filter.Limit > 100 {
		return SyncJobFilter{}, problem.ErrInvalid("limit 必须在 1..100 之间。")
	}
	if filter.UserKeyword != nil {
		keyword, err := domain.NormalizeSyncJobUserQuery(*filter.UserKeyword)
		if err != nil {
			return SyncJobFilter{}, err
		}
		if keyword == "" {
			filter.UserKeyword = nil
		} else {
			filter.UserKeyword = &keyword
		}
	}
	switch {
	case filter.UserID != nil && *filter.UserID != actor.UserID:
		if err := authz.Authorize(actor, authz.OJAccountManageOther, authz.Attrs{}); err != nil {
			return SyncJobFilter{}, err
		}
	case filter.UserID == nil && filter.UserKeyword == nil && actor.Role != authz.RoleAdmin:
		self := actor.UserID
		filter.UserID = &self
	}
	if filter.Status != nil {
		status := *filter.Status
		if err := domain.ValidateJobStatus(status); err != nil {
			return SyncJobFilter{}, err
		}
		filter.Status = &status
	}
	return filter, nil
}

// resolveUserKeyword turns a name/username keyword into candidate user ids via
// IAM's read port. Matching more than the cap is ambiguous input, not a silent
// truncation: the caller must narrow the keyword.
func (s *SyncJobService) resolveUserKeyword(ctx context.Context, keyword string) ([]string, error) {
	if s.users == nil {
		return nil, problem.ErrUnavailable("用户读取端口未接线。")
	}
	summaries, err := s.users.SearchUsers(ctx, keyword, maxSyncJobUserCandidates+1)
	if err != nil {
		return nil, fmt.Errorf("oji: resolve sync job user filter: %w", err)
	}
	if len(summaries) > maxSyncJobUserCandidates {
		return nil, problem.ErrInvalid("匹配到的用户过多，请输入更完整的姓名或用户名。")
	}
	ids := make([]string, 0, len(summaries))
	for _, summary := range summaries {
		ids = append(ids, summary.ID)
	}
	return ids, nil
}

// keepOnly returns id when present in candidates, otherwise an empty slice.
func keepOnly(candidates []string, id string) []string {
	for _, candidate := range candidates {
		if candidate == id {
			return []string{id}
		}
	}
	return []string{}
}

// enrichJob resolves one job's user display fields.
func (s *SyncJobService) enrichJob(ctx context.Context, job SyncJob) (SyncJob, error) {
	jobs := []SyncJob{job}
	if err := s.enrichUsers(ctx, jobs); err != nil {
		return SyncJob{}, err
	}
	return jobs[0], nil
}

// enrichUsers fills Username/Name with one batched IAM read (never per row).
// Unknown or soft-deleted users stay empty strings so the UUID remains usable.
func (s *SyncJobService) enrichUsers(ctx context.Context, jobs []SyncJob) error {
	if s.users == nil || len(jobs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(jobs))
	ids := make([]string, 0, len(jobs))
	for _, job := range jobs {
		if job.UserID == "" {
			continue
		}
		if _, ok := seen[job.UserID]; ok {
			continue
		}
		seen[job.UserID] = struct{}{}
		ids = append(ids, job.UserID)
	}
	if len(ids) == 0 {
		return nil
	}
	summaries, err := s.users.GetUsersByIDs(ctx, ids)
	if err != nil {
		return fmt.Errorf("oji: resolve sync job users: %w", err)
	}
	byID := make(map[string]iamapp.UserSummary, len(summaries))
	for _, summary := range summaries {
		byID[summary.ID] = summary
	}
	for i := range jobs {
		if summary, ok := byID[jobs[i].UserID]; ok {
			jobs[i].Username, jobs[i].Name = summary.Username, summary.Name
		} else {
			jobs[i].Username, jobs[i].Name = "", ""
		}
	}
	return nil
}
