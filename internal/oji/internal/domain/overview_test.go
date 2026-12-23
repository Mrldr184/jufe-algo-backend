package domain_test

import (
	"reflect"
	"testing"
	"time"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/oji/internal/domain"
)

var overviewNow = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

func timePtr(value time.Time) *time.Time { return &value }

func stringPtr(value string) *string { return &value }

func specFor(t *testing.T, code string) ojcatalog.Platform {
	t.Helper()
	spec, ok := ojcatalog.ByCode(code)
	if !ok {
		t.Fatalf("missing catalogue code %s", code)
	}
	return spec
}

func liveAuth(platform string) domain.PluginAuthorization {
	expires := overviewNow.Add(24 * time.Hour)
	return domain.PluginAuthorization{
		ID: "auth-live", Platform: platform, Status: domain.AuthStatusActive,
		ExpiresAt: &expires, CreatedAt: overviewNow.Add(-48 * time.Hour),
	}
}

func TestEffectiveAuthorizationStatusPriority(t *testing.T) {
	future := overviewNow.Add(time.Hour)
	past := overviewNow.Add(-time.Hour)
	justAfter := overviewNow.Add(time.Nanosecond)
	justBefore := overviewNow.Add(-time.Nanosecond)
	revokedAt := overviewNow.Add(-time.Minute)
	cases := []struct {
		name string
		auth domain.PluginAuthorization
		want string
	}{
		{"revoked_at wins over active status", domain.PluginAuthorization{Status: "ACTIVE", ExpiresAt: &future, RevokedAt: &revokedAt}, "REVOKED"},
		{"stored REVOKED without timestamp", domain.PluginAuthorization{Status: "REVOKED", ExpiresAt: &future}, "REVOKED"},
		{"pending", domain.PluginAuthorization{Status: "PENDING"}, "PENDING"},
		{"active in future", domain.PluginAuthorization{Status: "ACTIVE", ExpiresAt: &future}, "ACTIVE"},
		{"expiry 1ns after now is still active", domain.PluginAuthorization{Status: "ACTIVE", ExpiresAt: &justAfter}, "ACTIVE"},
		{"expiry 1ns before now is expired", domain.PluginAuthorization{Status: "ACTIVE", ExpiresAt: &justBefore}, "EXPIRED"},
		{"expiry equal to now is expired", domain.PluginAuthorization{Status: "ACTIVE", ExpiresAt: &overviewNow}, "EXPIRED"},
		{"expired", domain.PluginAuthorization{Status: "ACTIVE", ExpiresAt: &past}, "EXPIRED"},
		{"active without expiry fails closed", domain.PluginAuthorization{Status: "ACTIVE"}, "EXPIRED"},
		{"unknown status fails closed", domain.PluginAuthorization{Status: "WEIRD", ExpiresAt: &future}, "EXPIRED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := domain.EffectiveAuthorizationStatus(tc.auth, overviewNow); got != tc.want {
				t.Fatalf("EffectiveAuthorizationStatus = %q, want %q", got, tc.want)
			}
			if got := tc.auth.Syncable(overviewNow); got != (tc.want == domain.AuthStatusActive) {
				t.Fatalf("Syncable = %v, want effective status ACTIVE=%v", got, tc.want == domain.AuthStatusActive)
			}
		})
	}
}

func TestSelectRepresentativeAuthorization(t *testing.T) {
	live := liveAuth("LUOGU")
	live.ID = "live-old"
	revokedAt := overviewNow.Add(-time.Minute)
	newerRevoked := domain.PluginAuthorization{
		ID: "revoked-new", Status: "REVOKED", RevokedAt: &revokedAt,
		CreatedAt: overviewNow.Add(-time.Hour),
	}
	rep := domain.SelectRepresentativeAuthorization([]domain.PluginAuthorization{newerRevoked, live}, overviewNow)
	if rep == nil || rep.ID != "live-old" {
		t.Fatalf("representative = %+v, want live authorization even if older", rep)
	}
	pendingA := domain.PluginAuthorization{ID: "b", Status: "PENDING", CreatedAt: overviewNow.Add(-2 * time.Hour)}
	pendingB := domain.PluginAuthorization{ID: "a", Status: "PENDING", CreatedAt: overviewNow.Add(-2 * time.Hour)}
	rep = domain.SelectRepresentativeAuthorization([]domain.PluginAuthorization{pendingA, pendingB}, overviewNow)
	if rep == nil || rep.ID != "b" {
		t.Fatalf("representative tie = %+v, want id DESC winner b", rep)
	}
	older := domain.PluginAuthorization{ID: "z", Status: "PENDING", CreatedAt: overviewNow.Add(-3 * time.Hour)}
	rep = domain.SelectRepresentativeAuthorization([]domain.PluginAuthorization{older, pendingB}, overviewNow)
	if rep == nil || rep.ID != "a" {
		t.Fatalf("representative newest = %+v, want a", rep)
	}
	if got := domain.SelectRepresentativeAuthorization(nil, overviewNow); got != nil {
		t.Fatalf("nil auths representative = %+v", got)
	}
}

func TestEffectiveBoundChannelIsolation(t *testing.T) {
	live := liveAuth("LUOGU")
	expiredAt := overviewNow.Add(-time.Second)
	expired := domain.PluginAuthorization{ID: "e", Status: "ACTIVE", ExpiresAt: &expiredAt}
	if !domain.EffectiveBound(ojcatalog.ChannelServer, true, nil, overviewNow) {
		t.Fatal("server account must be bound")
	}
	if domain.EffectiveBound(ojcatalog.ChannelServer, false, []domain.PluginAuthorization{live}, overviewNow) {
		t.Fatal("server channel must ignore plugin authorizations")
	}
	if domain.EffectiveBound(ojcatalog.ChannelPlugin, true, nil, overviewNow) {
		t.Fatal("historical plugin account without live authorization must not be bound")
	}
	if domain.EffectiveBound(ojcatalog.ChannelPlugin, false, []domain.PluginAuthorization{expired}, overviewNow) {
		t.Fatal("expired authorization must not be bound")
	}
	if !domain.EffectiveBound(ojcatalog.ChannelPlugin, false, []domain.PluginAuthorization{live}, overviewNow) {
		t.Fatal("live plugin authorization must be bound")
	}
	if !domain.EffectiveBound(ojcatalog.ChannelPlugin, true, []domain.PluginAuthorization{live}, overviewNow) {
		t.Fatal("legacy account plus live authorization must be bound")
	}
}

func TestProjectOverviewBindingStatesAndActions(t *testing.T) {
	account := &domain.AccountSummary{ID: "acc-1", Username: "handle", BoundAt: overviewNow.Add(-72 * time.Hour)}
	live := liveAuth("LUOGU")
	expiredAt := overviewNow.Add(-time.Hour)
	expired := domain.PluginAuthorization{ID: "expired", Status: "ACTIVE", ExpiresAt: &expiredAt}
	revokedAt := overviewNow.Add(-time.Hour)
	revoked := domain.PluginAuthorization{ID: "revoked", Status: "REVOKED", RevokedAt: &revokedAt}
	pending := domain.PluginAuthorization{ID: "pending", Status: "PENDING"}
	cases := []struct {
		name        string
		platform    string
		facts       domain.OverviewFacts
		wantBound   bool
		wantState   string
		wantAccount bool
		wantAuth    bool
		wantActions []string
	}{
		{
			name: "server unbound", platform: "CODEFORCES", wantState: domain.BindingUnbound,
			wantActions: []string{domain.ActionBindAccount},
		},
		{
			name: "server bound", platform: "CODEFORCES", facts: domain.OverviewFacts{Account: account},
			wantBound: true, wantState: domain.BindingBound, wantAccount: true,
			wantActions: []string{domain.ActionViewSync, domain.ActionRebindAccount, domain.ActionUnbind},
		},
		{
			name: "plugin pure live authorization", platform: "ATCODER",
			facts:     domain.OverviewFacts{Authorizations: []domain.PluginAuthorization{live}},
			wantBound: true, wantState: domain.BindingBound, wantAuth: true,
			wantActions: []string{domain.ActionViewSync, domain.ActionManageAuthorization, domain.ActionUnbind},
		},
		{
			name: "plugin legacy account plus live authorization", platform: "LUOGU",
			facts:     domain.OverviewFacts{Account: account, Authorizations: []domain.PluginAuthorization{live}},
			wantBound: true, wantState: domain.BindingBound, wantAccount: true, wantAuth: true,
			wantActions: []string{domain.ActionViewSync, domain.ActionManageAuthorization, domain.ActionUnbind},
		},
		{
			name: "plugin pending authorization", platform: "QOJ",
			facts:     domain.OverviewFacts{Authorizations: []domain.PluginAuthorization{pending}},
			wantState: domain.BindingAuthPending, wantAuth: true,
			wantActions: []string{domain.ActionManageAuthorization, domain.ActionPluginGuide, domain.ActionUnbind},
		},
		{
			name: "plugin expired authorization", platform: "ATCODER",
			facts:     domain.OverviewFacts{Authorizations: []domain.PluginAuthorization{expired}},
			wantState: domain.BindingAuthExpired, wantAuth: true,
			wantActions: []string{domain.ActionManageAuthorization, domain.ActionPluginGuide, domain.ActionUnbind},
		},
		{
			name: "plugin revoked authorization with prior success shows history action", platform: "ATCODER",
			facts: domain.OverviewFacts{
				Authorizations:  []domain.PluginAuthorization{revoked},
				PluginSuccessAt: timePtr(overviewNow.Add(-2 * time.Hour)),
			},
			wantState: domain.BindingAuthRevoked, wantAuth: true,
			wantActions: []string{domain.ActionViewSync, domain.ActionManageAuthorization, domain.ActionPluginGuide, domain.ActionUnbind},
		},
		{
			name: "plugin legacy account only", platform: "LUOGU",
			facts:     domain.OverviewFacts{Account: account},
			wantState: domain.BindingLegacyAccount, wantAccount: true,
			wantActions: []string{domain.ActionPluginGuide, domain.ActionUnbind},
		},
		{
			name: "plugin unbound", platform: "QOJ", wantState: domain.BindingUnbound,
			wantActions: []string{domain.ActionPluginGuide},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := domain.ProjectOverviewPlatform(specFor(t, tc.platform), tc.facts, overviewNow)
			if row.Bound != tc.wantBound || row.BindingState != tc.wantState {
				t.Fatalf("row bound/state = %v/%s, want %v/%s", row.Bound, row.BindingState, tc.wantBound, tc.wantState)
			}
			if (row.Account != nil) != tc.wantAccount || (row.Authorization != nil) != tc.wantAuth {
				t.Fatalf("account/auth presence = %v/%v, want %v/%v", row.Account != nil, row.Authorization != nil, tc.wantAccount, tc.wantAuth)
			}
			if !reflect.DeepEqual(row.Actions, tc.wantActions) {
				t.Fatalf("actions = %v, want %v", row.Actions, tc.wantActions)
			}
			for _, forbidden := range []string{domain.ActionBindAccount, domain.ActionRebindAccount} {
				if row.Channel == ojcatalog.ChannelPlugin && contains(row.Actions, forbidden) {
					t.Fatalf("plugin row leaked server action %s", forbidden)
				}
			}
			for _, forbidden := range []string{domain.ActionManageAuthorization, domain.ActionPluginGuide} {
				if row.Channel == ojcatalog.ChannelServer && contains(row.Actions, forbidden) {
					t.Fatalf("server row leaked plugin action %s", forbidden)
				}
			}
		})
	}
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func TestProjectServerSyncOutcomes(t *testing.T) {
	now := overviewNow
	account := &domain.AccountSummary{ID: "acc", Username: "cf", BoundAt: now}
	t1 := now.Add(-10 * time.Minute)
	t2 := now.Add(-5 * time.Minute)
	message := "平台限流，已保留旧数据，稍后重试。"
	code := "FETCH_RATE_LIMITED"
	cases := []struct {
		name       string
		state      *domain.SyncStateSummary
		job        *domain.SyncJobSummary
		success    *time.Time
		wantStatus string
		wantCode   string
		wantMsg    string
	}{
		{name: "S0 state running wins", state: &domain.SyncStateSummary{Status: "RUNNING"}, wantStatus: "RUNNING"},
		{name: "S1 job queued", job: &domain.SyncJobSummary{Status: "QUEUED", CreatedAt: t1}, wantStatus: "QUEUED"},
		{name: "S2 merged job state error has no code", state: &domain.SyncStateSummary{Status: "IDLE", LastFinishedAt: &t2, LastError: &message}, job: &domain.SyncJobSummary{Status: "FAILED", ErrorCode: &code, CreatedAt: t1, FinishedAt: &t1}, wantStatus: "FAILED", wantMsg: message},
		{name: "S2 state newer success", state: &domain.SyncStateSummary{Status: "IDLE", LastFinishedAt: &t2}, success: &t2, wantStatus: "SUCCEEDED"},
		{name: "S3 job failed carries code", job: &domain.SyncJobSummary{Status: "FAILED", ErrorCode: &code, ErrorMessage: &message, CreatedAt: t1, FinishedAt: &t2}, wantStatus: "FAILED", wantCode: code, wantMsg: message},
		{name: "S3 job expired", job: &domain.SyncJobSummary{Status: "EXPIRED", ErrorCode: stringPtr("SYNC_JOB_EXPIRED"), CreatedAt: t1, FinishedAt: &t2}, wantStatus: "FAILED", wantCode: "SYNC_JOB_EXPIRED"},
		{name: "S4 job succeeded", job: &domain.SyncJobSummary{Status: "SUCCEEDED", CreatedAt: t1, FinishedAt: &t2}, wantStatus: "SUCCEEDED"},
		{name: "S5 state error without job", state: &domain.SyncStateSummary{Status: "IDLE", LastError: &message}, wantStatus: "FAILED", wantMsg: message},
		{name: "S6 prior success", success: &t1, wantStatus: "SUCCEEDED"},
		{name: "S7 never", wantStatus: "NEVER"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := domain.ProjectOverviewPlatform(specFor(t, "CODEFORCES"), domain.OverviewFacts{
				Account: account, State: tc.state, Job: tc.job, PluginSuccessAt: tc.success,
			}, now)
			if row.Sync.Status != tc.wantStatus {
				t.Fatalf("status = %q, want %q", row.Sync.Status, tc.wantStatus)
			}
			if got := deref(row.FailureCode); got != tc.wantCode {
				t.Fatalf("failure_code = %q, want %q", got, tc.wantCode)
			}
			if got := deref(row.FailureMessage); got != tc.wantMsg {
				t.Fatalf("failure_message = %q, want %q", got, tc.wantMsg)
			}
			if tc.wantStatus == "RUNNING" || tc.wantStatus == "QUEUED" {
				if row.Sync.LastFinishedAt != nil {
					t.Fatalf("active status must not carry last_finished_at: %v", row.Sync.LastFinishedAt)
				}
			}
		})
	}
	// Account absent: stale jobs are ignored entirely.
	row := domain.ProjectOverviewPlatform(specFor(t, "CODEFORCES"), domain.OverviewFacts{
		Job: &domain.SyncJobSummary{Status: "FAILED", ErrorCode: &code, CreatedAt: t1, FinishedAt: &t2},
	}, now)
	if row.Sync.Status != "NEVER" || row.FailureCode != nil || row.FailureMessage != nil {
		t.Fatalf("unbound server row must ignore old jobs: %+v", row)
	}
}

func TestProjectPluginSyncOutcomes(t *testing.T) {
	now := overviewNow
	live := liveAuth("LUOGU")
	expiredAt := now.Add(-time.Hour)
	expired := domain.PluginAuthorization{ID: "e", Status: "ACTIVE", ExpiresAt: &expiredAt}
	revokedAt := now.Add(-time.Hour)
	revoked := live
	revoked.RevokedAt = &revokedAt
	activeSession := "ACTIVE"
	terminatedSession := "TERMINATED"
	sessionExpiry := now.Add(20 * time.Minute)
	started := now.Add(-2 * time.Minute)
	finished := now.Add(-time.Minute)
	reason := "page_limit"
	successAt := now.Add(-24 * time.Hour)
	cases := []struct {
		name       string
		run        *domain.PluginRunSummary
		success    *time.Time
		state      *domain.SyncStateSummary
		auth       domain.PluginAuthorization
		wantStatus string
		wantCode   string
	}{
		{name: "P0 never", auth: live, wantStatus: "NEVER"},
		{name: "P0 prior success without runs", auth: live, success: &successAt, wantStatus: "SUCCEEDED"},
		{name: "P1 succeeded", auth: live, run: &domain.PluginRunSummary{Status: "SUCCEEDED", StartedAt: started, FinishedAt: &finished}, wantStatus: "SUCCEEDED"},
		{name: "P2 live running", auth: live, run: &domain.PluginRunSummary{Status: "RUNNING", StartedAt: started, SessionStatus: &activeSession, SessionExpiresAt: &sessionExpiry}, wantStatus: "RUNNING"},
		{name: "P3 expired session", auth: live, run: &domain.PluginRunSummary{Status: "RUNNING", StartedAt: started, SessionStatus: &activeSession, SessionExpiresAt: &expiredAt}, wantStatus: "FAILED", wantCode: "expired"},
		{name: "P3 terminated session", auth: live, run: &domain.PluginRunSummary{Status: "RUNNING", StartedAt: started, SessionStatus: &terminatedSession, SessionExpiresAt: &sessionExpiry}, wantStatus: "FAILED", wantCode: "expired"},
		{name: "P3 revoked authorization", auth: revoked, run: &domain.PluginRunSummary{Status: "RUNNING", StartedAt: started, SessionStatus: &activeSession, SessionExpiresAt: &sessionExpiry}, wantStatus: "FAILED", wantCode: "revoked"},
		{name: "P3 expired authorization", auth: expired, run: &domain.PluginRunSummary{Status: "RUNNING", StartedAt: started, SessionStatus: &activeSession, SessionExpiresAt: &sessionExpiry}, wantStatus: "FAILED", wantCode: "expired"},
		{name: "P4 terminated limit", auth: live, run: &domain.PluginRunSummary{Status: "TERMINATED", StartedAt: started, FinishedAt: &finished, CompletionReason: &reason}, wantStatus: "FAILED", wantCode: "page_limit"},
		{name: "P4 failed without reason", auth: live, run: &domain.PluginRunSummary{Status: "FAILED", StartedAt: started, FinishedAt: &finished}, wantStatus: "FAILED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := tc.run
			if run != nil && run.AuthorizationID == "" {
				copied := *run
				copied.AuthorizationID = tc.auth.ID
				run = &copied
			}
			row := domain.ProjectOverviewPlatform(specFor(t, "LUOGU"), domain.OverviewFacts{
				Authorizations: []domain.PluginAuthorization{tc.auth},
				LatestRun:      run, PluginSuccessAt: tc.success, State: tc.state,
			}, now)
			if row.Sync.Status != tc.wantStatus {
				t.Fatalf("status = %q, want %q", row.Sync.Status, tc.wantStatus)
			}
			if got := deref(row.FailureCode); got != tc.wantCode {
				t.Fatalf("failure_code = %q, want %q", got, tc.wantCode)
			}
			if row.FailureMessage != nil || row.Sync.PendingFullSync || row.Sync.NeedsRebind {
				t.Fatalf("plugin row leaked server-only fields: %+v", row)
			}
			if row.Authorization == nil || domain.EffectiveAuthorizationStatus(*row.Authorization, now) != domain.EffectiveAuthorizationStatus(tc.auth, now) {
				t.Fatalf("authorization effective status mismatch")
			}
		})
	}
}

// TestPluginRunLivenessFollowsOwningAuthorization locks F-3: a stale RUNNING run
// owned by an older revoked authorization must not look RUNNING just because a newer
// authorization for the same platform is ACTIVE (and vice versa).
func TestPluginRunLivenessFollowsOwningAuthorization(t *testing.T) {
	now := overviewNow
	revokedAt := now.Add(-time.Hour)
	oldRevoked := liveAuth("LUOGU")
	oldRevoked.ID = "old-revoked"
	oldRevoked.CreatedAt = now.Add(-72 * time.Hour)
	oldRevoked.RevokedAt = &revokedAt
	newActive := liveAuth("LUOGU")
	newActive.ID = "new-active"
	newActive.CreatedAt = now.Add(-time.Hour)
	activeSession := "ACTIVE"
	sessionExpiry := now.Add(20 * time.Minute)
	started := now.Add(-2 * time.Minute)
	runOwnedBy := func(authID string) *domain.PluginRunSummary {
		return &domain.PluginRunSummary{
			AuthorizationID: authID, Status: "RUNNING", StartedAt: started,
			SessionStatus: &activeSession, SessionExpiresAt: &sessionExpiry,
		}
	}

	staleRun := domain.ProjectOverviewPlatform(specFor(t, "LUOGU"), domain.OverviewFacts{
		Authorizations: []domain.PluginAuthorization{oldRevoked, newActive},
		LatestRun:      runOwnedBy(oldRevoked.ID),
	}, now)
	if !staleRun.Bound || staleRun.BindingState != domain.BindingBound {
		t.Fatalf("binding must follow the live representative: bound=%v state=%s", staleRun.Bound, staleRun.BindingState)
	}
	if staleRun.Authorization == nil || staleRun.Authorization.ID != newActive.ID {
		t.Fatalf("representative authorization = %+v, want the newer live one", staleRun.Authorization)
	}
	if staleRun.Sync.Status != domain.OverviewSyncFailed || deref(staleRun.FailureCode) != domain.PluginFailureRevoked {
		t.Fatalf("stale run sync = %s/%s, want FAILED/revoked (not RUNNING)", staleRun.Sync.Status, deref(staleRun.FailureCode))
	}

	oldExpired := oldRevoked
	oldExpired.RevokedAt = nil
	expiredAt := now.Add(-time.Minute)
	oldExpired.ExpiresAt = &expiredAt
	expiredRun := domain.ProjectOverviewPlatform(specFor(t, "LUOGU"), domain.OverviewFacts{
		Authorizations: []domain.PluginAuthorization{oldExpired, newActive},
		LatestRun:      runOwnedBy(oldExpired.ID),
	}, now)
	if expiredRun.Sync.Status != domain.OverviewSyncFailed || deref(expiredRun.FailureCode) != domain.PluginFailureExpired {
		t.Fatalf("old expired owner sync = %s/%s, want FAILED/expired", expiredRun.Sync.Status, deref(expiredRun.FailureCode))
	}

	liveRun := domain.ProjectOverviewPlatform(specFor(t, "LUOGU"), domain.OverviewFacts{
		Authorizations: []domain.PluginAuthorization{oldRevoked, newActive},
		LatestRun:      runOwnedBy(newActive.ID),
	}, now)
	if liveRun.Sync.Status != domain.OverviewSyncRunning || liveRun.FailureCode != nil {
		t.Fatalf("run owned by live authorization = %s/%v, want RUNNING/nil", liveRun.Sync.Status, liveRun.FailureCode)
	}

	unknownOwner := domain.ProjectOverviewPlatform(specFor(t, "LUOGU"), domain.OverviewFacts{
		Authorizations: []domain.PluginAuthorization{newActive},
		LatestRun:      runOwnedBy("missing-auth"),
	}, now)
	if unknownOwner.Sync.Status != domain.OverviewSyncFailed || deref(unknownOwner.FailureCode) != domain.PluginFailureExpired {
		t.Fatalf("unknown owner run = %s/%s, want FAILED/expired (fail closed)", unknownOwner.Sync.Status, deref(unknownOwner.FailureCode))
	}
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
