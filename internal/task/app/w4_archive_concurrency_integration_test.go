//go:build integration

package app_test

// W4 独立测试（C1）· B 归档与确认并发（06 W4-05；08 §2.11-4；07 §3.7 行锁）。
//
// 真 PG + 两个 goroutine 同时 archive / manual-check。任务行锁保证结果只有两种：
//   ① 确认先提交 → 归档快照包含该确认；
//   ② 归档先提交 → 确认拿到 409。
// 任何第三种结果（确认丢失、快照缺失、双归档行）都是缺陷。
// 只对 PostgreSQL 瞬时错误（55P03/40001/40P01）做最多 3 次有界重试，不 sleep。
//
// 规范条款见 .tmp/lead/TEST-PLAN-W4.md 的 T-B05。

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	taskapp "jufe-algo/internal/task/app"
	taskdomain "jufe-algo/internal/task/internal/domain"
)

const w4ConcurrencyTrials = 10

// w4Transient reports PostgreSQL transient errors worth a bounded retry.
func w4Transient(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "55P03", "40001", "40P01": // lock_not_available / serialization_failure / deadlock_detected
			return true
		}
	}
	return false
}

// TestW4ArchiveCheckConcurrency covers T-B05.
func TestW4ArchiveCheckConcurrency(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	stack := newTaskStack(t, now)
	org := stack.Org
	adminID, aliceID := w4NewUserID(), w4NewUserID()
	classID := w4NewClassID()
	org.addUser(adminID, "管理员", "ADMIN", "ACTIVE")
	org.addUser(aliceID, "Alice", "STUDENT", "ACTIVE")
	org.addClass(classID, "计科2305", []string{aliceID})
	admin := w4Actor(adminID, authz.RoleAdmin, "管理员")
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	due := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)

	checkSucceeded, checkRejected := 0, 0
	for trial := 0; trial < w4ConcurrencyTrials; trial++ {
		var archiveErr, checkErr error
		var taskID, manualItemID string
		// Bounded retry for transient DB errors only; each attempt starts from a
		// fresh task so a rolled-back attempt cannot leak state.
		for attempt := 1; ; attempt++ {
			created, err := stack.Service.Create(context.Background(), admin, w4ClassInput(classID, start, due, []taskdomain.ItemInput{
				{Type: "MANUAL", ManualTitle: "并发确认项"},
			}))
			requireNoError(t, err, "create concurrency task")
			taskID = created.ID
			detail, err := stack.Service.Get(context.Background(), admin, taskID)
			requireNoError(t, err, "detail concurrency task")
			manualItemID = detail.Task.Items[0].ID

			var wg sync.WaitGroup
			startGate := make(chan struct{})
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-startGate
				_, archiveErr = stack.Service.Archive(context.Background(), admin, taskID)
			}()
			go func() {
				defer wg.Done()
				<-startGate
				_, checkErr = stack.Service.ManualCheck(context.Background(), admin, taskapp.ManualCheckInput{
					TaskID: taskID, ItemID: manualItemID, UserID: aliceID, Checked: true, Note: "并发确认",
				})
			}()
			close(startGate)
			wg.Wait()

			if !w4Transient(archiveErr) && !w4Transient(checkErr) {
				break
			}
			if attempt >= 3 {
				t.Fatalf("trial %d: transient errors repeated 3 times: archive=%v check=%v", trial, archiveErr, checkErr)
			}
			t.Logf("trial %d attempt %d: transient error, retrying task: archive=%v check=%v", trial, attempt, archiveErr, checkErr)
		}

		if archiveErr != nil {
			t.Fatalf("trial %d: archive must always succeed: %v", trial, archiveErr)
		}
		if checkErr != nil {
			// The only allowed failure is the 409 pre-condition after archiving.
			requireProblem(t, checkErr, problem.FailedPrecondition, 409)
			checkRejected++
			if checks := stack.manualCheckCount(t, taskID); checks != 0 {
				t.Fatalf("trial %d: rejected check left %d row(s)", trial, checks)
			}
		} else {
			checkSucceeded++
			if checks := stack.manualCheckCount(t, taskID); checks != 1 {
				t.Fatalf("trial %d: successful check rows = %d, want 1", trial, checks)
			}
		}

		if status := stack.taskStatus(t, taskID); status != taskdomain.StatusArchived {
			t.Fatalf("trial %d: status = %q, want ARCHIVED", trial, status)
		}
		if count := stack.archiveRowCount(t, taskID); count != 1 {
			t.Fatalf("trial %d: archive rows = %d, want exactly 1", trial, count)
		}
		raw, _, _ := stack.archiveRow(t, taskID)
		snapshot, err := taskdomain.ParseSnapshot(raw)
		requireNoError(t, err, "parse snapshot")
		if snapshot.MemberCount() != 1 || len(snapshot.Items) != 1 {
			t.Fatalf("trial %d: snapshot shape members=%d items=%d", trial, snapshot.MemberCount(), len(snapshot.Items))
		}
		progress, ok := snapshot.ProgressOf(aliceID)
		if !ok {
			t.Fatalf("trial %d: alice missing from snapshot", trial)
		}
		wantDone := 0
		if checkErr == nil {
			wantDone = 1
		}
		if progress.DoneItems != wantDone || progress.Completed != (wantDone == 1) {
			t.Fatalf("trial %d: snapshot progress done=%d completed=%v, want done=%d (checkErr=%v)",
				trial, progress.DoneItems, progress.Completed, wantDone, checkErr)
		}
		if checkErr == nil && progress.Source[manualItemID] != taskdomain.SourceManual {
			t.Fatalf("trial %d: snapshot source = %q, want MANUAL", trial, progress.Source[manualItemID])
		}
		wantTotal := taskdomain.Totals{Done: wantDone, Total: 1, Percent: wantDone * 100}
		if snapshot.Totals != wantTotal {
			t.Fatalf("trial %d: snapshot totals = %+v, want %+v", trial, snapshot.Totals, wantTotal)
		}
	}
	t.Logf("concurrency invariant held for %d trials: check succeeded=%d, check 409=%d", w4ConcurrencyTrials, checkSucceeded, checkRejected)
}
