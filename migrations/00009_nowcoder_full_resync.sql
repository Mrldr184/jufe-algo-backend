-- 00009_nowcoder_full_resync：牛客存量绑定一次性全量补全（《数据从哪里来》）
--
-- 背景：修好牛客增量断点（run 号）前同步过的账号，断点可能已经锁在最新页，历史缺口
--   永远不会被后续增量重抓。这里对现存合法数字 ID 的 SERVER 模式牛客绑定置一次全量
--   意图（pending_full_sync=true、清空断点/退避/需重绑），下一次 CRON 会从第 1 页翻到
--   短页把历史补齐，MarkSucceeded 成功后自动清 flag。
--
-- 口径：
--   · 只处理 oj.sync_states.mode='SERVER' 且 platform='NOWCODER' 的绑定，并 join
--     oj.platform_accounts 要求 username 是 1..20 位纯数字（合法 handle）。历史昵称
--     绑定保持原样（needs_rebind 不清、不置 pending），避免每轮白失败。
--   · 同时 bump 该绑定的 platform_accounts.binding_version：迁移时仍在途的旧版抓取
--     提交时会因 binding_version 变化被守卫中止（保留 pending，不会用旧断点
--     MarkSucceeded 把刚置的 flag 清掉）；新作业读到新版本与 pending_full_sync=true，
--     全量补齐后正常收口。
--   · 非通用幂等：仅在“尚未达到全量意图”的窗口内重复执行不重复命中；全量补齐成功后
--     MarkSucceeded 会清 pending_full_sync 并写入 checkpoint，此时重跑会再次命中、
--     再次 bump binding_version 并重臂一轮全量同步（不丢数据，但不是 no-op）。
--   · 迁移不写 Down 段；上线前备份 + 预演（ADR-021）。

-- +goose Up
UPDATE oj.platform_accounts a
SET binding_version = a.binding_version + 1,
    updated_at = now()
FROM oj.sync_states s
WHERE s.user_id = a.user_id
  AND s.platform = a.platform
  AND s.platform = 'NOWCODER'
  AND s.mode = 'SERVER'
  AND a.username ~ '^[0-9]{1,20}$'
  AND (NOT s.pending_full_sync OR s.checkpoint <> '' OR s.next_retry_at IS NOT NULL OR s.needs_rebind);

UPDATE oj.sync_states s
SET pending_full_sync = TRUE,
    checkpoint = '',
    next_retry_at = NULL,
    needs_rebind = FALSE,
    updated_at = now()
FROM oj.platform_accounts a
WHERE s.user_id = a.user_id
  AND s.platform = a.platform
  AND s.platform = 'NOWCODER'
  AND s.mode = 'SERVER'
  AND a.username ~ '^[0-9]{1,20}$'
  AND (NOT s.pending_full_sync OR s.checkpoint <> '' OR s.next_retry_at IS NOT NULL OR s.needs_rebind);
