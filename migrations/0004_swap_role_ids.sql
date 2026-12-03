-- 0004_swap_role_ids：角色编号互换（0=普通用户 1=教练(教师) 2=管理员）
--
-- 背景：负责人要求互换「教练(教师)」与「管理员」的编号。旧口径 1=管理员、2=教练，
-- 新口径 1=教练(教师)、2=管理员，普通用户 0 不变。
-- 本迁移与 Go 常量（app/common/permission/const.go）必须同批发布：把存量 users.role_id 与
-- operation_logs.operator_role（操作者角色快照）按 CASE 一次性互换，保证“旧管理员(1) 迁移后
-- 仍是管理员(2)”“旧教练(2) 迁移后仍是教练(1)”，线上唯一有效用户 Mrldr（旧 role_id=1）
-- 迁移后保持管理员身份（新 role_id=2）；审计日志若不一起互换，后台会把历史管理员操作显示成“教练”。
--
-- 事务：goose 默认把整个 SQL 迁移包在一个事务里执行（本文件未使用 NO TRANSACTION 注解），
-- 两处互换与后置校验要么全部成功、要么全部回滚。
-- 回滚红线：本迁移可逆（Down 再互换一次）；生产异常回滚只回退二进制程序，不执行 Down 段。
-- 会话注意：Redis 登录会话保存的是登录时的 role_id 快照，本迁移不会改写；发布后需让所有已登录
-- 用户（尤其管理员/教练）退出重新登录，否则旧会话仍会按旧编号判定权限。

-- +goose Up
-- 1) users.role_id：管理员 1 与教练 2 互换（普通用户 0 保持不动）
UPDATE users
SET role_id = CASE role_id
  WHEN 1 THEN 2
  WHEN 2 THEN 1
  ELSE role_id
END
WHERE role_id IN (1, 2);

-- 2) operation_logs.operator_role：历史审计行的操作者角色快照按同一口径互换
UPDATE operation_logs
SET operator_role = CASE operator_role
  WHEN 1 THEN 2
  WHEN 2 THEN 1
  ELSE operator_role
END
WHERE operator_role IN (1, 2);

-- 3) 迁移后置校验：两张表的角色取值只允许 0（普通用户）/1（教练）/2（管理员）
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM users WHERE role_id NOT IN (0, 1, 2)) THEN
    RAISE EXCEPTION '0004 migration verification failed: users.role_id contains illegal values';
  END IF;
  IF EXISTS (SELECT 1 FROM operation_logs WHERE operator_role NOT IN (0, 1, 2)) THEN
    RAISE EXCEPTION '0004 migration verification failed: operation_logs.operator_role contains illegal values';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 仅用于空库/测试库迁移对称性验证：把两张表的角色编号再互换回旧口径（1=管理员、2=教练）。
-- +goose StatementBegin
UPDATE users
SET role_id = CASE role_id
  WHEN 1 THEN 2
  WHEN 2 THEN 1
  ELSE role_id
END
WHERE role_id IN (1, 2);

UPDATE operation_logs
SET operator_role = CASE operator_role
  WHEN 1 THEN 2
  WHEN 2 THEN 1
  ELSE operator_role
END
WHERE operator_role IN (1, 2);
-- +goose StatementEnd
