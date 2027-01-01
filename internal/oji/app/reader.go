package app

import (
	"context"
	"time"
)

// Cross-domain read port: TASK renders the task page's「数据同步至」watermark from
// OJI's sync state (《任务》), and OJD decides PlatformRow.Bound from OJI's
// binding relation (statistics/platforms). OJI owns oj.sync_states and
// oj.platform_accounts; no other domain reads the oj schema directly
// (ADR-007/ADR-019), so this Reader is the only seam. IAM reads the public
// platform+username projection for the user-profile page.

// SyncWatermarkReader is the repo-side aggregate port (one bounded SQL query).
type SyncWatermarkReader interface {
	// GlobalLastSuccessAt returns MAX(oj.sync_states.last_success_at).
	GlobalLastSuccessAt(ctx context.Context) (*time.Time, error)
}

// BoundPlatformReader is the repo-side binding port.
type BoundPlatformReader interface {
	// ListBoundPlatforms returns the platforms where the user has a syncable
	// account — a server-side binding or a live browser-plugin authorization —
	// ordered by platform.
	ListBoundPlatforms(ctx context.Context, userID string) ([]string, error)
}

// AccountHandle is one public OJ account of a user profile: only the platform
// and handle needed to link to the platform user page (server binding or the
// account recorded on an effective plugin authorization).
type AccountHandle struct {
	Platform string
	Username string
}

// AccountHandleReader is the repo-side binding-handle port (one bounded query).
type AccountHandleReader interface {
	ListAccountHandles(ctx context.Context, userID string) ([]AccountHandle, error)
}

// Reader is OJI's cross-domain read surface. It is a real named type (not an alias)
// so the composition root can hand it to another domain's port explicitly.
type Reader struct {
	states  SyncWatermarkReader
	bound   BoundPlatformReader
	handles AccountHandleReader
}

// NewReader builds the cross-domain reader around the oj repositories.
func NewReader(states SyncWatermarkReader, bound BoundPlatformReader, handles AccountHandleReader) *Reader {
	return &Reader{states: states, bound: bound, handles: handles}
}

// GlobalLastSuccessAt returns the site-wide last successful sync instant across
// both ingestion paths (server scrapes and plugin pushes), or nil when neither has
// ever succeeded (the task page then omits data_synced_at rather than showing a
// null). A nil reader (tests) also reports nil.
func (r *Reader) GlobalLastSuccessAt(ctx context.Context) (*time.Time, error) {
	if r == nil || r.states == nil {
		return nil, nil
	}
	return r.states.GlobalLastSuccessAt(ctx)
}

// ListBoundPlatforms returns the user's bound platform codes (upper-snake, the
// same spelling OJD stores). A nil reader reports no bindings so tests without
// OJI still compile; production always wires the real reader.
func (r *Reader) ListBoundPlatforms(ctx context.Context, userID string) ([]string, error) {
	if r == nil || r.bound == nil {
		return nil, nil
	}
	return r.bound.ListBoundPlatforms(ctx, userID)
}

// ListAccountHandles returns the user's bound OJ accounts ordered by platform.
// A nil reader reports no bindings so tests without OJI still compile;
// production always wires the real reader.
func (r *Reader) ListAccountHandles(ctx context.Context, userID string) ([]AccountHandle, error) {
	if r == nil || r.handles == nil {
		return nil, nil
	}
	return r.handles.ListAccountHandles(ctx, userID)
}

// ReportBinding is one platform's eligible bound-member count in the current state.
type ReportBinding struct {
	Platform     string
	BoundMembers int64
}

// ReportOJIState is OJI's current-state binding snapshot.
type ReportOJIState struct {
	Bindings []ReportBinding
}

// ReportOJIWindow is OJI's windowed activity projection.
type ReportOJIWindow struct {
	SyncJobsCreated, SyncJobsSucceeded, SyncJobsFailed int64
	PluginRunsStarted, PluginRunsFailed                int64
	BindingsTouched                                    int64
}

type ReportStore interface {
	ReportOJIState(ctx context.Context, eligibleUserIDs []string, now time.Time) (ReportOJIState, error)
	ReportOJIWindow(ctx context.Context, eligibleUserIDs []string, from, to time.Time) (ReportOJIWindow, error)
}

// ReportService exposes OJI's read-only period-report sources to the ADM orchestrator.
type ReportService struct{ store ReportStore }

func NewReportService(store ReportStore) *ReportService { return &ReportService{store: store} }

func (s *ReportService) ReportOJIState(ctx context.Context, eligibleUserIDs []string, now time.Time) (ReportOJIState, error) {
	return s.store.ReportOJIState(ctx, eligibleUserIDs, now)
}

func (s *ReportService) ReportOJIWindow(ctx context.Context, eligibleUserIDs []string, from, to time.Time) (ReportOJIWindow, error) {
	return s.store.ReportOJIWindow(ctx, eligibleUserIDs, from, to)
}
