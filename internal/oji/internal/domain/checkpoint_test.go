package domain_test

// 增量 checkpoint 口径测试（W3c-08；I-168）。
//
// 为什么值得单测：checkpoint 是**跨次抓取的唯一状态**，推错一次就会永久丢数据
// （推太前 → 跳过中间提交；推回退 → 每次全量重抓）。所以这里把 CF=提交号、
// AT=epoch 秒、只前进不回退、未定平台保持原值四条分别钉死，另外钉住**推进边界**：
// 仍在评测的行虽然已经入库（UNKNOWN），但 checkpoint 必须停在它下面——越过它，下一轮
// 增量就从它上面开始，这条提交的真实结果再也改正不回来。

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
	if got := domain.CheckpointAfter("CODEFORCES", "", submissions, nil); got != "1700000011" {
		t.Fatalf("checkpoint = %q, want 1700000011（取最大提交号）", got)
	}
	// 平台名大小写不敏感：job 行是 DB 枚举，fetcher 报的是 PascalCase。
	if got := domain.CheckpointAfter("CodeForces", "", submissions, nil); got != "1700000011" {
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
	if got := domain.CheckpointAfter("ATCODER", "", submissions, nil); got != "1700000400" {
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
			if got := domain.CheckpointAfter(tc.platform, tc.previous, tc.submissions, nil); got != tc.want {
				t.Fatalf("checkpoint = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestCheckpointAfterStopsBelowUnfinishedRows covers 推进边界：评测中的行已经以 UNKNOWN
// 入库，但 checkpoint 必须停在它上面——否则增量下一轮从它之后开始，这一行再也抓不到，
// UNKNOWN 也就永远改不成真实 verdict。
func TestCheckpointAfterStopsBelowUnfinishedRows(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		platform string
		previous string
		applied  []domain.CheckpointSubmission
		pending  []domain.CheckpointSubmission
		want     string
	}{
		{
			// 最新一条还在评测：断点只能落到已判定的最后一条。
			name: "cf newest row unfinished", platform: "CODEFORCES", previous: "100",
			applied: []domain.CheckpointSubmission{checkpointAt("104", 1_700_000_104)},
			pending: []domain.CheckpointSubmission{checkpointAt("105", 1_700_000_105)},
			want:    "104",
		},
		{
			// 中间一条还在评测：比它新的已判定行也不能被断点覆盖。
			name: "cf middle row unfinished", platform: "CODEFORCES", previous: "100",
			applied: []domain.CheckpointSubmission{
				checkpointAt("110", 1_700_000_110), checkpointAt("108", 1_700_000_108)},
			pending: []domain.CheckpointSubmission{checkpointAt("109", 1_700_000_109)},
			want:    "108",
		},
		{
			// 整批都在评测：断点保持原值（不回退）。
			name: "cf whole batch unfinished", platform: "CODEFORCES", previous: "104",
			pending: []domain.CheckpointSubmission{checkpointAt("105", 1_700_000_105)},
			want:    "104",
		},
		{
			// 待完成行解析不了：退回只按已判定行推进。
			name: "cf unparsable pending row", platform: "CODEFORCES", previous: "100",
			applied: []domain.CheckpointSubmission{checkpointAt("105", 1_700_000_105)},
			pending: []domain.CheckpointSubmission{{ExternalSubmitID: "not-a-number"}},
			want:    "105",
		},
		{
			// AtCoder 的断点是 from_second 下界（含）：最早未完成行之前的最大已判定秒。
			name: "at unfinished row caps the epoch", platform: "ATCODER", previous: "1700000100",
			applied: []domain.CheckpointSubmission{
				checkpointAt("9001", 1_700_000_200), checkpointAt("9000", 1_700_000_150)},
			pending: []domain.CheckpointSubmission{checkpointAt("9002", 1_700_000_250)},
			want:    "1700000200",
		},
		{
			// 同一秒一完成一未完成：这一秒不能算进断点，下一轮从该秒（含）重抓。
			name: "at applied row in the pending second", platform: "ATCODER", previous: "1700000100",
			applied: []domain.CheckpointSubmission{checkpointAt("9001", 1_700_000_250)},
			pending: []domain.CheckpointSubmission{checkpointAt("9002", 1_700_000_250)},
			want:    "1700000100",
		},
		{
			// 未定口径的平台（NC/LC）连 pending 也不改原值。
			name: "undefined platform keeps previous", platform: "NOWCODER", previous: "existing",
			applied: []domain.CheckpointSubmission{checkpointAt("1700000011", 1_700_000_011)},
			pending: []domain.CheckpointSubmission{checkpointAt("1700000012", 1_700_000_012)},
			want:    "existing",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := domain.CheckpointAfter(tc.platform, tc.previous, tc.applied, tc.pending); got != tc.want {
				t.Fatalf("checkpoint = %q, want %q（applied=%v pending=%v）", got, tc.want, tc.applied, tc.pending)
			}
		})
	}
}

// TestCheckpointAfterKeepsUndefinedPlatforms covers NC/LC 由 fetcher 约定（当前保持原值）.
func TestCheckpointAfterKeepsUndefinedPlatforms(t *testing.T) {
	t.Parallel()
	submissions := []domain.CheckpointSubmission{checkpointAt("1700000011", 1_700_000_011)}
	for _, platform := range []string{"NOWCODER", "LEETCODE", "LUOGU", "QOJ"} {
		if got := domain.CheckpointAfter(platform, "existing", submissions, nil); got != "existing" {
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
