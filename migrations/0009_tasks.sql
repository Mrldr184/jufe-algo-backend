-- 0009_tasks：二期任务系统（spec §8 / §13.1；决策 R7–R10、R19、R20）
--
-- 设计要点：
--   1. tasks：任务主体；status=active|archived。只归档不物理删除（管理员可归档任意任务）。
--      修改任务语义 = 旧任务归档 + 新建任务（service 在同一事务完成）。
--   2. task_items：三类 item —— problem（指定题）/ count（刷题量）/ manual（手动任务），
--      用 CHECK 锁死三类字段形态；problem 只允许有完整流水的 5 个平台
--      （CodeForces/AtCoder/NowCoder/LuoGu/QOJ），LeetCode 只能出现在 count/manual。
--   3. task_targets：一个任务可多选目标（class/team/user 混选），(task_id,target_type,target_id) 唯一；
--      目标成员在查询时按当前班级/团队实时解析（后进班/进队自动纳入），不落成员快照。
--   4. task_item_checks：只记录「人工确认/覆盖」（自动判定实时算、不落库）。
--      人工确认优先于自动判定；撤销确认（删除该行）后回到自动判定。
--   5. task_snapshots：归档瞬间固化 target 成员与完成结果（JSONB），保证转班/离校后旧记录可查；
--      归档任务不进入任何红点与列表。
--   6. 幂等：CREATE TABLE/INDEX IF NOT EXISTS；post-check DO 块显式校验表、列、约束与主键。
--   7. Down 仅用于空库/测试库对称性验证；生产回滚走 DB dump + 回退二进制（spec §15.3）。
--
-- +goose Up

-- 1. tasks：任务主体（标题 1–200；窗口 due_at > start_at；归档写 archived_by/archived_at）
CREATE TABLE IF NOT EXISTS tasks (
  id           BIGSERIAL    PRIMARY KEY,
  title        VARCHAR(200) NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 200),
  description  TEXT         NOT NULL DEFAULT '',
  creator_id   BIGINT       NOT NULL,
  creator_role INT          NOT NULL DEFAULT 0 CHECK (creator_role IN (0,1,2,3)),
  start_at     TIMESTAMPTZ  NOT NULL,
  due_at       TIMESTAMPTZ  NOT NULL,
  status       VARCHAR(16)  NOT NULL DEFAULT 'active' CHECK (status IN ('active','archived')),
  archived_by  BIGINT       NOT NULL DEFAULT 0,
  archived_at  TIMESTAMPTZ,
  created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT ck_tasks_window CHECK (due_at > start_at)
);
-- spec §13.3：按创建者+状态、状态+截止时间过滤。
CREATE INDEX IF NOT EXISTS idx_tasks_creator_status ON tasks (creator_id, status);
CREATE INDEX IF NOT EXISTS idx_tasks_status_due ON tasks (status, due_at DESC);
-- 任务列表（我收到的 / 后台全站）按 status 过滤后按创建时间倒序分页。
CREATE INDEX IF NOT EXISTS idx_tasks_status_created ON tasks (status, created_at DESC, id DESC);

-- 2. task_items：三类 item；problem 只允许完整流水平台
CREATE TABLE IF NOT EXISTS task_items (
  id            BIGSERIAL    PRIMARY KEY,
  task_id       BIGINT       NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  item_type     VARCHAR(16)  NOT NULL CHECK (item_type IN ('problem','count','manual')),
  sort          INT          NOT NULL DEFAULT 0 CHECK (sort >= 0),
  platform      VARCHAR(16),
  problem_key   VARCHAR(255),
  problem_name  TEXT,
  problem_url   TEXT,
  target_count  INT,
  manual_title  VARCHAR(200),
  manual_desc   TEXT,
  CONSTRAINT ck_task_items_shape CHECK (
    (item_type = 'problem'
      AND platform IS NOT NULL AND btrim(platform) <> ''
      AND problem_key IS NOT NULL AND btrim(problem_key) <> ''
      AND target_count IS NULL)
    OR (item_type = 'count' AND target_count IS NOT NULL AND target_count > 0)
    OR (item_type = 'manual' AND manual_title IS NOT NULL AND btrim(manual_title) <> '')
  ),
  -- 判定口径（spec §8.2）：problem 查询 user_solved_problems，只支持有完整流水的平台；
  -- LeetCode/力扣无完整流水，只能在 count/manual 里出现。
  CONSTRAINT ck_task_items_problem_platform CHECK (
    item_type <> 'problem' OR platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ')
  )
);
CREATE INDEX IF NOT EXISTS idx_task_items_task ON task_items (task_id, sort, id);

-- 3. task_targets：多选对象；目标成员查询时实时解析
CREATE TABLE IF NOT EXISTS task_targets (
  id          BIGSERIAL   PRIMARY KEY,
  task_id     BIGINT      NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  target_type VARCHAR(16) NOT NULL CHECK (target_type IN ('class','team','user')),
  target_id   BIGINT      NOT NULL CHECK (target_id > 0),
  CONSTRAINT uq_task_targets UNIQUE (task_id, target_type, target_id)
);
-- 「我收到的任务」：按 (target_type,target_id) 反查 task_id。
CREATE INDEX IF NOT EXISTS idx_task_targets_lookup ON task_targets (target_type, target_id);

-- 4. task_item_checks：人工确认/覆盖（自动判定不落库）
CREATE TABLE IF NOT EXISTS task_item_checks (
  task_id    BIGINT       NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  item_id    BIGINT       NOT NULL REFERENCES task_items(id) ON DELETE CASCADE,
  user_id    BIGINT       NOT NULL,
  checked_by BIGINT       NOT NULL,
  note       VARCHAR(200) NOT NULL DEFAULT '',
  checked_at TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  PRIMARY KEY (item_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_task_item_checks_task_user ON task_item_checks (task_id, user_id);
CREATE INDEX IF NOT EXISTS idx_task_item_checks_user ON task_item_checks (user_id);

-- 5. task_snapshots：归档快照（每个任务至多一份）
CREATE TABLE IF NOT EXISTS task_snapshots (
  task_id    BIGINT      PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
  payload    JSONB       NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 6. 迁移后置校验（表 / 关键列 / CHECK 约束 / 唯一约束 / 主键 / JSONB）
-- +goose StatementBegin
DO $$
BEGIN
  IF to_regclass('public.tasks') IS NULL
     OR to_regclass('public.task_items') IS NULL
     OR to_regclass('public.task_targets') IS NULL
     OR to_regclass('public.task_item_checks') IS NULL
     OR to_regclass('public.task_snapshots') IS NULL THEN
    RAISE EXCEPTION '0009 migration verification failed: tasks tables are missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'tasks'
       AND column_name = 'archived_by' AND is_nullable = 'NO'
  ) THEN
    RAISE EXCEPTION '0009 migration verification failed: tasks.archived_by is missing or nullable';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'task_items'
       AND column_name = 'item_type' AND is_nullable = 'NO'
  ) THEN
    RAISE EXCEPTION '0009 migration verification failed: task_items.item_type is missing or nullable';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'task_snapshots'
       AND column_name = 'payload' AND udt_name = 'jsonb'
  ) THEN
    RAISE EXCEPTION '0009 migration verification failed: task_snapshots.payload is missing or not jsonb';
  END IF;

  -- 三类 item 的字段形态 CHECK 与 problem 平台白名单 CHECK 必须存在。
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.task_items'::regclass
       AND conname = 'ck_task_items_shape'
       AND contype = 'c'
  ) THEN
    RAISE EXCEPTION '0009 migration verification failed: ck_task_items_shape is missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.task_items'::regclass
       AND conname = 'ck_task_items_problem_platform'
       AND contype = 'c'
  ) THEN
    RAISE EXCEPTION '0009 migration verification failed: ck_task_items_problem_platform is missing';
  END IF;

  -- (task_id,target_type,target_id) 唯一约束。
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.task_targets'::regclass
       AND conname = 'uq_task_targets'
       AND contype = 'u'
  ) THEN
    RAISE EXCEPTION '0009 migration verification failed: uq_task_targets is missing';
  END IF;

  -- task_item_checks 主键必须是 (item_id,user_id) 两列。
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.task_item_checks'::regclass
       AND contype = 'p'
       AND array_length(conkey, 1) = 2
  ) THEN
    RAISE EXCEPTION '0009 migration verification failed: task_item_checks primary key (item_id,user_id) is missing';
  END IF;

  -- 任务列表反查索引。
  IF NOT EXISTS (
    SELECT 1 FROM pg_indexes
     WHERE schemaname = 'public' AND indexname = 'idx_task_targets_lookup'
  ) THEN
    RAISE EXCEPTION '0009 migration verification failed: idx_task_targets_lookup is missing';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 仅用于空库/测试库迁移对称性验证；生产回滚走 DB dump + 回退二进制。
DROP TABLE IF EXISTS task_snapshots CASCADE;
DROP TABLE IF EXISTS task_item_checks CASCADE;
DROP TABLE IF EXISTS task_targets CASCADE;
DROP TABLE IF EXISTS task_items CASCADE;
DROP TABLE IF EXISTS tasks CASCADE;
