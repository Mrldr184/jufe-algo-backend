-- OJD 读模型占位查询（W0 占位：进入 W1-B15 换成真实读模型查询）
-- 作用：ADR-019 白名单**正例对照**——OJD 读模型派生作业可直读 iam/users、org/memberships、team/team_members。
--        .tmp/gen/violation/ 的违约样例用的就是这条 SQL，放到 iam 域必须失败，放这里必须通过。
-- name: ListEligibleUserIDs :many
SELECT u.id
FROM iam.users u
WHERE u.deleted_at IS NULL
  AND u.is_test = false
  AND u.status = 'ACTIVE'
ORDER BY u.id;
