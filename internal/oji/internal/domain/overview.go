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
	switch channel {
	case ojcatalog.ChannelServer:
		return hasAccount
	case ojcatalog.ChannelPlugin:
		representative := SelectRepresentativeAuthorization(auths, now)
		return representative != nil && EffectiveAuthorizationStatus(*representative, now) == AuthStatusActive
	default:
		return false
	}
}

// ProjectOverviewPlatform computes the complete unified row for one platform.
func ProjectOverviewPlatform(spec ojcatalog.Platform, facts OverviewFacts, now time.Time) OverviewRow {
	hasAccount := facts.Account != nil
	row := OverviewRow{
		Platform:        spec.Code,
		Channel:         spec.Channel,
		Bound:           EffectiveBound(spec.Channel, hasAccount, facts.Authorizations, now),
		SubmissionCount: facts.SubmissionCount,
	}
	if hasAccount {
		row.Account = facts.Account
	}
	if spec.Channel == ojcatalog.ChannelPlugin {
		row.Authorization = SelectRepresentativeAuthorization(facts.Authorizations, now)
		row.BindingState = pluginBindingState(row.Bound, row.Authorization, hasAccount, now)
		row.Sync, row.FailureCode = projectPluginSync(facts.LatestRun, facts.PluginSuccessAt, facts.State, row.Authorization, now)
		row.FailureMessage = nil
	} else {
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

func projectServerSync(state *SyncStateSummary, job *SyncJobSummary, pluginSuccessAt *time.Time) (SyncSummary, *string, *string) {
	var stateSuccess *time.Time
	if state != nil {
		stateSuccess = state.LastSuccessAt
	}
	lastSuccess := LatestInstant(stateSuccess, pluginSuccessAt)
	summary := SyncSummary{Status: OverviewSyncNever, LastSuccessAt: lastSuccess}
	if state != nil {
		summary.PendingFullSync = state.PendingFullSync
		summary.NeedsRebind = state.NeedsRebind
	}
	summary.LastAttemptAt = serverLastAttempt(state, job)
	status, code, message := serverSyncOutcome(state, job, lastSuccess)
	summary.Status = status
	if summary.Status != OverviewSyncQueued && summary.Status != OverviewSyncRunning {
		summary.LastFinishedAt = serverLastFinished(state, job)
	}
	return summary, code, message
}

func serverLastAttempt(state *SyncStateSummary, job *SyncJobSummary) *time.Time {
	switch {
	case job != nil && job.StartedAt != nil:
		return job.StartedAt
	case job != nil:
		created := job.CreatedAt
		return &created
	case state != nil:
		return state.LastStartedAt
	default:
		return nil
	}
}

func serverLastFinished(state *SyncStateSummary, job *SyncJobSummary) *time.Time {
	if state != nil && state.LastFinishedAt != nil &&
		(job == nil || job.FinishedAt == nil || state.LastFinishedAt.After(*job.FinishedAt)) {
		return state.LastFinishedAt
	}
	if job != nil && job.FinishedAt != nil {
		return job.FinishedAt
	}
	if state != nil {
		return state.LastFinishedAt
	}
	return nil
}

// serverSyncOutcome applies S0-S7 in order. sync_states.status only records IDLE/RUNNING,
// so a failure is inferred from last_error and the latest platform-scoped job.
func serverSyncOutcome(state *SyncStateSummary, job *SyncJobSummary, lastSuccess *time.Time) (string, *string, *string) {
	if state != nil && (state.Status == OverviewSyncQueued || state.Status == OverviewSyncRunning) {
		return state.Status, nil, nil
	}
	if job != nil && (job.Status == OverviewSyncQueued || job.Status == OverviewSyncRunning) {
		return job.Status, nil, nil
	}
	if state != nil && state.LastFinishedAt != nil &&
		(job == nil || job.FinishedAt == nil || state.LastFinishedAt.After(*job.FinishedAt)) {
		if state.LastError != nil {
			return OverviewSyncFailed, nil, state.LastError
		}
		if lastSuccess != nil {
			return OverviewSyncSucceeded, nil, nil
		}
		return OverviewSyncNever, nil, nil
	}
	if job != nil && (job.Status == JobFailed || job.Status == JobExpired) {
		message := job.ErrorMessage
		if message == nil && state != nil {
			message = state.LastError
		}
		return OverviewSyncFailed, job.ErrorCode, message
	}
	if job != nil && job.Status == JobSucceeded {
		return OverviewSyncSucceeded, nil, nil
	}
	if state != nil && state.LastError != nil {
		return OverviewSyncFailed, nil, state.LastError
	}
	if lastSuccess != nil {
		return OverviewSyncSucceeded, nil, nil
	}
	return OverviewSyncNever, nil, nil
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
