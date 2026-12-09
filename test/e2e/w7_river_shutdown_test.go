//go:build integration

package e2e_test

// W7-R46：优雅停机必须是「HTTP → River 软停 → 退出」，且不在停机期打出 River 维护协程的
// context canceled 噪声。
//
// 规范来源：03 §1.7 / 00 §3.3 / H §8——停机顺序 HTTP Shutdown(≤10s) → River.Stop(≤15s，
// SoftStopTimeout=15s) → pgxpool.Close；River 的父 ctx 必须是**进程自己的**
// （cmd/server/serve.go serveContexts），不能是 signal.NotifyContext 产出的 ctx。
//
// 本用例跑真栈（真 PG + 真迁移 + 正式 seed + 真二进制 serve），在**跨过一次真实周期入队
// 之后**停机（river.river_job 里出现带 river:periodic_job_id 的行 = PeriodicJobEnqueuer
// 的 INSERT 事务已提交，而不是只等时钟），断言：
//  1. 进程收到优雅停机信号后 exit 0，且在 HTTP 10s + River 软停 15s 预算内退出；
//  2. 日志里没有 PeriodicJobEnqueuer + context canceled 的 ERROR；
//  3. 顺序 shutdown signal received → http stopped → river stopping → river stopped：
//     软停成功与软停超时后的 StopAndCancel 兜底（03 §1.7）两条路径，stopRiver 都打印
//     同一条 serve: river stopped，值守 grep 这一行不会因兜底而对不上。
//
// 已知边界（实测，记录在此避免误判）：River v0.45 的 Client.Stop 会取消维护服务自己的
// ctx（baseStartStop.StopInit），而 PeriodicJobEnqueuer 用 CancellableSleep 做 0~1s 错峰
// 启动（riversharedmaintenance.StaggerStart）。若停机恰好落在「获得维护领导权 + 错峰
// 窗口」内，它的首个 insertBatch 仍会用已取消的 ctx 开事务并打
// maintenance.PeriodicJobEnqueuer: Error starting transaction error="context canceled"。
// 这与调用方传哪个父 ctx 无关（改成独立 ctx 前后都能复现，5/5），只影响进程启动后数秒内的
// 冒烟/崩溃重启形态，不影响长跑进程的正常停机；要彻底消除只能改 River 的停机语义或用其
// TestOnly 开关（生产不可接受），因此本用例把停机点放在周期入队提交之后。
//
// 判据边界：本用例只验证「跨过一次周期入队之后的稳态停机无噪声」；启动错峰窗口内的上述
// ERROR 是 River v0.45 的内部行为（Client.Stop 取消 maintenance ctx + StaggerStart 0~1s），
// 不作为本用例的失败判据。
//
// 运行（必须显式给 DSN；没有 DSN 时整包 skip，PR 档无数据库，04 §9）：
//
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -p 1 -tags=integration ./test/e2e/ -run TestW7RiverShutdown -count=5 -v
//
// 信号口径（I-26）：Linux 用 SIGTERM；Windows 没有可投递的 SIGTERM，用
// CTRL_BREAK_EVENT（os.Interrupt 在 signal.NotifyContext 列表里，语义等价）。

import (
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"jufe-algo/test/testutil"
)

const (
	// w7R46AdminPassword 满足 ADR-017 的 10..128 长度策略（只用于一次性测试库）。
	w7R46AdminPassword = "w7-r46-shutdown-pass-2026" //gitleaks:allow（测试夹具，非真实凭据）

	// w7R46StopBudget 覆盖 HTTP 10s + River 软停 15s + 硬停兜底 15s，再留一点余量。
	w7R46StopBudget = 45 * time.Second

	// w7R46EnqueueWait 等首次周期入队提交（RunOnStart 作业 + 领导权获取）。
	w7R46EnqueueWait = 90 * time.Second

	// w7R46RankingPeriodicJobID 是 OJD 榜单快照的周期作业 ID（RunOnStart=true，
	// cmd/server/river_client.go ojdPeriodicJobs）。
	w7R46RankingPeriodicJobID = "ojdata-ranking-refresh"
)

// TestW7RiverShutdownIsClean 是 W7-R46 的停机回归用例（真库 + 真二进制）。
func TestW7RiverShutdownIsClean(t *testing.T) {
	testutil.RequirePostgres(t, "W7-R46 River 停机顺序与噪声")
	s := startW7R46Serve(t)
	s.waitReady()
	waitForPeriodicEnqueueCycle(t, s.dsn, s.out)
	s.stopAndAssertClean()
}

// w7R46Serve 是一个真栈 serve 子进程：真 PG + 真迁移 + 正式 seed + 真二进制。
type w7R46Serve struct {
	t      *testing.T
	dsn    string
	addr   string
	out    *lockedBuffer
	cmd    *exec.Cmd
	exited chan error
}

// startW7R46Serve 建库、迁移、seed 管理员并起 serve（绝不自己建账号，08 §2.3-2）。
func startW7R46Serve(t *testing.T) *w7R46Serve {
	t.Helper()
	dsn := testutil.NewTestDatabase(t)
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	testutil.MigrateDatabase(t, bin, root, dsn)

	seed := testutil.Run(t, bin, root, testutil.EnvWith(
		"DATABASE_URL="+dsn,
		"BOOTSTRAP_ADMIN_USERNAME=w7_r46_admin",
		"BOOTSTRAP_ADMIN_PASSWORD="+w7R46AdminPassword,
		"BOOTSTRAP_ADMIN_NAME=W7R46 管理员",
	), "seed")
	if seed.ExitCode != 0 {
		t.Fatalf("seed 子命令失败（serve 需要至少一个 ADMIN）: exit=%d\nstdout=%s\nstderr=%s",
			seed.ExitCode, seed.Stdout, seed.Stderr)
	}

	out := &lockedBuffer{}
	httpAddr := freeW4Addr(t)
	cmd := exec.Command(bin, "serve")
	cmd.Dir = root
	cmd.Env = testutil.EnvWith(
		"DATABASE_URL="+dsn,
		"HTTP_ADDR="+httpAddr,
		"METRICS_ADDR="+freeW4Addr(t),
		"APP_ENV=dev",
		"DATA_DIR="+t.TempDir(),
		// info 级才看得见 serve: river started / river stopped（停机顺序断言需要）。
		"LOG_LEVEL=info",
	)
	cmd.Stdout = out
	cmd.Stderr = out
	// Windows 需要把子进程放进独立进程组，CTRL_BREAK 才只打到 serve。
	prepareGracefulStop(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start serve: %v", err)
	}
	s := &w7R46Serve{t: t, dsn: dsn, addr: httpAddr, out: out, cmd: cmd, exited: make(chan error, 1)}
	go func() { s.exited <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case <-s.exited:
		case <-time.After(10 * time.Second):
		}
	})
	return s
}

// waitReady 等真实就绪信号：/healthz 200（H §8）与 serve: river started（River 真的起来了）。
func (s *w7R46Serve) waitReady() {
	s.t.Helper()
	if err := testutil.WaitForHTTP("http://"+s.addr+"/healthz", http.StatusOK, 30*time.Second); err != nil {
		s.t.Fatalf("serve 未在 30s 内就绪: %v\n--- serve 输出 ---\n%s", err, s.out.String())
	}
	waitForLogLine(s.t, s.out, "serve: river started", 30*time.Second)
}

// stopAndAssertClean 投递优雅停机信号，要求 exit 0 且在停机预算内退出，然后校验日志。
func (s *w7R46Serve) stopAndAssertClean() {
	s.t.Helper()
	if err := sendGracefulStop(s.t, s.cmd); err != nil {
		s.t.Fatalf("投递优雅停机信号失败: %v", err)
	}
	select {
	case err := <-s.exited:
		if err != nil {
			s.t.Fatalf("serve 收到停机信号后 exit=%v，want 0（优雅停机）\n--- serve 输出 ---\n%s",
				err, s.out.String())
		}
	case <-time.After(w7R46StopBudget):
		s.t.Fatalf("serve 未在 %s 内退出（HTTP 10s + River 软停 15s 预算被打穿）\n--- serve 输出 ---\n%s",
			w7R46StopBudget, s.out.String())
	}
	assertShutdownLogIsClean(s.t, s.out.String())
}

// waitForLogLine 轮询子进程日志直到出现 want（日志本身就是就绪信号，不盲等固定时长）。
func waitForLogLine(t *testing.T, out *lockedBuffer, want string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		if strings.Contains(out.String(), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve 未在 %s 内打出 %q\n--- serve 输出 ---\n%s", within, want, out.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// waitForPeriodicEnqueueCycle 等周期入队真的提交过一轮：PeriodicJobEnqueuer 给它插入的
// 每个作业打上 river:periodic_job_id 元数据（rivercommon.MetadataKeyPeriodicJobID），
// 因此 river.river_job 里出现该行 = 它的 INSERT 事务已经 COMMIT，而不是「等了 N 秒」。
func waitForPeriodicEnqueueCycle(t *testing.T, dsn string, out *lockedBuffer) {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	deadline := time.Now().Add(w7R46EnqueueWait)
	for {
		var count int
		if err := conn.QueryRow(t.Context(),
			"SELECT count(*) FROM river.river_job WHERE metadata->>'river:periodic_job_id' = $1",
			w7R46RankingPeriodicJobID).Scan(&count); err != nil {
			t.Fatalf("查询 river.river_job: %v", err)
		}
		if count > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s 内没有观察到周期入队（river.river_job 无 %s 行）\n--- serve 输出 ---\n%s",
				w7R46EnqueueWait, w7R46RankingPeriodicJobID, out.String())
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// assertShutdownLogIsClean 断言停机日志：无 River 维护协程的 context canceled 噪声，
// 停机顺序 HTTP → River 软停，且 River 真的停下（软停干净退出，或按 03 §1.7 走硬停兜底）。
func assertShutdownLogIsClean(t *testing.T, logs string) {
	t.Helper()
	assertNoMaintenanceNoise(t, logs)
	assertLogOrder(t, logs, []string{
		"serve: shutdown signal received",
		"serve: http stopped",
		"serve: river stopping",
	})
	assertRiverStopped(t, logs)
}

// assertNoMaintenanceNoise 是 W7-R46 的验收断言：停机期不得出现 River 维护协程的
// context canceled ERROR（PeriodicJobEnqueuer 是唯一会这么打日志的维护服务）。
func assertNoMaintenanceNoise(t *testing.T, logs string) {
	t.Helper()
	for _, line := range strings.Split(logs, "\n") {
		if !strings.Contains(line, "PeriodicJobEnqueuer") {
			continue
		}
		if strings.Contains(line, "context canceled") {
			t.Fatalf("停机时 River 维护协程被取消（River 继承了信号 ctx，SoftStopTimeout 失效）:\n%s", line)
		}
		if strings.Contains(line, "ERROR") {
			t.Fatalf("停机时 River 维护协程打了 ERROR:\n%s", line)
		}
	}
}

// assertLogOrder 断言 markers 在日志里按给定顺序出现（每个都必须出现）。
func assertLogOrder(t *testing.T, logs string, markers []string) {
	t.Helper()
	previous := -1
	for _, marker := range markers {
		index := strings.Index(logs, marker)
		if index < 0 {
			t.Fatalf("停机日志缺少 %q\n--- serve 输出 ---\n%s", marker, logs)
		}
		if index < previous {
			t.Fatalf("%q 出现在上一阶段之前：停机顺序必须是 HTTP → River → 退出\n--- serve 输出 ---\n%s",
				marker, logs)
		}
		previous = index
	}
}

// assertRiverStopped 断言 River 真的停了：停机完成日志 serve: river stopped 必须出现在
// river stopping 之后。软停成功与 StopAndCancel 兜底两条路径都由 stopRiver 打同一条日志
// （OPERATIONS §生命周期日志 让值守 grep 它），所以这里不做路径分支。
//
// 兜底路径在离线环境里会被 OJI 赛历的 RunOnStart 作业触发（抓外网赛历会卡住，与 R46 的
// 噪声无关），触发与否取决于外网超时的运气（实测 1/5 与 0/13 都出现过），因此不要求每次
// 都跑到；该路径的正确性由「同一条 serve: river stopped 断言」+ river_client.go 的
// 硬停成功分支共同保证。这里额外记一条 t.Logf 便于判读，但不改变断言。
func assertRiverStopped(t *testing.T, logs string) {
	t.Helper()
	assertLogOrder(t, logs, []string{"serve: river stopping", "serve: river stopped"})
	if !strings.Contains(logs, "River client stopped") {
		t.Fatalf("river stopped 之后缺少 River client stopped：River 没有真正停下\n--- serve 输出 ---\n%s", logs)
	}
	if strings.Contains(logs, "serve: river soft stop failed; hard stopping") {
		t.Logf("本次停机走 StopAndCancel 兜底（软停 15s 内有在飞作业：离线环境下 OJI 赛历 RunOnStart 作业会卡住外网抓取）；" +
			"serve: river stopped 由 stopRiver 在硬停成功后打印")
	}
}
