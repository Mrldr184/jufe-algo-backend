package db_test

// 单 ACTIVE 不变式并发保障（advisory xact lock，0 迁移）：SQL 级确定性证据。
//
// 背景（《数据从哪里来》 + private.yaml#postPluginToken）：PENDING→ACTIVE 的守卫写在
// UPDATE 自己的 NOT EXISTS 里，但 READ COMMITTED 下每条语句取新快照、行锁只锁命中
// 的行。同一 (user, platform) 的两条**不同** PENDING 行并发交换时，两条 UPDATE 各
// 自看不到对方 → 都命中 1 行 → ACTIVE=2。
//
// 本文件用两条独立连接（独立会话 = 独立事务）给出两级**不依赖调度**的证据：
//
//	1. 特征化（无锁形状）：T1 UPDATE A（不提交）→ T2 在同一时刻取快照 UPDATE B
//	   （也命中 1 行）→ 都提交 → ACTIVE=2。它证明守卫 SQL 本身不足以串行化，
//	   advisory 锁不是装饰；任何「只靠 NOT EXISTS」的回归都会让本用例变红。
//	2. 正证（有锁形状）：T1 先取 pg_advisory_xact_lock 再 UPDATE A；T2 在同一把锁
//	   上用一个 200ms 的 ctx 取锁 → 必须超时（证明真被挡住，而不是靠调度运气）；
//	   T1 COMMIT 释放锁后 T2 取锁成功、其 UPDATE 在新快照下看见 ACTIVE → 0 行 →
//	   ACTIVE=1。
//
// 断言只看 ACTIVE 计数与 UPDATE 的命中行数，不依赖 repo/usecase（test/db 的纪律：
// 直接撞 SQL）。未设 JUFE_TEST_POSTGRES_DSN 时 skip（PR 档无 DB）。

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/test/testutil"
)

const (
	// w7r47UserID 是固定 uuid：锁 key = user_id || ':' || platform，必须稳定。
	w7r47UserID   = "00000000-0000-7000-8000-000047470001"
	w7r47Platform = "LUOGU"
	// 两条不同 PENDING 授权（不同 id、不同 code_hash，同一 user+platform）。
	w7r47GrantA = "00000000-0000-7000-8000-00004747a001"
	w7r47GrantB = "00000000-0000-7000-8000-00004747b001"
)

// w7r47ActivateSQL 与 internal/oji/internal/repo/queries/plugin.sql 的
// ActivatePluginAuthorization 同语义（含 NOT EXISTS 生效 ACTIVE 守卫、一次性/过期条件，
// 时间边界统一用传入的 now=$8，而不是 DB now()）。
const w7r47ActivateSQL = `
UPDATE oj.plugin_authorizations AS a
SET status = 'ACTIVE', token_hash = $4, consumed_at = $8::timestamptz,
    expires_at = $5, last_used_at = $8::timestamptz, client_kind = COALESCE($6, client_kind),
    client_version = COALESCE($7, client_version)
WHERE a.code_hash = $1 AND a.consumed_at IS NULL AND a.status = 'PENDING'
  AND (a.code_expires_at IS NULL OR a.code_expires_at > $8::timestamptz)
  AND NOT EXISTS (
    SELECT 1 FROM oj.plugin_authorizations p
    WHERE p.user_id = $2 AND p.platform = $3 AND p.status = 'ACTIVE'
      AND p.revoked_at IS NULL AND p.expires_at IS NOT NULL
      AND p.expires_at > $8::timestamptz
      AND p.id <> a.id
  )
RETURNING id
`

// w7r47LockSQL 与 queries/plugin.sql 的 LockPluginAuthorizationSlot 逐字一致。
const w7r47LockSQL = `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`

// w7r47Open provisions a scratch database with the baseline schema and returns two
// independent connections to it (each connection is its own session/transaction)
// plus the DSN, so a test can open further sessions.
func w7r47Open(t *testing.T) (first, second *pgx.Conn, dsn string) {
	t.Helper()
	dsn = testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	return testutil.Connect(t, dsn), testutil.Connect(t, dsn), dsn
}

// w7r47SeedPending inserts one PENDING authorization of the fixed (user, platform).
func w7r47SeedPending(t *testing.T, conn *pgx.Conn, id, codeHash string) {
	t.Helper()
	_, err := conn.Exec(context.Background(), `
		INSERT INTO oj.plugin_authorizations
			(id, user_id, platform, status, code_hash, challenge, challenge_method, code_expires_at)
		VALUES ($1::uuid, $2::uuid, $3, 'PENDING', $4, 'w7r47-challenge', 'S256',
			now() + interval '2 minutes')`, id, w7r47UserID, w7r47Platform, codeHash)
	if err != nil {
		t.Fatalf("seed PENDING authorization %s: %v", id, err)
	}
}

// w7r47Exec runs one statement on the caller's connection/transaction.
func w7r47Exec(t *testing.T, ctx context.Context, conn *pgx.Conn, sql string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(ctx, sql, args...); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

// w7r47Activate runs the guarded UPDATE and reports how many rows it touched.
func w7r47Activate(t *testing.T, ctx context.Context, conn *pgx.Conn, codeHash, tokenHash string) int {
	t.Helper()
	now := time.Now().UTC()
	tag, err := conn.Exec(ctx, w7r47ActivateSQL, codeHash, w7r47UserID, w7r47Platform,
		tokenHash, now.Add(90*24*time.Hour), "userscript", "0.1.5", now)
	if err != nil {
		t.Fatalf("guarded activate (%s): %v", codeHash, err)
	}
	return int(tag.RowsAffected())
}

// w7r47Lock takes the (user, platform) advisory xact lock on conn.
func w7r47Lock(ctx context.Context, conn *pgx.Conn) error {
	_, err := conn.Exec(ctx, w7r47LockSQL, w7r47UserID+":"+w7r47Platform)
	return err
}

// w7r47ActiveCount counts the live (ACTIVE) authorizations of the fixed pair.
func w7r47ActiveCount(t *testing.T, conn *pgx.Conn) int {
	t.Helper()
	var n int
	err := conn.QueryRow(context.Background(), `
		SELECT count(*) FROM oj.plugin_authorizations
		WHERE user_id = $1::uuid AND platform = $2 AND status = 'ACTIVE'`,
		w7r47UserID, w7r47Platform).Scan(&n)
	if err != nil {
		t.Fatalf("count ACTIVE authorizations: %v", err)
	}
	return n
}

// w7r47IsLockTimeout reports whether err is the 200ms lock wait expiring.
func w7r47IsLockTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	// A cancellation that reaches the server first surfaces as query_canceled.
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "57014"
}

// TestW7R47UnguardedShapeLeavesTwoActive characterizes the unguarded shape: without
// the advisory lock, two different PENDING rows both become ACTIVE.
func TestW7R47UnguardedShapeLeavesTwoActive(t *testing.T) {
	testutil.RequirePostgres(t, "W7-R47 单 ACTIVE（无锁形状特征化）")
	first, second, _ := w7r47Open(t)
	w7r47SeedPending(t, first, w7r47GrantA, "w7r47-code-a")
	w7r47SeedPending(t, first, w7r47GrantB, "w7r47-code-b")

	ctx := context.Background()
	// T1：取自己的快照并 UPDATE A（1 行），事务保持打开（未提交，A 的 ACTIVE 不可见）。
	w7r47Exec(t, ctx, first, "BEGIN")
	if n := w7r47Activate(t, ctx, first, "w7r47-code-a", "w7r47-token-a"); n != 1 {
		t.Fatalf("T1 guarded activate = %d rows, want 1 (PENDING 行必须被自己命中)", n)
	}
	// T2：在 T1 提交之前取新快照 UPDATE B —— 快照里看不到 T1 未提交的 ACTIVE，
	// 所以 NOT EXISTS 在 T2 自己的快照里成立；B 行与 A 行不同 → 互不阻塞。
	w7r47Exec(t, ctx, second, "BEGIN")
	if n := w7r47Activate(t, ctx, second, "w7r47-code-b", "w7r47-token-b"); n != 1 {
		t.Fatalf("T2 guarded activate = %d rows, want 1（无锁形状下守卫各自成立）", n)
	}
	// 两个事务都提交 → 违反单 ACTIVE 不变式。
	w7r47Exec(t, ctx, first, "COMMIT")
	w7r47Exec(t, ctx, second, "COMMIT")

	if got := w7r47ActiveCount(t, first); got != 2 {
		t.Fatalf("ACTIVE rows = %d, want 2: 该特征化用例记录的是无锁形状（守卫 UPDATE 各命中 1 行），"+
			"说明守卫 SQL 本身不能串行化；拿不到 2 说明断言的形状变了，需重新取证", got)
	}
	t.Log("特征化（无锁形状）：两条不同 PENDING 行的守卫 UPDATE 各命中 1 行并提交 → ACTIVE=2；" +
		"这正是 (user, platform) advisory xact lock 要消除的窗口")
}

// TestW7R47AdvisoryLockSerializesExchange is the positive proof: with the
// (user, platform) advisory xact lock taken before the guarded UPDATE, the second
// exchange blocks until the first commits and then updates 0 rows.
func TestW7R47AdvisoryLockSerializesExchange(t *testing.T) {
	testutil.RequirePostgres(t, "W7-R47 单 ACTIVE（advisory xact lock 正证）")
	first, second, dsn := w7r47Open(t)
	w7r47SeedPending(t, first, w7r47GrantA, "w7r47-code-a")
	w7r47SeedPending(t, first, w7r47GrantB, "w7r47-code-b")

	ctx := context.Background()
	// T1：先锁后写（与 CreateGrant / Exchange 的新顺序一致）→ UPDATE A 命中 1 行，
	// 事务保持打开，锁由本事务持有。
	w7r47Exec(t, ctx, first, "BEGIN")
	if err := w7r47Lock(ctx, first); err != nil {
		t.Fatalf("T1 advisory lock: %v", err)
	}
	if n := w7r47Activate(t, ctx, first, "w7r47-code-a", "w7r47-token-a"); n != 1 {
		t.Fatalf("T1 guarded activate = %d rows, want 1", n)
	}

	// T2：另开一条会话，BEGIN 后在同一把锁上等待。200ms 的 ctx 必须到期 → 证明 T2
	// 真的被 T1 挡住（同 key 的 advisory 锁就是串行化点），而不是靠调度运气。
	// pgx 在 ctx 取消后会关闭该连接（协议无法继续），所以这次「被阻塞」的尝试用一次性
	// 会话；下面的重试用另一条健康连接，语义仍是「新事务新快照」。
	blocked := testutil.Connect(t, dsn)
	w7r47Exec(t, ctx, blocked, "BEGIN")
	waitCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	started := time.Now()
	lockErr := w7r47Lock(waitCtx, blocked)
	elapsed := time.Since(started)
	cancel()
	if !w7r47IsLockTimeout(lockErr) {
		t.Fatalf("T2 取锁 err = %v（耗时 %s），want 200ms 超时：同 (user,platform) 的锁必须挡住 T2",
			lockErr, elapsed)
	}
	if elapsed < 100*time.Millisecond {
		t.Fatalf("T2 取锁只花了 %s 就失败，说明不是「锁等待超时」（锁没有挡住 T2）", elapsed)
	}
	t.Logf("阻塞证明：T2 在同一 (user,platform) 的 advisory xact lock 上等满 %s 才失败（err=%v）",
		elapsed.Round(time.Millisecond), lockErr)

	// T1 提交 → 锁释放。
	w7r47Exec(t, ctx, first, "COMMIT")

	// T2 重试：立即拿到锁；其 UPDATE 是**新语句新快照**，必看见 T1 的 ACTIVE →
	// NOT EXISTS 不成立 → 0 行（上层据此回答 409/422 分类）。
	w7r47Exec(t, ctx, second, "BEGIN")
	if err := w7r47Lock(ctx, second); err != nil {
		t.Fatalf("T2 advisory lock after T1 commit: %v", err)
	}
	if n := w7r47Activate(t, ctx, second, "w7r47-code-b", "w7r47-token-b"); n != 0 {
		t.Fatalf("T2 guarded activate after T1 commit = %d rows, want 0（锁内串行化后必须看见 ACTIVE）", n)
	}
	w7r47Exec(t, ctx, second, "COMMIT")

	if got := w7r47ActiveCount(t, first); got != 1 {
		t.Fatalf("ACTIVE rows = %d, want 1（单 ACTIVE 不变式，《数据从哪里来》）", got)
	}
	var pendingB int
	if err := first.QueryRow(context.Background(), `
		SELECT count(*) FROM oj.plugin_authorizations
		WHERE id = $1::uuid AND status = 'PENDING' AND consumed_at IS NULL AND token_hash IS NULL`,
		w7r47GrantB).Scan(&pendingB); err != nil {
		t.Fatalf("re-read blocked authorization: %v", err)
	}
	if pendingB != 1 {
		t.Fatalf("被拒的授权行 = %d，want 1 条仍为 PENDING 且未消费/未发 token（撤销旧 token 后可重试）", pendingB)
	}
}
