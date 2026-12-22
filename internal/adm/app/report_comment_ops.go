package app

// ── 31. sync_activity · 同步作业 ────────────────────────────────────

type syncActivityState string

const (
	syncActivityAllQuietBoth      syncActivityState = "ALL_QUIET_BOTH"
	syncActivityQuietAfterActive  syncActivityState = "QUIET_AFTER_ACTIVITY"
	syncActivitySyncJobFailures   syncActivityState = "SYNC_JOB_FAILURES"
	syncActivityPluginRunFailures syncActivityState = "PLUGIN_RUN_FAILURES"
	syncActivitySyncJobsActive    syncActivityState = "SYNC_JOBS_ACTIVE"
	syncActivityPluginOnly        syncActivityState = "PLUGIN_ONLY"
	syncActivityBindingsOnly      syncActivityState = "BINDINGS_ONLY"
)

var syncActivityStates = []syncActivityState{syncActivityAllQuietBoth, syncActivityQuietAfterActive, syncActivitySyncJobFailures, syncActivityPluginRunFailures, syncActivitySyncJobsActive, syncActivityPluginOnly, syncActivityBindingsOnly}

const syncActivityFallback = "同步作业出现暂未覆盖的数据组合，先以栏内数字为准。"

type syncActivityView struct {
	ok              bool
	curSum, prevSum int64
	jobsCreated     int64
	jobsSucceeded   int64
	jobsFailed      int64
	pluginStarted   int64
	pluginFailed    int64
	touched         int64
}

func syncActivityViewFor(rc *reportContext) syncActivityView {
	cur, prev := rc.facts.OJI, rc.facts.PrevOJI
	values := []int64{cur.SyncJobsCreated, cur.SyncJobsSucceeded, cur.SyncJobsFailed, cur.PluginRunsStarted, cur.PluginRunsFailed, cur.BindingsTouched,
		prev.SyncJobsCreated, prev.SyncJobsSucceeded, prev.SyncJobsFailed, prev.PluginRunsStarted, prev.PluginRunsFailed, prev.BindingsTouched}
	ok := allNonNegative(values) && cur.SyncJobsSucceeded+cur.SyncJobsFailed <= cur.SyncJobsCreated && cur.PluginRunsFailed <= cur.PluginRunsStarted
	view := syncActivityView{ok: ok, jobsCreated: cur.SyncJobsCreated, jobsSucceeded: cur.SyncJobsSucceeded, jobsFailed: cur.SyncJobsFailed, pluginStarted: cur.PluginRunsStarted, pluginFailed: cur.PluginRunsFailed, touched: cur.BindingsTouched}
	view.curSum = cur.SyncJobsCreated + cur.SyncJobsSucceeded + cur.SyncJobsFailed + cur.PluginRunsStarted + cur.PluginRunsFailed + cur.BindingsTouched
	view.prevSum = prev.SyncJobsCreated + prev.SyncJobsSucceeded + prev.SyncJobsFailed + prev.PluginRunsStarted + prev.PluginRunsFailed + prev.BindingsTouched
	return view
}

var syncActivityRules = []commentRule[syncActivityState]{
	{state: syncActivityAllQuietBoth, when: func(rc *reportContext) bool {
		v := syncActivityViewFor(rc)
		return v.ok && v.curSum == 0 && v.prevSum == 0
	}, tpl: "两个周期都没有同步、插件运行或绑定动作，同步区安静得像深夜的自习室。"},
	{state: syncActivityQuietAfterActive, when: func(rc *reportContext) bool {
		v := syncActivityViewFor(rc)
		return v.ok && v.curSum == 0 && v.prevSum > 0
	}, tpl: "本期同步区暂时安静，没有新作业、插件运行或绑定动作，上期还热闹过。"},
	{state: syncActivitySyncJobFailures, when: func(rc *reportContext) bool {
		v := syncActivityViewFor(rc)
		return v.ok && v.curSum > 0 && v.jobsFailed > 0
	}, tpl: "本期同步作业有 {failed} 次失败、{succeeded} 次成功，下一轮再把进度追上。", vars: func(rc *reportContext) map[string]string {
		v := syncActivityViewFor(rc)
		return map[string]string{"failed": fmtCount(v.jobsFailed), "succeeded": fmtCount(v.jobsSucceeded)}
	}},
	{state: syncActivityPluginRunFailures, when: func(rc *reportContext) bool {
		v := syncActivityViewFor(rc)
		return v.ok && v.curSum > 0 && v.jobsFailed == 0 && v.pluginFailed > 0
	}, tpl: "本期插件同步运行 {runs} 次，其中 {failed} 次失败，下一轮再顺过来。", vars: func(rc *reportContext) map[string]string {
		v := syncActivityViewFor(rc)
		return map[string]string{"runs": fmtCount(v.pluginStarted), "failed": fmtCount(v.pluginFailed)}
	}},
	{state: syncActivitySyncJobsActive, when: func(rc *reportContext) bool {
		v := syncActivityViewFor(rc)
		return v.ok && v.curSum > 0 && v.jobsFailed == 0 && v.pluginFailed == 0 && v.jobsCreated > 0
	}, tpl: "本期创建 {jobs} 个同步作业，{succeeded} 个已成功，暂时没有失败记录。", vars: func(rc *reportContext) map[string]string {
		v := syncActivityViewFor(rc)
		return map[string]string{"jobs": fmtCount(v.jobsCreated), "succeeded": fmtCount(v.jobsSucceeded)}
	}},
	{state: syncActivityPluginOnly, when: func(rc *reportContext) bool {
		v := syncActivityViewFor(rc)
		return v.ok && v.curSum > 0 && v.jobsFailed == 0 && v.pluginFailed == 0 && v.jobsCreated == 0 && v.pluginStarted > 0
	}, tpl: "本期同步由插件挑大梁，运行 {runs} 次，没有失败记录，通道很顺畅。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"runs": fmtCount(syncActivityViewFor(rc).pluginStarted)}
	}},
	{state: syncActivityBindingsOnly, when: func(rc *reportContext) bool {
		v := syncActivityViewFor(rc)
		return v.ok && v.curSum > 0 && v.jobsFailed == 0 && v.pluginFailed == 0 && v.jobsCreated == 0 && v.pluginStarted == 0 && v.touched > 0
	}, tpl: "本期没有新的同步作业，但完成了 {touched} 次绑定或换绑，连接在更新。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"touched": fmtCount(syncActivityViewFor(rc).touched)}
	}},
}

func commentSyncActivity(rc *reportContext) string {
	return sectionComment(syncActivityRules, rc, syncActivityFallback)
}
