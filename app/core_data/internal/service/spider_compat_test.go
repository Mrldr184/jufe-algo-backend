package service

import (
	"encoding/json"
	"testing"
	"time"

	"jufe-algo/app/core_data/internal/data/model"
)

// TestExternalSyncStatusText 对外兼容：内部 idle 映射为 never，其余同名（前端 ChangeProfile 轮询口径）。
func TestExternalSyncStatusText(t *testing.T) {
	cases := map[string]string{
		"":                            "never",
		model.SpiderSyncStatusIdle:    "never",
		model.SpiderSyncStatusQueued:  "queued",
		model.SpiderSyncStatusRunning: "running",
		model.SpiderSyncStatusSuccess: "success",
		model.SpiderSyncStatusFailed:  "failed",
	}
	for internal, want := range cases {
		if got := externalSyncStatusText(internal); got != want {
			t.Fatalf("externalSyncStatusText(%q) = %q, want %q", internal, got, want)
		}
	}
}

// TestExternalJobStatus 对外兼容：内部 expired 映射为 failed，其余同名。
func TestExternalJobStatus(t *testing.T) {
	cases := map[string]string{
		model.SpiderJobStatusQueued:  "queued",
		model.SpiderJobStatusRunning: "running",
		model.SpiderJobStatusSuccess: "success",
		model.SpiderJobStatusFailed:  "failed",
		model.SpiderJobStatusExpired: "failed",
	}
	for internal, want := range cases {
		if got := externalJobStatus(internal); got != want {
			t.Fatalf("externalJobStatus(%q) = %q, want %q", internal, got, want)
		}
	}
}

// TestNormalizeJobsStatusFilter failed 过滤必须同时命中内部 expired（对外都展示为 failed）。
func TestNormalizeJobsStatusFilter(t *testing.T) {
	condition, args := normalizeJobsStatusFilter("failed")
	if condition != "status IN ('failed','expired')" || args != nil {
		t.Fatalf("failed filter = (%q,%v), want status IN ('failed','expired')", condition, args)
	}
	condition, args = normalizeJobsStatusFilter("expired")
	if condition != "status IN ('failed','expired')" {
		t.Fatalf("expired alias filter = %q, want 同 failed", condition)
	}
	for _, status := range []string{"queued", "running", "success"} {
		condition, args = normalizeJobsStatusFilter(status)
		if condition != "status = ?" || len(args) != 1 || args[0] != status {
			t.Fatalf("%s filter = (%q,%v)", status, condition, args)
		}
	}
	if condition, _ := normalizeJobsStatusFilter(""); condition != "" {
		t.Fatalf("空过滤 condition = %q, want 空", condition)
	}
}

// TestJobToPbCompatibilityMapping 锁死 Job proto 字段的近似映射（不改 api proto）：
// expired→failed、requesterId←requested_by、needAll←kind!='cron'、currentPlatform←platform、
// totalPlatforms/finishedPlatforms 的单平台近似、error←error_message、updatedAt←finishedAt。
func TestJobToPbCompatibilityMapping(t *testing.T) {
	started := time.Unix(1000, 0)
	finished := time.Unix(2000, 0)
	job := model.SpiderRefreshJob{
		ID:           9,
		UserID:       7,
		Platform:     "AtCoder",
		Kind:         model.SpiderJobKindManual,
		Source:       "manual",
		RequestedBy:  3,
		Status:       model.SpiderJobStatusExpired,
		CreatedAt:    time.Unix(500, 0),
		StartedAt:    &started,
		FinishedAt:   &finished,
		ErrorCode:    "expired",
		ErrorMessage: "长时间未推进",
	}
	pb := jobToPb(job, true)
	if pb.Status != "failed" {
		t.Fatalf("expired 对外 status = %q, want failed", pb.Status)
	}
	if pb.RequesterId != 3 || pb.CurrentPlatform != "AtCoder" || !pb.NeedAll {
		t.Fatalf("jobToPb 映射 = %+v", pb)
	}
	if pb.TotalPlatforms != 1 || pb.FinishedPlatforms != 0 {
		t.Fatalf("total/finished = %d/%d, want 1/0（单平台未成功）", pb.TotalPlatforms, pb.FinishedPlatforms)
	}
	if pb.Error != "长时间未推进" {
		t.Fatalf("error = %q, want error_message", pb.Error)
	}
	if pb.UpdatedAt != finished.Unix() {
		t.Fatalf("updatedAt = %d, want finished_at=%d", pb.UpdatedAt, finished.Unix())
	}

	// 无权限查看错误时 error 置空（沿用旧行为）。
	hidden := jobToPb(job, false)
	if hidden.Error != "" {
		t.Fatalf("canViewError=false error = %q, want 空", hidden.Error)
	}

	// cron 增量任务 needAll=false；全平台任务 totalPlatforms=0。
	cron := jobToPb(model.SpiderRefreshJob{Status: model.SpiderJobStatusQueued, Kind: model.SpiderJobKindCron, CreatedAt: time.Unix(1, 0)}, true)
	if cron.NeedAll || cron.TotalPlatforms != 0 || cron.UpdatedAt != 1 {
		t.Fatalf("cron jobToPb = %+v", cron)
	}
}

// TestSubmitLogExternalJSONKeepsOldFieldNames 兼容项：DB 换列名后，对外 JSON 仍是 contest/problem/lang。
func TestSubmitLogExternalJSONKeepsOldFieldNames(t *testing.T) {
	row := model.SubmitLog{
		ID:          1,
		UserID:      7,
		Platform:    "CodeForces",
		SubmitID:    "s1",
		ContestID:   "2226",
		ProblemKey:  "2226-C",
		ProblemName: "2226-C Monumental",
		Language:    "GNU C++17",
		Verdict:     "AC",
		Time:        time.Unix(1700000000, 0),
	}
	pb := submitLogToPB(row)
	encoded, err := json.Marshal(pb)
	if err != nil {
		t.Fatalf("json.Marshal error = %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("json.Unmarshal error = %v", err)
	}
	for field, want := range map[string]any{
		"contest": "2226",
		"problem": "2226-C Monumental",
		"lang":    "GNU C++17",
		"status":  "AC",
	} {
		if decoded[field] != want {
			t.Fatalf("对外 JSON %q = %v, want %v（字段名与含义不得破坏）", field, decoded[field], want)
		}
	}
	if _, ok := decoded["problemName"]; ok {
		t.Fatal("对外 JSON 不应出现 DB 新列名 problemName")
	}
	if _, ok := decoded["language"]; ok {
		t.Fatal("对外 JSON 不应出现 DB 新列名 language")
	}
}

// TestStatisticDetailRecordCompatibility 兼容项：平台明细记录对外 JSON 仍是 problem/contest/lang。
func TestStatisticDetailRecordCompatibility(t *testing.T) {
	record := statisticDetailRecord(model.SubmitLog{
		ID:          1,
		Platform:    "CodeForces",
		SubmitID:    "s1",
		ContestID:   "2226",
		ProblemKey:  "2226-C",
		ProblemName: "2226-C Monumental",
		Language:    "GNU C++17",
		Verdict:     "AC",
		Time:        time.Unix(1700000000, 0),
	})
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("json.Marshal error = %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("json.Unmarshal error = %v", err)
	}
	if decoded["problem"] != "2226-C Monumental" || decoded["contest"] != "2226" || decoded["lang"] != "GNU C++17" {
		t.Fatalf("平台明细对外 JSON = %s, want problem/contest/lang 旧字段名", encoded)
	}
	if decoded["status"] != "AC" || decoded["includedInAc"] != true {
		t.Fatalf("平台明细对外 JSON 状态字段异常: %s", encoded)
	}
}
