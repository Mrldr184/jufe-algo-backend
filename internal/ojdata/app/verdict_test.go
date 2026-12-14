package app_test

import (
	"testing"

	"jufe-algo/internal/ojdata/app"
)

// TestPendingVerdictIsTheExportedSeam pins the predicate the OJI sync pipeline asks
// before it advances the incremental checkpoint (08 §2.7-2). The detailed table
// lives in the domain test; here we only prove the exported seam stays wired to it.
func TestPendingVerdictIsTheExportedSeam(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"", "TESTING", "Judging", "判题中", "正在评测", "IN QUEUE"} {
		if !app.PendingVerdict(raw) {
			t.Fatalf("PendingVerdict(%q) = false, want true（评测中必须停在断点之上）", raw)
		}
	}
	for _, raw := range []string{"OK", "答案正确", "WRONG_ANSWER", "A_16", "HACKED"} {
		if app.PendingVerdict(raw) {
			t.Fatalf("PendingVerdict(%q) = true, want false（终态/未知状态不得卡住断点）", raw)
		}
	}
}
