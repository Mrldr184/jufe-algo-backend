package domain

// SERVER-channel sync/failure projection (《用户与登录》).

import "time"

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

// serverSyncOutcome applies the precedence rules in order. sync_states.status only records IDLE/RUNNING,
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
