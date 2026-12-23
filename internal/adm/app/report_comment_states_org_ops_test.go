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

}
