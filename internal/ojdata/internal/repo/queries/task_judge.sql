-- TASK 判定窄读端口（08 §2.11-2 / 06 W4-04）：只读事实表，不写库。
-- 两个查询都是一次覆盖全部 user_ids 的批量读；repo 层负责空输入短路，不把空数组带进 SQL。

-- name: SolvedKeys :many
SELECT user_id, problem_key
FROM ojdata.v_solved_problems
WHERE user_id = ANY(sqlc.arg(user_ids)::uuid[])
  AND platform = sqlc.arg(platform)::text
  AND problem_key = ANY(sqlc.arg(keys)::text[]);

-- name: CountDistinctACInWindow :many
-- 窗口为半开 [from_at, to_at)；力扣不在 COUNT 选项内，故这里排除 LEETCODE（08 §2.11-2）。
SELECT user_id, count(DISTINCT (platform, problem_key))::bigint AS ac_count
FROM ojdata.submissions
WHERE user_id = ANY(sqlc.arg(user_ids)::uuid[])
  AND verdict = 'AC'
  AND platform <> 'LEETCODE'
  AND submitted_at >= sqlc.arg(from_at)::timestamptz
  AND submitted_at < sqlc.arg(to_at)::timestamptz
GROUP BY user_id;
