package app

import "testing"

func TestCommentStatesOrgAndOpsSections(t *testing.T) {
	t.Run("organization", func(t *testing.T) {
		org := func(d ORGReportData) *reportContext {
			return &reportContext{facts: reportFacts{Org: d}}
		}
		assertCommentFixtures(t, "organization", organizationRules, organizationFallback, []commentFixture[organizationState]{
			{organizationEmptyOrg, org(ORGReportData{})},
			{organizationNoActiveClassesRoster, org(ORGReportData{RosterStudents: 30, RosterUnclaimed: 30})},
			{organizationNoActiveClassesUnassigned, org(ORGReportData{MembersWithoutClass: 12})},
			{organizationNoActiveClassesOther, org(ORGReportData{ClassesCreated: 1})},
			{organizationRosterEmpty, org(ORGReportData{ClassesActive: 4})},
			{organizationImportFailures, org(ORGReportData{ClassesActive: 4, RosterStudents: 50, RosterUnclaimed: 50, RosterImportFailures: 2})},
			{organizationUnassigned, org(ORGReportData{ClassesActive: 4, RosterStudents: 50, RosterUnclaimed: 50, MembersWithoutClass: 3})},
			{organizationNoClaims, org(ORGReportData{ClassesActive: 4, RosterStudents: 50, RosterUnclaimed: 50})},
			{organizationAllClaimed, org(ORGReportData{ClassesActive: 4, RosterStudents: 50, RosterClaimed: 50})},
			{organizationPartialClaims, org(ORGReportData{ClassesActive: 4, RosterStudents: 50, RosterClaimed: 30, RosterUnclaimed: 20})},
		})
	})

	t.Run("oj_bindings", func(t *testing.T) {
		bind := func(eligible int64, bindings ...OJIReportBinding) *reportContext {
			return &reportContext{facts: reportFacts{
				IAM: IAMReportData{EligibleMembers: eligible}, OJIState: OJIReportState{Bindings: bindings},
			}}
		}
		b := func(platform string, bound int64) OJIReportBinding {
			return OJIReportBinding{Platform: platform, BoundMembers: bound}
		}
		assertCommentFixtures(t, "oj_bindings", ojBindingsRules, ojBindingsFallback, []commentFixture[ojBindingsState]{
			{ojBindingsNoEligible, bind(0)},
			{ojBindingsNoBindings, bind(20)},
			{ojBindingsSinglePlatform, bind(20, b("CODEFORCES", 3))},
			{ojBindingsTopTie, bind(20, b("CODEFORCES", 6), b("ATCODER", 6), b("NOWCODER", 2))},
			{ojBindingsDominant, bind(20, b("CODEFORCES", 12), b("ATCODER", 5), b("NOWCODER", 1))},
			{ojBindingsLead, bind(20, b("CODEFORCES", 8), b("ATCODER", 6), b("NOWCODER", 2))},
		})
	})

	t.Run("sync_activity", func(t *testing.T) {
		win := func(created, succeeded, failed, pluginStarted, pluginFailed, touched int64) OJIReportWindow {
			return OJIReportWindow{SyncJobsCreated: created, SyncJobsSucceeded: succeeded, SyncJobsFailed: failed,
				PluginRunsStarted: pluginStarted, PluginRunsFailed: pluginFailed, BindingsTouched: touched}
		}
		syncCtx := func(cur, prev OJIReportWindow) *reportContext {
			return &reportContext{facts: reportFacts{OJI: cur, PrevOJI: prev}}
		}
		zero := win(0, 0, 0, 0, 0, 0)
		assertCommentFixtures(t, "sync_activity", syncActivityRules, syncActivityFallback, []commentFixture[syncActivityState]{
			{syncActivityAllQuietBoth, syncCtx(zero, zero)},
			{syncActivityQuietAfterActive, syncCtx(zero, win(5, 0, 0, 4, 0, 0))},
			{syncActivitySyncJobFailures, syncCtx(win(5, 3, 2, 4, 0, 3), zero)},
			{syncActivityPluginRunFailures, syncCtx(win(2, 2, 0, 5, 1, 2), zero)},
			{syncActivitySyncJobsActive, syncCtx(win(4, 4, 0, 2, 0, 1), zero)},
			{syncActivityPluginOnly, syncCtx(win(0, 0, 0, 6, 0, 2), zero)},
			{syncActivityBindingsOnly, syncCtx(win(0, 0, 0, 0, 0, 3), zero)},
		})
	})

	t.Run("export_activity", func(t *testing.T) {
		data := func(created, succeeded, failed, rows, bytes int64) ExportReportData {
			return ExportReportData{JobsCreated: created, JobsSucceeded: succeeded, JobsFailed: failed, Rows: rows, Bytes: bytes}
		}
		exportCtx := func(cur, prev ExportReportData) *reportContext {
			return &reportContext{facts: reportFacts{Export: cur, PrevExport: prev}}
		}
		zero := data(0, 0, 0, 0, 0)
		assertCommentFixtures(t, "export_activity", exportActivityRules, exportActivityFallback, []commentFixture[exportActivityState]{
			{exportActivityAllQuietBoth, exportCtx(zero, zero)},
			{exportActivityQuietAfterActive, exportCtx(zero, data(5, 0, 0, 0, 0))},
			{exportActivityAllFailed, exportCtx(data(3, 0, 3, 0, 0), zero)},
			{exportActivitySomeFailed, exportCtx(data(5, 3, 2, 120, 0), zero)},
			{exportActivityFailedPending, exportCtx(data(5, 0, 2, 0, 0), zero)},
			{exportActivityAllSucceeded, exportCtx(data(3, 3, 0, 150, 0), zero)},
			{exportActivityAllPending, exportCtx(data(3, 0, 0, 0, 0), zero)},
			{exportActivityPartialSucceeded, exportCtx(data(5, 2, 0, 90, 0), zero)},
		})
	})

	t.Run("ops_actions", func(t *testing.T) {
		ops := func(total int64, values ...int64) *reportContext {
			actions := make([]OpsActionReport, 0, len(values))
			for _, value := range values {
				actions = append(actions, OpsActionReport{Action: "admin.sentinel_action", Value: value})
			}
			return &reportContext{facts: reportFacts{Ops: OpsReportData{Total: total, Actors: 2, Actions: actions}}}
		}
		assertCommentFixtures(t, "ops_actions", opsActionsRules, opsActionsFallback, []commentFixture[opsActionsState]{
			{opsActionsEmpty, ops(0)},
			{opsActionsOtherLeads, ops(100, 20, 15, 10)},
			{opsActionsActionDominant, ops(100, 80, 10, 5, 5)},
			{opsActionsTieTop, ops(100, 25, 25, 20, 10)},
			{opsActionsTieTop, ops(100, 25, 20, 15, 10, 5)},
			{opsActionsActionLead, ops(100, 30, 20, 15, 10)},
		})
	})

	t.Run("source_health", func(t *testing.T) {
		row := func(status string, empty, failed int64) OJIReportSourceHealth {
			return OJIReportSourceHealth{Platform: "P", Status: status, ConsecutiveEmpty: empty, ConsecutiveFailed: failed}
		}
		rowsOf := func(statuses ...string) []OJIReportSourceHealth {
			out := make([]OJIReportSourceHealth, 0, len(statuses))
			for _, status := range statuses {
				out = append(out, row(status, 0, 0))
			}
			return out
		}
		healthCtx := func(rows ...OJIReportSourceHealth) *reportContext {
			return &reportContext{facts: reportFacts{OJIState: OJIReportState{SourceHealth: rows}}}
		}
		watch := rowsOf("ok", "ok", "ok", "ok", "ok", "ok")
		watch[0].ConsecutiveEmpty = 1
		watch[1].ConsecutiveFailed = 2
		assertCommentFixtures(t, "source_health", sourceHealthRules, sourceHealthFallback, []commentFixture[sourceHealthState]{
			{sourceHealthEmpty, healthCtx()},
			{sourceHealthAllStale, healthCtx(rowsOf("stale", "stale", "stale")...)},
			{sourceHealthAllUnknown, healthCtx(rowsOf("unknown", "future-mode", "something-new")...)},
			{sourceHealthAllOKWatch, healthCtx(watch...)},
			{sourceHealthAllOKClear, healthCtx(rowsOf("ok", "ok", "ok", "ok", "ok", "ok")...)},
			{sourceHealthStaleAndOK, healthCtx(rowsOf("ok", "ok", "ok", "stale")...)},
			{sourceHealthStaleAndUnknown, healthCtx(rowsOf("stale", "stale", "unknown")...)},
			{sourceHealthStaleUnknownAndOK, healthCtx(rowsOf("ok", "ok", "stale", "stale", "unknown", "unknown")...)},
			{sourceHealthOKWithUnknown, healthCtx(rowsOf("ok", "ok", "ok", "ok", "unknown", "unknown")...)},
		})
	})
}
