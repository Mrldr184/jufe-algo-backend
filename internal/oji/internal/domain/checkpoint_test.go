package domain_test

// 增量 checkpoint 口径测试（W3c-08；I-168）。
//
// 为什么值得单测：checkpoint 是**跨次抓取的唯一状态**，推错一次就会永久丢数据
// （推太前 → 跳过中间提交；推回退 → 每次全量重抓）。所以这里把 CF=提交号、
// AT=epoch 秒、只前进不回退、未定平台保持原值四条分别钉死。

import (
	"testing"
	"time"

	"jufe-algo/internal/oji/internal/domain"
)

// checkpointAt builds one submission input for the checkpoint rule.
func checkpointAt(id string, epochSecond int64) domain.CheckpointSubmission {
	return domain.CheckpointSubmission{
		ExternalSubmitID: id,
		SubmittedAt:      time.Unix(epochSecond, 0).UTC(),
	}
}

// TestCheckpointAfterCodeforcesUsesNewestSubmitID covers CF=最新提交号（十进制）.
func TestCheckpointAfterCodeforcesUsesNewestSubmitID(t *testing.T) {
	t.Parallel()
	submissions := []domain.CheckpointSubmission{
		checkpointAt("1700000003", 1_700_000_003),
		checkpointAt("1700000011", 1_700_000_011),
		checkpointAt("1700000007", 1_700_000_007),
	}
	if got := domain.CheckpointAfter("CODEFORCES", "", submissions); got != "1700000011" {
		t.Fatalf("checkpoint = %q, want 1700000011（取最大提交号）", got)
	}
	// 平台名大小写不敏感：job 行是 DB 枚举，fetcher 报的是 PascalCase。
	if got := domain.CheckpointAfter("CodeForces", "", submissions); got != "1700000011" {
		t.Fatalf("PascalCase checkpoint = %q, want 1700000011", got)
	}
}

// TestCheckpointAfterAtCoderUsesEpochSecond covers AT=最新提交 epoch 秒（from_second）.
func TestCheckpointAfterAtCoderUsesEpochSecond(t *testing.T) {
	t.Parallel()
	submissions := []domain.CheckpointSubmission{
		checkpointAt("9001", 1_700_000_100),
		checkpointAt("9002", 1_700_000_400),
		checkpointAt("9003", 1_700_000_200),
	}
	if got := domain.CheckpointAfter("ATCODER", "", submissions); got != "1700000400" {
		t.Fatalf("checkpoint = %q, want 1700000400（epoch 秒，不是提交号）", got)
	}
}

// TestCheckpointAfterNeverRegresses covers 只前进不回退（空批次/乱序/异常都保留旧值）.
func TestCheckpointAfterNeverRegresses(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		platform    string
		previous    string
		submissions []domain.CheckpointSubmission
		want        string
	}{
		{name: "cf empty batch", platform: "CODEFORCES", previous: "1700000011", want: "1700000011"},
		{name: "cf older rows only", platform: "CODEFORCES", previous: "1700000011",
			submissions: []domain.CheckpointSubmission{checkpointAt("1700000003", 1)}, want: "1700000011"},
		{name: "cf unparsable id", platform: "CODEFORCES", previous: "1700000011",
			submissions: []domain.CheckpointSubmission{checkpointAt("not-a-number", 1)}, want: "1700000011"},
		{name: "at empty batch", platform: "ATCODER", previous: "1700000400", want: "1700000400"},
		{name: "at zero time", platform: "ATCODER", previous: "1700000400",
			submissions: []domain.CheckpointSubmission{{ExternalSubmitID: "9001"}}, want: "1700000400"},
		{name: "at older epoch", platform: "ATCODER", previous: "1700000400",
			submissions: []domain.CheckpointSubmission{checkpointAt("9001", 1_700_000_100)}, want: "1700000400"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := domain.CheckpointAfter(tc.platform, tc.previous, tc.submissions); got != tc.want {
				t.Fatalf("checkpoint = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestCheckpointAfterKeepsUndefinedPlatforms covers NC/LC 由 fetcher 约定（当前保持原值）.
func TestCheckpointAfterKeepsUndefinedPlatforms(t *testing.T) {
	t.Parallel()
	submissions := []domain.CheckpointSubmission{checkpointAt("1700000011", 1_700_000_011)}
	for _, platform := range []string{"NOWCODER", "LEETCODE", "LUOGU", "QOJ"} {
		if got := domain.CheckpointAfter(platform, "existing", submissions); got != "existing" {
			t.Fatalf("%s checkpoint = %q, want existing（未定口径保持原值）", platform, got)
		}
	}
}

// TestNeedsFullFetch covers 全量判定：pending_full_sync / BIND / REBUILD.
func TestNeedsFullFetch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		kind     string
		pending  bool
		wantFull bool
	}{
		{kind: "CRON", pending: false, wantFull: false},
		{kind: "MANUAL", pending: false, wantFull: false},
		{kind: "CRON", pending: true, wantFull: true},
		{kind: "MANUAL", pending: true, wantFull: true},
		{kind: "BIND", pending: false, wantFull: true},
		{kind: "REBUILD", pending: false, wantFull: true},
		{kind: " bind ", pending: false, wantFull: true},
	}
	for _, tc := range cases {
		if got := domain.NeedsFullFetch(tc.kind, tc.pending); got != tc.wantFull {
			t.Fatalf("NeedsFullFetch(%q, %v) = %v, want %v", tc.kind, tc.pending, got, tc.wantFull)
		}
	}
}
