package app

// ── 30. sync_activity · 同步作业 ────────────────────────────────────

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

// ── 31. export_activity · 导出作业 ──────────────────────────────────

type exportActivityState string

const (
	exportActivityAllQuietBoth     exportActivityState = "ALL_QUIET_BOTH"
	exportActivityQuietAfterActive exportActivityState = "QUIET_AFTER_ACTIVITY"
	exportActivityAllFailed        exportActivityState = "ALL_FAILED"
	exportActivitySomeFailed       exportActivityState = "SOME_FAILED"
	exportActivityFailedPending    exportActivityState = "FAILED_PENDING"
	exportActivityAllSucceeded     exportActivityState = "ALL_SUCCEEDED"
	exportActivityAllPending       exportActivityState = "ALL_PENDING"
	exportActivityPartialSucceeded exportActivityState = "PARTIAL_SUCCEEDED"
)

var exportActivityStates = []exportActivityState{exportActivityAllQuietBoth, exportActivityQuietAfterActive, exportActivityAllFailed, exportActivitySomeFailed, exportActivityFailedPending, exportActivityAllSucceeded, exportActivityAllPending, exportActivityPartialSucceeded}

const exportActivityFallback = "导出作业出现暂未覆盖的数据组合，先以栏内数字为准。"

type exportActivityView struct {
	ok              bool
	curSum, prevSum int64
	created         int64
	succeeded       int64
	failed          int64
	rows            int64
	prevJobs        int64
}

func exportActivityViewFor(rc *reportContext) exportActivityView {
	cur, prev := rc.facts.Export, rc.facts.PrevExport
	values := []int64{cur.JobsCreated, cur.JobsSucceeded, cur.JobsFailed, cur.Rows, cur.Bytes, prev.JobsCreated, prev.JobsSucceeded, prev.JobsFailed, prev.Rows, prev.Bytes}
	curSum := cur.JobsCreated + cur.JobsSucceeded + cur.JobsFailed + cur.Rows + cur.Bytes
	ok := allNonNegative(values) && cur.JobsSucceeded+cur.JobsFailed <= cur.JobsCreated && (cur.JobsCreated > 0 || curSum == 0)
	return exportActivityView{ok: ok, curSum: curSum, prevSum: prev.JobsCreated + prev.JobsSucceeded + prev.JobsFailed + prev.Rows + prev.Bytes, created: cur.JobsCreated, succeeded: cur.JobsSucceeded, failed: cur.JobsFailed, rows: cur.Rows, prevJobs: prev.JobsCreated}
}

var exportActivityRules = []commentRule[exportActivityState]{
	{state: exportActivityAllQuietBoth, when: func(rc *reportContext) bool {
		v := exportActivityViewFor(rc)
		return v.ok && v.curSum == 0 && v.prevSum == 0
	}, tpl: "两个周期都没有导出作业，导出区安静着，等第一份导出需求来敲门。"},
	{state: exportActivityQuietAfterActive, when: func(rc *reportContext) bool {
		v := exportActivityViewFor(rc)
		return v.ok && v.curSum == 0 && v.prevSum > 0
	}, tpl: "本期没有新的导出作业，上期还有 {prevJobs} 份导出，先歇一会儿。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"prevJobs": fmtCount(exportActivityViewFor(rc).prevJobs)}
	}},
	{state: exportActivityAllFailed, when: func(rc *reportContext) bool {
		v := exportActivityViewFor(rc)
		return v.ok && v.curSum > 0 && v.created > 0 && v.failed > 0 && v.failed == v.created
	}, tpl: "本期 {jobs} 个导出作业都没能成功，这一轮先空手而归。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"jobs": fmtCount(exportActivityViewFor(rc).created)}
	}},
	{state: exportActivitySomeFailed, when: func(rc *reportContext) bool {
		v := exportActivityViewFor(rc)
		return v.ok && v.curSum > 0 && v.created > 0 && v.failed > 0 && v.succeeded > 0
	}, tpl: "本期导出已有 {succeeded} 个成功、{failed} 个失败，进度有喜有忧。", vars: func(rc *reportContext) map[string]string {
		v := exportActivityViewFor(rc)
		return map[string]string{"succeeded": fmtCount(v.succeeded), "failed": fmtCount(v.failed)}
	}},
	{state: exportActivityFailedPending, when: func(rc *reportContext) bool {
		v := exportActivityViewFor(rc)
		return v.ok && v.curSum > 0 && v.created > 0 && v.failed > 0 && v.succeeded == 0 && v.failed < v.created
	}, tpl: "本期已有 {failed} 个导出作业失败，其余还在处理，先等下一轮。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"failed": fmtCount(exportActivityViewFor(rc).failed)}
	}},
	{state: exportActivityAllSucceeded, when: func(rc *reportContext) bool {
		v := exportActivityViewFor(rc)
		return v.ok && v.curSum > 0 && v.created > 0 && v.failed == 0 && v.succeeded == v.created
	}, tpl: "本期 {jobs} 个导出作业全部成功，共导出 {rows} 行数据，收成不错。", vars: func(rc *reportContext) map[string]string {
		v := exportActivityViewFor(rc)
		return map[string]string{"jobs": fmtCount(v.created), "rows": fmtCount(v.rows)}
	}},
	{state: exportActivityAllPending, when: func(rc *reportContext) bool {
		v := exportActivityViewFor(rc)
		return v.ok && v.curSum > 0 && v.created > 0 && v.failed == 0 && v.succeeded == 0
	}, tpl: "本期 {jobs} 个导出作业还在处理中，结果先留个悬念。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"jobs": fmtCount(exportActivityViewFor(rc).created)}
	}},
	{state: exportActivityPartialSucceeded, when: func(rc *reportContext) bool {
		v := exportActivityViewFor(rc)
		return v.ok && v.curSum > 0 && v.created > 0 && v.failed == 0 && v.succeeded > 0 && v.succeeded < v.created
	}, tpl: "本期已有 {succeeded} 个导出作业成功，其余还在处理，已导出 {rows} 行。", vars: func(rc *reportContext) map[string]string {
		v := exportActivityViewFor(rc)
		return map[string]string{"succeeded": fmtCount(v.succeeded), "rows": fmtCount(v.rows)}
	}},
}

func commentExportActivity(rc *reportContext) string {
	return sectionComment(exportActivityRules, rc, exportActivityFallback)
}

// ── 32. ops_actions · 操作日志分布 ──────────────────────────────────

type opsActionsState string

const (
	opsActionsEmpty          opsActionsState = "EMPTY"
	opsActionsOtherLeads     opsActionsState = "OTHER_LEADS"
	opsActionsActionDominant opsActionsState = "ACTION_DOMINANT"
	opsActionsTieTop         opsActionsState = "TIE_TOP"
	opsActionsActionLead     opsActionsState = "ACTION_LEAD"
)

var opsActionsStates = []opsActionsState{opsActionsEmpty, opsActionsOtherLeads, opsActionsActionDominant, opsActionsTieTop, opsActionsActionLead}

const opsActionsFallback = "操作日志分布出现暂未覆盖的数据组合，先以栏内数字为准。"

type opsActionsView struct {
	ok        bool
	total     int64
	topAction int64
	other     int64
	topValue  int64
	tieCount  int
}

func opsActionsViewFor(rc *reportContext) opsActionsView {
	op := rc.facts.Ops
	ok := op.Total >= 0
	values := make([]int64, 0, len(op.Actions)+1)
	var shown int64
	for _, action := range op.Actions {
		if action.Value < 0 {
			ok = false
		}
		shown += action.Value
		values = append(values, action.Value)
	}
	other := op.Total - shown
	if other < 0 {
		ok = false
	}
	if op.Total == 0 {
		if len(op.Actions) != 0 || shown != 0 {
			ok = false
		}
	} else if len(op.Actions) == 0 {
		ok = false
	}
	topAction, _, _ := topStats(values)
	topValue := topAction
	buckets := append([]int64(nil), values...)
	if other > 0 {
		buckets = append(buckets, other)
		if other > topValue {
			topValue = other
		}
	}
	tieCount := 0
	for _, bucket := range buckets {
		if bucket == topValue {
			tieCount++
		}
	}
	return opsActionsView{ok: ok, total: op.Total, topAction: topAction, other: other, topValue: topValue, tieCount: tieCount}
}

var opsActionsRules = []commentRule[opsActionsState]{
	{state: opsActionsEmpty, when: func(rc *reportContext) bool { v := opsActionsViewFor(rc); return v.ok && v.total == 0 }, tpl: "本期没有新的操作日志，后台安安静静，像按了暂停键。"},
	{state: opsActionsOtherLeads, when: func(rc *reportContext) bool {
		v := opsActionsViewFor(rc)
		return v.ok && v.other > v.topAction
	}, tpl: "操作类型很分散，其他类合计 {other} 条最多，占 {share}，后台很热闹。", vars: func(rc *reportContext) map[string]string {
		v := opsActionsViewFor(rc)
		return map[string]string{"other": fmtCount(v.other), "share": fmtPct(v.other, v.total)}
	}},
	{state: opsActionsActionDominant, when: func(rc *reportContext) bool {
		v := opsActionsViewFor(rc)
		return v.ok && v.topAction*2 > v.total
	}, tpl: "本期 {total} 条操作里，同一项占 {top} 条，高达 {share}。", vars: func(rc *reportContext) map[string]string {
		v := opsActionsViewFor(rc)
		return map[string]string{"total": fmtCount(v.total), "top": fmtCount(v.topAction), "share": fmtPct(v.topAction, v.total)}
	}},
	{state: opsActionsTieTop, when: func(rc *reportContext) bool {
		v := opsActionsViewFor(rc)
		return v.ok && v.tieCount >= 2
	}, tpl: "操作分布很均衡，榜上 {tieCount} 项并列最多，各有 {top} 条。", vars: func(rc *reportContext) map[string]string {
		v := opsActionsViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.tieCount)), "top": fmtCount(v.topValue)}
	}},
	{state: opsActionsActionLead, when: func(rc *reportContext) bool {
		v := opsActionsViewFor(rc)
		return v.ok && v.tieCount == 1
	}, tpl: "本期共 {total} 条操作，单项最多 {top} 条，占 {share}。", vars: func(rc *reportContext) map[string]string {
		v := opsActionsViewFor(rc)
		return map[string]string{"total": fmtCount(v.total), "top": fmtCount(v.topAction), "share": fmtPct(v.topAction, v.total)}
	}},
}

func commentOpsActions(rc *reportContext) string {
	return sectionComment(opsActionsRules, rc, opsActionsFallback)
}

// ── 33. source_health · 上游数据源新鲜度 ────────────────────────────

type sourceHealthState string

const (
	sourceHealthEmpty             sourceHealthState = "EMPTY"
	sourceHealthAllStale          sourceHealthState = "ALL_STALE"
	sourceHealthAllUnknown        sourceHealthState = "ALL_UNKNOWN"
	sourceHealthAllOKWatch        sourceHealthState = "ALL_OK_WATCH"
	sourceHealthAllOKClear        sourceHealthState = "ALL_OK_CLEAR"
	sourceHealthStaleAndOK        sourceHealthState = "STALE_AND_OK"
	sourceHealthStaleAndUnknown   sourceHealthState = "STALE_AND_UNKNOWN"
	sourceHealthStaleUnknownAndOK sourceHealthState = "STALE_UNKNOWN_AND_OK"
	sourceHealthOKWithUnknown     sourceHealthState = "OK_WITH_UNKNOWN"
)

var sourceHealthStates = []sourceHealthState{sourceHealthEmpty, sourceHealthAllStale, sourceHealthAllUnknown, sourceHealthAllOKWatch, sourceHealthAllOKClear, sourceHealthStaleAndOK, sourceHealthStaleAndUnknown, sourceHealthStaleUnknownAndOK, sourceHealthOKWithUnknown}

const sourceHealthFallback = "上游数据源新鲜度出现暂未覆盖的数据组合，先以表内状态为准。"

type sourceHealthView struct {
	ok           bool
	n            int
	okCount      int
	staleCount   int
	unknownCount int
	watch        int
}

func sourceHealthViewFor(rc *reportContext) sourceHealthView {
	rows := rc.facts.OJIState.SourceHealth
	view := sourceHealthView{ok: true, n: len(rows)}
	for _, row := range rows {
		if row.ConsecutiveEmpty < 0 || row.ConsecutiveFailed < 0 {
			view.ok = false
		}
		switch row.Status {
		case "ok":
			view.okCount++
		case "stale":
			view.staleCount++
		default:
			view.unknownCount++
		}
		if row.ConsecutiveEmpty > 0 || row.ConsecutiveFailed > 0 {
			view.watch++
		}
	}
	return view
}

var sourceHealthRules = []commentRule[sourceHealthState]{
	{state: sourceHealthEmpty, when: func(rc *reportContext) bool { v := sourceHealthViewFor(rc); return v.ok && v.n == 0 }, tpl: "目前还没有上游健康观测，各数据源的状态先留白，等第一次观测来点亮。"},
	{state: sourceHealthAllStale, when: func(rc *reportContext) bool {
		v := sourceHealthViewFor(rc)
		return v.ok && v.n > 0 && v.staleCount == v.n
	}, tpl: "目前 {n} 个上游数据源都处于停更，数据更新暂时按下了暂停键。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"n": fmtCount(int64(sourceHealthViewFor(rc).n))}
	}},
	{state: sourceHealthAllUnknown, when: func(rc *reportContext) bool {
		v := sourceHealthViewFor(rc)
		return v.ok && v.n > 0 && v.unknownCount == v.n
	}, tpl: "目前 {n} 个上游数据源状态还未知，先等下一次观测来点亮。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"n": fmtCount(int64(sourceHealthViewFor(rc).n))}
	}},
	{state: sourceHealthAllOKWatch, when: func(rc *reportContext) bool {
		v := sourceHealthViewFor(rc)
		return v.ok && v.okCount == v.n && v.watch > 0
	}, tpl: "目前 {n} 个上游都正常，{watch} 个仍有空窗或失败记录，多留意。", vars: func(rc *reportContext) map[string]string {
		v := sourceHealthViewFor(rc)
		return map[string]string{"n": fmtCount(int64(v.n)), "watch": fmtCount(int64(v.watch))}
	}},
	{state: sourceHealthAllOKClear, when: func(rc *reportContext) bool {
		v := sourceHealthViewFor(rc)
		return v.ok && v.okCount == v.n && v.watch == 0
	}, tpl: "目前 {n} 个上游数据源都正常更新，没有异常提醒，数据通道很稳。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"n": fmtCount(int64(sourceHealthViewFor(rc).n))}
	}},
	{state: sourceHealthStaleAndOK, when: func(rc *reportContext) bool {
		v := sourceHealthViewFor(rc)
		return v.ok && v.staleCount > 0 && v.okCount > 0 && v.unknownCount == 0
	}, tpl: "目前 {ok} 个上游正常、{stale} 个停更，数据更新有喜有忧。", vars: func(rc *reportContext) map[string]string {
		v := sourceHealthViewFor(rc)
		return map[string]string{"ok": fmtCount(int64(v.okCount)), "stale": fmtCount(int64(v.staleCount))}
	}},
	{state: sourceHealthStaleAndUnknown, when: func(rc *reportContext) bool {
		v := sourceHealthViewFor(rc)
		return v.ok && v.staleCount > 0 && v.unknownCount > 0 && v.okCount == 0
	}, tpl: "目前 {stale} 个上游停更、{unknown} 个未知，暂时没有全正常的数据源。", vars: func(rc *reportContext) map[string]string {
		v := sourceHealthViewFor(rc)
		return map[string]string{"stale": fmtCount(int64(v.staleCount)), "unknown": fmtCount(int64(v.unknownCount))}
	}},
	{state: sourceHealthStaleUnknownAndOK, when: func(rc *reportContext) bool {
		v := sourceHealthViewFor(rc)
		return v.ok && v.staleCount > 0 && v.okCount > 0 && v.unknownCount > 0
	}, tpl: "上游 {ok} 正常、{stale} 停更、{unknown} 未知，整体仍在运转。", vars: func(rc *reportContext) map[string]string {
		v := sourceHealthViewFor(rc)
		return map[string]string{"ok": fmtCount(int64(v.okCount)), "stale": fmtCount(int64(v.staleCount)), "unknown": fmtCount(int64(v.unknownCount))}
	}},
	{state: sourceHealthOKWithUnknown, when: func(rc *reportContext) bool {
		v := sourceHealthViewFor(rc)
		return v.ok && v.staleCount == 0 && v.okCount > 0 && v.unknownCount > 0
	}, tpl: "目前 {ok} 个上游正常、{unknown} 个未知，整体还在运转，等观测补齐。", vars: func(rc *reportContext) map[string]string {
		v := sourceHealthViewFor(rc)
		return map[string]string{"ok": fmtCount(int64(v.okCount)), "unknown": fmtCount(int64(v.unknownCount))}
	}},
}

func commentSourceHealth(rc *reportContext) string {
	return sectionComment(sourceHealthRules, rc, sourceHealthFallback)
}
