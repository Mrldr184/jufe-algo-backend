package app

// Unified OJ sync overview (《数据从哪里来》/《用户与登录》）.
//
// One authoritative read model for the whole OJ binding page: six catalogued platforms in
// canonical order, each with channel, effective binding state, account/authorization
// summaries, a unified sync summary, failure text and the actions the backend allows.
// The service has no per-platform queries: the store loads a complete snapshot in a
// constant number of bulk queries and OJD supplies submission counts through a port
// (OJI never reads the ojdata schema directly).

import (
	"context"
	"time"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
)

// OverviewState is one oj.sync_states row as read for the overview.
type OverviewState struct {
	Platform        string
	Status          string
	PendingFullSync bool
	NeedsRebind     bool
	LastSuccessAt   *time.Time
	LastStartedAt   *time.Time
	LastFinishedAt  *time.Time
	LastError       *string
}

// OverviewJob is the latest platform-scoped oj.sync_jobs row of one platform.
type OverviewJob struct {
	Platform     string
	Status       string
	ErrorCode    *string
	ErrorMessage *string
	CreatedAt    time.Time
	StartedAt    *time.Time
	FinishedAt   *time.Time
}

// OverviewRun is the latest oj.plugin_sync_runs row of one platform joined with its
// session facts (status/expires_at are nil when the session row is gone).
type OverviewRun struct {
	Platform         string
	AuthorizationID  string
	Status           string
	CompletionReason *string
	StartedAt        time.Time
	FinishedAt       *time.Time
	SessionStatus    *string
	SessionExpiresAt *time.Time
}

// OverviewSnapshot is the complete read fact set of one user. Every slice/map is a
// bulk read; nothing here requires a per-platform query.
type OverviewSnapshot struct {
	Accounts        []Account
	Authorizations  []PluginAuthorization
	States          []OverviewState
	LatestJobs      []OverviewJob
	LatestRuns      []OverviewRun
	PluginSuccessAt map[string]time.Time
}

// SyncOverviewStore is the bulk read port (one repeatable-read transaction).
type SyncOverviewStore interface {
	Load(ctx context.Context, userID string) (OverviewSnapshot, error)
}

// SyncOverviewView is the contract-level overview payload.
type SyncOverviewView struct {
	Items       []domain.OverviewRow
	BoundCount  int
	TotalCount  int
	GeneratedAt time.Time
}

// SyncOverviewService assembles the unified overview for the calling user.
type SyncOverviewService struct {
	store  SyncOverviewStore
	counts PlatformSubmissionCounter
	clock  clock.Clock
}

// NewSyncOverviewService builds the overview use case. counts may be nil only in unit
// tests (treated as all-zero); production wiring always injects OJD's counter.
func NewSyncOverviewService(store SyncOverviewStore, counts PlatformSubmissionCounter, clk clock.Clock) *SyncOverviewService {
	if clk == nil {
		clk = clock.System{}
	}
	return &SyncOverviewService{store: store, counts: counts, clock: clk}
}

// Overview returns the caller's six-platform unified view. Teachers are denied (403)
// through the same OJAccountBindSync policy as every other binding operation.
func (s *SyncOverviewService) Overview(ctx context.Context, actor authz.Principal) (SyncOverviewView, error) {
	if actor.UserID == "" {
		return SyncOverviewView{}, problem.ErrUnauthenticated("请先登录。")
	}
	if err := authz.Authorize(actor, authz.OJAccountBindSync, authz.Attrs{OwnerID: actor.UserID}); err != nil {
		return SyncOverviewView{}, err
	}
	snapshot, err := s.store.Load(ctx, actor.UserID)
	if err != nil {
		return SyncOverviewView{}, err
	}
	counts, err := s.submissionCounts(ctx, actor.UserID)
	if err != nil {
		return SyncOverviewView{}, err
	}
	now := s.clock.Now()
	return assembleOverview(snapshot, counts, now), nil
}

func (s *SyncOverviewService) submissionCounts(ctx context.Context, userID string) (map[string]int64, error) {
	if s.counts == nil {
		return map[string]int64{}, nil
	}
	return s.counts.PlatformSubmissionCounts(ctx, userID)
}

// assembleOverview indexes the bulk snapshot once and projects all catalogue platforms.
func assembleOverview(snapshot OverviewSnapshot, counts map[string]int64, now time.Time) SyncOverviewView {
	accounts := indexOverviewAccounts(snapshot.Accounts)
	states := indexOverviewStates(snapshot.States)
	jobs := indexOverviewJobs(snapshot.LatestJobs)
	runs := indexOverviewRuns(snapshot.LatestRuns)
	auths := groupAuthorizations(snapshot.Authorizations)
	specs := ojcatalog.All()
	view := SyncOverviewView{
		Items:      make([]domain.OverviewRow, 0, len(specs)),
		TotalCount: len(specs), GeneratedAt: now,
	}
	for _, spec := range specs {
		facts := domain.OverviewFacts{
			Account: accounts[spec.Code], Authorizations: auths[spec.Code],
			State: states[spec.Code], Job: jobs[spec.Code], LatestRun: runs[spec.Code],
			SubmissionCount: counts[spec.Code],
		}
		if at, ok := snapshot.PluginSuccessAt[spec.Code]; ok {
			atCopy := at
			facts.PluginSuccessAt = &atCopy
		}
		row := domain.ProjectOverviewPlatform(spec, facts, now)
		if row.Bound {
			view.BoundCount++
		}
		view.Items = append(view.Items, row)
	}
	return view
}

func indexOverviewAccounts(rows []Account) map[string]*domain.AccountSummary {
	out := make(map[string]*domain.AccountSummary, len(rows))
	for index := range rows {
		account := rows[index]
		out[account.Platform] = &domain.AccountSummary{
			ID: account.ID, Username: account.Username, BoundAt: account.BoundAt,
		}
	}
	return out
}

func indexOverviewStates(rows []OverviewState) map[string]*domain.SyncStateSummary {
	out := make(map[string]*domain.SyncStateSummary, len(rows))
	for index := range rows {
		row := rows[index]
		out[row.Platform] = &domain.SyncStateSummary{
			Status: row.Status, PendingFullSync: row.PendingFullSync, NeedsRebind: row.NeedsRebind,
			LastSuccessAt: row.LastSuccessAt, LastStartedAt: row.LastStartedAt,
			LastFinishedAt: row.LastFinishedAt, LastError: row.LastError,
		}
	}
	return out
}

func indexOverviewJobs(rows []OverviewJob) map[string]*domain.SyncJobSummary {
	out := make(map[string]*domain.SyncJobSummary, len(rows))
	for index := range rows {
		row := rows[index]
		out[row.Platform] = &domain.SyncJobSummary{
			Status: row.Status, ErrorCode: row.ErrorCode, ErrorMessage: row.ErrorMessage,
			CreatedAt: row.CreatedAt, StartedAt: row.StartedAt, FinishedAt: row.FinishedAt,
		}
	}
	return out
}

func indexOverviewRuns(rows []OverviewRun) map[string]*domain.PluginRunSummary {
	out := make(map[string]*domain.PluginRunSummary, len(rows))
	for index := range rows {
		row := rows[index]
		out[row.Platform] = &domain.PluginRunSummary{
			AuthorizationID: row.AuthorizationID,
			Status:          row.Status, CompletionReason: row.CompletionReason,
			StartedAt: row.StartedAt, FinishedAt: row.FinishedAt,
			SessionStatus: row.SessionStatus, SessionExpiresAt: row.SessionExpiresAt,
		}
	}
	return out
}

func groupAuthorizations(rows []PluginAuthorization) map[string][]domain.PluginAuthorization {
	out := make(map[string][]domain.PluginAuthorization, len(ojcatalog.PluginCodes()))
	for _, row := range rows {
		out[row.Platform] = append(out[row.Platform], row)
	}
	return out
}
