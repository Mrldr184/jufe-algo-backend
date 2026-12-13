package app

// 服务端抓取与赛历抓取的端口（W3c-08/09/10）。
//
// 领域只依赖这里的窄接口：平台 fetcher（本域 internal/fetch、internal/calendar）、
// sync_states 仓储、OJD 的两个用例（ingest / 赛历 upsert）。实现与组装在
// internal/oji/sync_wiring.go；cmd/server 只把 River 适配器交进来。

import (
	"context"
	"strings"
	"time"

	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/oji/internal/calendar"
	"jufe-algo/internal/oji/internal/fetch"
)

// PlatformFetcher is one platform's server-side submission fetcher.
//
// Implementations: internal/oji/internal/fetch/{codeforces,atcoder}. NowCoder and
// LeetCode register here when their fetchers land (W3c-06/07); a platform without a
// registered fetcher is not a wiring error — the pipeline records a FAILED job with
// error_code=FETCHER_UNAVAILABLE so the gap stays visible in the admin job list.
type PlatformFetcher interface {
	Platform() string
	Fetch(ctx context.Context, req fetch.Request) (fetch.Batch, error)
}

// FetcherRegistry maps the stored platform code ("CODEFORCES") onto its fetcher.
type FetcherRegistry map[string]PlatformFetcher

// NewFetcherRegistry indexes fetchers by upper-cased platform code. The stored enum
// and the fetchers' PascalCase names differ only in case, so upper-casing is the
// whole mapping (07 §3.5 platform CHECK vs ojekit's canonical spelling).
func NewFetcherRegistry(fetchers ...PlatformFetcher) FetcherRegistry {
	registry := make(FetcherRegistry, len(fetchers))
	for _, fetcher := range fetchers {
		if fetcher == nil {
			continue
		}
		registry[strings.ToUpper(strings.TrimSpace(fetcher.Platform()))] = fetcher
	}
	return registry
}

// Lookup returns the fetcher for one stored platform code.
func (r FetcherRegistry) Lookup(platform string) (PlatformFetcher, bool) {
	fetcher, ok := r[strings.ToUpper(strings.TrimSpace(platform))]
	return fetcher, ok
}

// SyncStateStore is the oj.sync_states port used by the fetch pipeline.
type SyncStateStore interface {
	// GetAccount loads the binding (username + binding_version).
	GetAccount(ctx context.Context, userID, platform string) (Account, error)
	// GetAccountForUpdate locks the binding for the commit-time version guard.
	GetAccountForUpdate(ctx context.Context, userID, platform string) (Account, error)
	// GetState loads the sync summary (checkpoint / pending_full_sync / mode).
	GetState(ctx context.Context, userID, platform string) (SyncState, error)
	// ListAccounts returns the user's server-scrapable bindings (platform NULL jobs).
	ListAccounts(ctx context.Context, userID string) ([]Account, error)
	// MarkRunning records the start of one platform sync.
	MarkRunning(ctx context.Context, userID, platform string, at time.Time) error
	// MarkSucceeded advances the checkpoint and clears pending_full_sync.
	MarkSucceeded(ctx context.Context, userID, platform, checkpoint string, fetched int, at time.Time) error
	// MarkFailed keeps the old checkpoint, records a sanitized error and schedules the
	// next scheduled retry: nextRetryAt is the backoff instant (nil = no backoff yet),
	// needsRebind marks a permanent failure (the handle can never be fetched again) and
	// stops the scheduled scan until the user rebinds.
	MarkFailed(ctx context.Context, userID, platform, lastError string, nextRetryAt *time.Time, needsRebind bool, at time.Time) error
	// ListDue returns the accounts whose scheduled sync is due: dueBefore is the success
	// watermark, retryBefore the backoff watermark (state.next_retry_at must have passed).
	ListDue(ctx context.Context, dueBefore, retryBefore time.Time, limit int) ([]DueAccount, error)
}

// DueAccount is one binding whose scheduled (CRON) sync is due.
type DueAccount struct {
	UserID          string
	Platform        string
	Username        string
	BindingVersion  int
	PendingFullSync bool
	LastSuccessAt   *time.Time
}

// QueuedJobSource lists QUEUED jobs that lost their River job (rescan compensation).
type QueuedJobSource interface {
	ClaimQueuedWithoutRiver(ctx context.Context, limit int) ([]SyncJob, error)
}

// OJDIngest applies one fetched batch to the OJD read model (08 §2.5). Implemented by
// ojdata/app.IngestService: it opens/reuses the ambient transaction, so the pipeline's
// ingest + sync_states + job write commit together (08 §2.7-2).
type OJDIngest interface {
	Ingest(ctx context.Context, input ojdataapp.IngestInput) (ojdataapp.IngestResult, error)
}

// CalendarFetcher is one platform's contest-calendar reader (08 §2.16).
//
// Implementations: internal/oji/internal/calendar (CodeForces/AtCoder/LeetCode).
type CalendarFetcher interface {
	Platform() string
	Fetch(ctx context.Context) ([]calendar.Contest, error)
}

// CalendarSink upserts fetched calendar rows and never deletes them (08 §2.16-2).
// Implemented by ojdata/app.ContestService (it owns the ojdata schema).
type CalendarSink interface {
	UpsertCalendar(ctx context.Context, entries []ojdataapp.CalendarEntry) error
}
