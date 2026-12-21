package app_test

// 牛客判定与 checkpoint 的联合行为（《数据从哪里来》）：
// 运行期中文终态（浮点错误/段错误/执行出错）是已判定行，可推进断点；
// VOJ 网络请求失败与 Compiling 仍是 pending，断点必须停在它们下面等待下一轮重抓。

import (
	"strconv"
	"testing"
	"time"

	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/oji/internal/domain"
)

func TestNowCoderVerdictPendingDrivesCheckpoint(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  []string // newest first, run ids 106,105,104
		want string
	}{
		{name: "runtime error aliases are terminal and advance", raw: []string{"执行出错", "浮点错误", "段错误"}, want: "106"},
		{name: "voj network failure is pending and caps checkpoint", raw: []string{"VOJ网络请求失败", "答案正确", "答案正确"}, want: "105"},
		{name: "compiling is pending and caps checkpoint", raw: []string{"Compiling", "执行出错", "答案正确"}, want: "105"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var applied, pending []domain.CheckpointSubmission
			for i, verdict := range tc.raw {
				sub := domain.CheckpointSubmission{
					ExternalSubmitID: strconv.Itoa(106 - i),
					SubmittedAt:      time.Unix(int64(1_700_000_106-i), 0).UTC(),
				}
				if ojdataapp.PendingVerdict(verdict) {
					pending = append(pending, sub)
				} else {
					applied = append(applied, sub)
				}
			}
			if got := domain.CheckpointAfter(domain.CheckpointPlatformNowCoder, "", applied, pending); got != tc.want {
				t.Fatalf("checkpoint = %q, want %q (applied=%v pending=%v)", got, tc.want, applied, pending)
			}
		})
	}
}
