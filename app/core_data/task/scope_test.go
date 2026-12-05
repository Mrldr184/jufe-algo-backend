package task

import "testing"

// TestActiveRefreshConflictCondition 锁死刷新范围重叠语义：
// 全平台任务与任何活跃任务冲突；单平台任务与「全平台或同平台」活跃任务冲突。
func TestActiveRefreshConflictCondition(t *testing.T) {
	condition, args := ActiveRefreshConflictCondition("")
	if condition != "TRUE" {
		t.Fatalf("full refresh condition = %q", condition)
	}
	if len(args) != 0 {
		t.Fatalf("full refresh args = %v, want empty", args)
	}

	condition, args = ActiveRefreshConflictCondition(" AtCoder ")
	if condition != "(platform = ? OR platform = '')" {
		t.Fatalf("platform refresh condition = %q", condition)
	}
	if len(args) != 1 || args[0] != "AtCoder" {
		t.Fatalf("platform refresh args = %v", args)
	}
}
