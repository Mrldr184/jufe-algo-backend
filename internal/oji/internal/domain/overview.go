package domain

// Unified OJ sync overview projection (《数据从哪里来》/《用户与登录》).
//
// Pure rules only: every input is a fact already read from the oj schema or OJD; the
// caller injects "now" so expiry/revocation boundaries are deterministic and the same
// EffectiveAuthorizationStatus / EffectiveBound rules drive the overview, the bound
// relation used by statistics and onboarding, and the action list rendered by the UI.

import (
	"time"

	"jufe-algo/internal/ojcatalog"
)

// Binding states (OjBindingState).
const (
	BindingUnbound       = "UNBOUND"
	BindingBound         = "BOUND"
	BindingAuthPending   = "AUTH_PENDING"
	BindingAuthExpired   = "AUTH_EXPIRED"
	BindingAuthRevoked   = "AUTH_REVOKED"
	BindingLegacyAccount = "LEGACY_ACCOUNT"
)

// Unified sync summary statuses (OjSyncStatus).
const (
	OverviewSyncNever     = "NEVER"
	OverviewSyncQueued    = "QUEUED"
	OverviewSyncRunning   = "RUNNING"
	OverviewSyncSucceeded = "SUCCEEDED"
	OverviewSyncFailed    = "FAILED"
)

// Actions (OjSyncAction), already ordered for display by the backend.
const (
	ActionViewSync            = "VIEW_SYNC"
	ActionManageAuthorization = "MANAGE_AUTHORIZATION"
	ActionUnbind              = "UNBIND"
	ActionRebindAccount       = "REBIND_ACCOUNT"
	ActionBindAccount         = "BIND_ACCOUNT"
	ActionPluginGuide         = "PLUGIN_GUIDE"
)

// Plugin completion/failure reasons emitted by the read projection.
const (
	PluginFailureRevoked = "revoked"
	PluginFailureExpired = "expired"
)

// AccountSummary is the minimal platform_accounts projection.
type AccountSummary struct {
	ID       string
	Username string
	BoundAt  time.Time
}

// SyncStateSummary is the oj.sync_states facts needed by the overview.
type SyncStateSummary struct {
	Status          string
	PendingFullSync bool
	NeedsRebind     bool
	LastSuccessAt   *time.Time
	LastStartedAt   *time.Time
	LastFinishedAt  *time.Time
	LastError       *string
}

// SyncJobSummary is the latest platform-scoped oj.sync_jobs row.
type SyncJobSummary struct {
	Status       string
	ErrorCode    *string
	ErrorMessage *string
	CreatedAt    time.Time
	StartedAt    *time.Time
	FinishedAt   *time.Time
}

// PluginRunSummary is the latest oj.plugin_sync_runs row joined with its session.
type PluginRunSummary struct {
	AuthorizationID  string
	Status           string
	CompletionReason *string
	StartedAt        time.Time
	FinishedAt       *time.Time
	SessionStatus    *string
	SessionExpiresAt *time.Time
}

// OverviewFacts are the read facts of one platform for one user.
type OverviewFacts struct {
	Account         *AccountSummary
	Authorizations  []PluginAuthorization
	State           *SyncStateSummary
	Job             *SyncJobSummary
	LatestRun       *PluginRunSummary
	PluginSuccessAt *time.Time
	SubmissionCount int64
}

// SyncSummary is the unified recent-sync projection.
type SyncSummary struct {
	Status          string
	LastSuccessAt   *time.Time
	LastAttemptAt   *time.Time
	LastFinishedAt  *time.Time
	PendingFullSync bool
	NeedsRebind     bool
}

// OverviewRow is the projected unified view of one platform.
type OverviewRow struct {
	Platform        string
	Channel         ojcatalog.Channel
	Bound           bool
	BindingState    string
	Account         *AccountSummary
	PublicAccount   *string
	Authorization   *PluginAuthorization
	Sync            SyncSummary
	FailureCode     *string
	FailureMessage  *string
	SubmissionCount int64
	Actions         []string
}

// LatestInstant returns the later of two optional instants, or nil when neither is set.
func LatestInstant(a, b *time.Time) *time.Time {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	case b.After(*a):
		return b
	default:
		return a
	}
}

// SelectRepresentativeAuthorization picks the one authorization shown for a platform:
// a live one first (at most one by invariant), otherwise the newest row by
// created_at DESC, id DESC. Only rows of one platform should be passed in.
func SelectRepresentativeAuthorization(auths []PluginAuthorization, now time.Time) *PluginAuthorization {
	var live *PluginAuthorization
	var newest *PluginAuthorization
	for index := range auths {
		row := auths[index]
		if EffectiveAuthorizationStatus(row, now) == AuthStatusActive &&
			(live == nil || newerAuthorization(row, *live)) {
			copyRow := row
			live = &copyRow
		}
		if newest == nil || newerAuthorization(row, *newest) {
			copyRow := row
			newest = &copyRow
		}
	}
	if live != nil {
		return live
	}
	return newest
}

func newerAuthorization(a, b PluginAuthorization) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	return a.ID > b.ID
}

// EffectiveBound is the single definition of "effectively bound":
//   - SERVER channel: the user has a platform_accounts row;
//   - PLUGIN channel: a live plugin authorization exists (historical account rows do not count).
func EffectiveBound(channel ojcatalog.Channel, hasAccount bool, auths []PluginAuthorization, now time.Time) bool {
	return effectiveBoundFromRepresentative(channel, hasAccount, SelectRepresentativeAuthorization(auths, now), now)
}

func effectiveBoundFromRepresentative(channel ojcatalog.Channel, hasAccount bool,
	representative *PluginAuthorization, now time.Time) bool {
	switch channel {
	case ojcatalog.ChannelServer:
		return hasAccount
	case ojcatalog.ChannelPlugin:
		return representative != nil && EffectiveAuthorizationStatus(*representative, now) == AuthStatusActive
	default:
		return false
	}
}

// ProjectOverviewPlatform computes the complete unified row for one platform.
func ProjectOverviewPlatform(spec ojcatalog.Platform, facts OverviewFacts, now time.Time) OverviewRow {
	hasAccount := facts.Account != nil
	var representative *PluginAuthorization
	if spec.Channel == ojcatalog.ChannelPlugin {
		representative = SelectRepresentativeAuthorization(facts.Authorizations, now)
	}
	row := OverviewRow{
		Platform: spec.Code, Channel: spec.Channel,
		Bound:           effectiveBoundFromRepresentative(spec.Channel, hasAccount, representative, now),
		SubmissionCount: facts.SubmissionCount,
	}
	if hasAccount {
		row.Account = facts.Account
	}
	if spec.Channel == ojcatalog.ChannelPlugin {
		row.Authorization = representative
		if representative != nil {
			if handle, ok := representative.PublicAccount(now); ok {
				row.PublicAccount = &handle
			}
		}
		row.BindingState = pluginBindingState(row.Bound, row.Authorization, hasAccount, now)
		runAuth := authorizationForRun(facts.LatestRun, facts.Authorizations)
		row.Sync, row.FailureCode = projectPluginSync(facts.LatestRun, facts.PluginSuccessAt, facts.State, runAuth, now)
		row.FailureMessage = nil
	} else {
		if hasAccount {
			if handle, ok := ojcatalog.PublicHandle(spec.Code, facts.Account.Username); ok {
				row.PublicAccount = &handle
			}
		}
		row.BindingState = serverBindingState(hasAccount)
		if hasAccount {
			row.Sync, row.FailureCode, row.FailureMessage = projectServerSync(facts.State, facts.Job, facts.PluginSuccessAt)
		} else {
			row.Sync = SyncSummary{Status: OverviewSyncNever}
		}
	}
	row.Actions = overviewActions(row)
	return row
}

func serverBindingState(hasAccount bool) string {
	if hasAccount {
		return BindingBound
	}
	return BindingUnbound
}

func pluginBindingState(bound bool, auth *PluginAuthorization, hasAccount bool, now time.Time) string {
	if bound {
		return BindingBound
	}
	if auth != nil {
		switch EffectiveAuthorizationStatus(*auth, now) {
		case AuthStatusPending:
			return BindingAuthPending
		case AuthStatusRevoked:
			return BindingAuthRevoked
		default:
			return BindingAuthExpired
		}
	}
	if hasAccount {
		return BindingLegacyAccount
	}
	return BindingUnbound
}

func overviewActions(row OverviewRow) []string {
	if row.Channel == ojcatalog.ChannelServer {
		if row.Account == nil {
			return []string{ActionBindAccount}
		}
		return []string{ActionViewSync, ActionRebindAccount, ActionUnbind}
	}
	actions := make([]string, 0, 4)
	if row.Bound || row.Sync.Status != OverviewSyncNever || row.Sync.LastSuccessAt != nil {
		actions = append(actions, ActionViewSync)
	}
	if row.Authorization != nil {
		actions = append(actions, ActionManageAuthorization)
	}
	if !row.Bound {
		actions = append(actions, ActionPluginGuide)
	}
	if row.Bound || row.Account != nil || row.Authorization != nil {
		actions = append(actions, ActionUnbind)
	}
	return actions
}

// authorizationForRun returns the authorization that issued the latest run. Liveness
// must follow the owning grant, never the platform's representative (possibly newer)
// grant: a revoked older grant with a leftover ACTIVE session must not borrow a newer
// ACTIVE grant's liveness. Unknown/missing ids fail closed (nil, projected as expired).
func authorizationForRun(run *PluginRunSummary, auths []PluginAuthorization) *PluginAuthorization {
	if run == nil || run.AuthorizationID == "" {
		return nil
	}
	for index := range auths {
		if auths[index].ID == run.AuthorizationID {
			copied := auths[index]
			return &copied
		}
	}
	return nil
}

func projectPluginSync(run *PluginRunSummary, pluginSuccessAt *time.Time, state *SyncStateSummary,
	auth *PluginAuthorization, now time.Time) (SyncSummary, *string) {
	var stateSuccess *time.Time
	if state != nil {
		stateSuccess = state.LastSuccessAt
	}
	lastSuccess := LatestInstant(pluginSuccessAt, stateSuccess)
	summary := SyncSummary{LastSuccessAt: lastSuccess}
	if run == nil {
		if lastSuccess != nil {
			summary.Status = OverviewSyncSucceeded
		} else {
			summary.Status = OverviewSyncNever
		}
		return summary, nil
	}
	attempt := run.StartedAt
	summary.LastAttemptAt = &attempt
	switch run.Status {
	case PluginSyncRunSucceeded:
		summary.Status = OverviewSyncSucceeded
		summary.LastFinishedAt = run.FinishedAt
		summary.LastSuccessAt = LatestInstant(lastSuccess, run.FinishedAt)
		return summary, nil
	case PluginSyncRunRunning:
		if pluginRunLive(run, auth, now) {
			summary.Status = OverviewSyncRunning
			return summary, nil
		}
		summary.Status = OverviewSyncFailed
		reason := PluginFailureExpired
		if auth != nil && EffectiveAuthorizationStatus(*auth, now) == AuthStatusRevoked {
			reason = PluginFailureRevoked
		}
		return summary, &reason
	default:
		summary.Status = OverviewSyncFailed
		summary.LastFinishedAt = run.FinishedAt
		code := run.CompletionReason
		if code != nil && *code == "" {
			code = nil
		}
		return summary, code
	}
}

func pluginRunLive(run *PluginRunSummary, auth *PluginAuthorization, now time.Time) bool {
	return run.SessionStatus != nil && *run.SessionStatus == PluginSyncSessionActive &&
		run.SessionExpiresAt != nil && run.SessionExpiresAt.After(now) &&
		auth != nil && EffectiveAuthorizationStatus(*auth, now) == AuthStatusActive
}
