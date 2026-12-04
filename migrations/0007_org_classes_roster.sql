-- 0007_org_classes_roster：二期身份与组织模型（班级 / 名单导入 / 学号 / role3）
--
-- 设计要点（docs/教学组织与任务系统/01-设计规格.md §4、§5、§13.1）：
--   1. classes：行政班 / 选班班统一实体，靠 type 区分；学期直接放 term（不建 terms 表，R14）。
--   2. roster_batches / roster_entries：名单导入批次与条目暂存表，条目只服务「导入预览 / 认领匹配」，
--      不承载「当前名单」；当前归属仍只存 users.class_id / users.elective_class_id（R20-A）。
--   3. users 增加学号双列（7 位 / 10 位，成对写入且必须满足换算）、班级双外键、状态与测试号标记。
--   4. role CHECK 从 0/1/2 放宽到 0/1/2/3（role3=教师）；旧 CHECK 由 0001 内联生成，
--      这里按 pg_constraint.conkey 精确定位后 DROP 再 ADD（不靠 ILIKE 猜名字）。
--   5. 旧组模型（groups / group_invites / users.group_id）按 R20 决策下线；数据清空由上线脚本执行，
--      本迁移只删结构。这是唯一允许在 Up 段 DROP TABLE 的迁移（见 migrations_test.go 白名单）。
--   6. 幂等：CREATE TABLE IF NOT EXISTS / ADD COLUMN IF NOT EXISTS / 约束先判存在再 ADD / NOT VALID + VALIDATE。
--   7. 回滚口径：Down 段恢复 0001 的旧组模型与 role 0/1/2 约束（role3 行先降为 role1 才能通过旧 CHECK）；
--      生产回滚走 DB dump，不执行本段。

-- +goose Up

-- 1. classes（行政班 / 选班班；学期直接放 term）
CREATE TABLE IF NOT EXISTS classes (
  id              BIGSERIAL    PRIMARY KEY,
  type            VARCHAR(16)  NOT NULL CHECK (type IN ('admin','elective')),
  term            VARCHAR(16)  NOT NULL,
  name            VARCHAR(128) NOT NULL,
  college         VARCHAR(128) NOT NULL DEFAULT '',
  major           VARCHAR(128) NOT NULL DEFAULT '',
  grade           VARCHAR(16)  NOT NULL DEFAULT '',
  head_teacher_id BIGINT       NOT NULL DEFAULT 0,
  status          VARCHAR(16)  NOT NULL DEFAULT 'active' CHECK (status IN ('active','archived')),
  created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT uq_classes_type_term_name UNIQUE (type, term, name)
);
CREATE INDEX IF NOT EXISTS idx_classes_term_type ON classes (term, type) WHERE status = 'active';

-- 2. roster_batches（名单导入批次；previewed 仅暂存，committed 才生效）
CREATE TABLE IF NOT EXISTS roster_batches (
  id           BIGSERIAL    PRIMARY KEY,
  kind         VARCHAR(16)  NOT NULL CHECK (kind IN ('admin','elective')),
  term         VARCHAR(16)  NOT NULL,
  file_name    VARCHAR(255) NOT NULL DEFAULT '',
  uploaded_by  BIGINT       NOT NULL DEFAULT 0,
  total_rows   INT          NOT NULL DEFAULT 0 CHECK (total_rows >= 0),
  added_rows   INT          NOT NULL DEFAULT 0 CHECK (added_rows >= 0),
  updated_rows INT          NOT NULL DEFAULT 0 CHECK (updated_rows >= 0),
  removed_rows INT          NOT NULL DEFAULT 0 CHECK (removed_rows >= 0),
  status       VARCHAR(16)  NOT NULL DEFAULT 'previewed' CHECK (status IN ('previewed','committed','failed')),
  created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  committed_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_roster_batches_kind_term ON roster_batches (kind, term, id DESC);
CREATE INDEX IF NOT EXISTS idx_roster_batches_status ON roster_batches (status);

-- 3. roster_entries（批次条目；claim_status 增加 absent：名单消失但未标离校时只置 absent）
CREATE TABLE IF NOT EXISTS roster_entries (
  id           BIGSERIAL    PRIMARY KEY,
  batch_id     BIGINT       NOT NULL REFERENCES roster_batches(id) ON DELETE CASCADE,
  row_no       INT          NOT NULL DEFAULT 0,
  student_id_7  VARCHAR(16) NOT NULL DEFAULT '',
  student_id_10 VARCHAR(16) NOT NULL DEFAULT '',
  name         VARCHAR(128) NOT NULL,
  college      VARCHAR(128) NOT NULL DEFAULT '',
  major        VARCHAR(128) NOT NULL DEFAULT '',
  class_name   VARCHAR(128) NOT NULL DEFAULT '',
  user_id      BIGINT       NOT NULL DEFAULT 0,
  claim_status VARCHAR(16)  NOT NULL DEFAULT 'pending' CHECK (claim_status IN ('pending','claimed','left','absent')),
  created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  claimed_at   TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_roster_entries_batch_row ON roster_entries (batch_id, row_no);
CREATE UNIQUE INDEX IF NOT EXISTS uq_roster_entries_batch_ids ON roster_entries
  (batch_id, COALESCE(NULLIF(student_id_10,''), student_id_7))
  WHERE COALESCE(NULLIF(student_id_10,''), student_id_7) <> '';
CREATE INDEX IF NOT EXISTS idx_roster_entries_lookup ON roster_entries (batch_id, student_id_10, student_id_7);
CREATE INDEX IF NOT EXISTS idx_roster_entries_student_id10 ON roster_entries (student_id_10) WHERE student_id_10 <> '';
CREATE INDEX IF NOT EXISTS idx_roster_entries_student_id7 ON roster_entries (student_id_7) WHERE student_id_7 <> '';
CREATE INDEX IF NOT EXISTS idx_roster_entries_user ON roster_entries (user_id) WHERE user_id <> 0;

-- 4. users：学号双列 / 班级双外键 / 状态 / 测试号标记（可空学号：教师与管理员没有学号）
ALTER TABLE users
  ADD COLUMN IF NOT EXISTS student_id_7      VARCHAR(16),
  ADD COLUMN IF NOT EXISTS student_id_10     VARCHAR(16),
  ADD COLUMN IF NOT EXISTS class_id          BIGINT,
  ADD COLUMN IF NOT EXISTS elective_class_id BIGINT,
  ADD COLUMN IF NOT EXISTS status            VARCHAR(16) NOT NULL DEFAULT 'active',
  ADD COLUMN IF NOT EXISTS is_test           BOOLEAN     NOT NULL DEFAULT FALSE;

-- 5. role CHECK 放宽 0-3：按 pg_constraint.conkey 精确定位 users.role_id 上的单列 CHECK，DROP 后重建。
--    先 DROP 所有单列 role_id CHECK（历史自动名 users_role_id_check 也能命中），再按名判存在 ADD。
-- +goose StatementBegin
DO $$
DECLARE
  c record;
BEGIN
  FOR c IN
    SELECT con.conname
      FROM pg_constraint con
      JOIN pg_class rel ON rel.oid = con.conrelid
      JOIN pg_namespace ns ON ns.oid = rel.relnamespace
     WHERE ns.nspname = 'public'
       AND rel.relname = 'users'
       AND con.contype = 'c'
       AND array_length(con.conkey, 1) = 1
       AND con.conkey[1] = (
         SELECT attnum FROM pg_attribute
          WHERE attrelid = 'public.users'::regclass AND attname = 'role_id'
       )
  LOOP
    EXECUTE format('ALTER TABLE public.users DROP CONSTRAINT %I', c.conname);
  END LOOP;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.users'::regclass AND conname = 'ck_users_role_id'
  ) THEN
    ALTER TABLE users ADD CONSTRAINT ck_users_role_id CHECK (role_id IN (0,1,2,3)) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE users VALIDATE CONSTRAINT ck_users_role_id;

-- 6. 学号格式、成对换算、状态取值与班级外键（全部先判存在再 ADD，保证重复执行不炸）
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'public.users'::regclass AND conname = 'ck_users_student_ids_pair') THEN
    ALTER TABLE users ADD CONSTRAINT ck_users_student_ids_pair
      CHECK ((student_id_7 IS NULL) = (student_id_10 IS NULL)) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'public.users'::regclass AND conname = 'ck_users_student_id_7_format') THEN
    ALTER TABLE users ADD CONSTRAINT ck_users_student_id_7_format
      CHECK (student_id_7 IS NULL OR student_id_7 ~ '^0[0-9]{6}$') NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'public.users'::regclass AND conname = 'ck_users_student_id_10_format') THEN
    ALTER TABLE users ADD CONSTRAINT ck_users_student_id_10_format
      CHECK (student_id_10 IS NULL OR student_id_10 ~ '^220[0-9]{2}0[0-9]{4}$') NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'public.users'::regclass AND conname = 'ck_users_student_ids_7to10') THEN
    ALTER TABLE users ADD CONSTRAINT ck_users_student_ids_7to10
      CHECK (student_id_7 IS NULL OR student_id_10 = '22' || substr(student_id_7,1,3) || '0' || substr(student_id_7,4,4)) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'public.users'::regclass AND conname = 'ck_users_student_ids_10to7') THEN
    ALTER TABLE users ADD CONSTRAINT ck_users_student_ids_10to7
      CHECK (student_id_10 IS NULL OR student_id_7 = substr(student_id_10,3,3) || substr(student_id_10,7,4)) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'public.users'::regclass AND conname = 'ck_users_status') THEN
    ALTER TABLE users ADD CONSTRAINT ck_users_status
      CHECK (status IN ('active','left','graduated','disabled')) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'public.users'::regclass AND conname = 'fk_users_class') THEN
    ALTER TABLE users ADD CONSTRAINT fk_users_class
      FOREIGN KEY (class_id) REFERENCES classes(id) ON DELETE SET NULL NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'public.users'::regclass AND conname = 'fk_users_elective_class') THEN
    ALTER TABLE users ADD CONSTRAINT fk_users_elective_class
      FOREIGN KEY (elective_class_id) REFERENCES classes(id) ON DELETE SET NULL NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE users VALIDATE CONSTRAINT ck_users_student_ids_pair;
ALTER TABLE users VALIDATE CONSTRAINT ck_users_student_id_7_format;
ALTER TABLE users VALIDATE CONSTRAINT ck_users_student_id_10_format;
ALTER TABLE users VALIDATE CONSTRAINT ck_users_student_ids_7to10;
ALTER TABLE users VALIDATE CONSTRAINT ck_users_student_ids_10to7;
ALTER TABLE users VALIDATE CONSTRAINT ck_users_status;
ALTER TABLE users VALIDATE CONSTRAINT fk_users_class;
ALTER TABLE users VALIDATE CONSTRAINT fk_users_elective_class;

-- 7. 学号唯一（两种格式各自唯一，空值不参与）与按班过滤索引
CREATE UNIQUE INDEX IF NOT EXISTS uq_users_student_id_7
  ON users (student_id_7) WHERE student_id_7 IS NOT NULL AND student_id_7 <> '';
CREATE UNIQUE INDEX IF NOT EXISTS uq_users_student_id_10
  ON users (student_id_10) WHERE student_id_10 IS NOT NULL AND student_id_10 <> '';
CREATE INDEX IF NOT EXISTS idx_users_class_id ON users (class_id) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_users_elective_class_id ON users (elective_class_id) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_users_status ON users (status) WHERE deleted_at IS NULL;

-- 8. 旧组模型下线（R20 / spec §13.1）：先删 users.group_id（其外键与索引随列删除），再删两张旧表。
ALTER TABLE users DROP COLUMN IF EXISTS group_id;
DROP TABLE IF EXISTS group_invites CASCADE;
DROP TABLE IF EXISTS groups CASCADE;

-- 9. 迁移后置校验（表 / 列 / 约束 / 索引 / 旧模型已下线 / role CHECK 含 3）
-- +goose StatementBegin
DO $$
BEGIN
  IF to_regclass('public.classes') IS NULL
     OR to_regclass('public.roster_batches') IS NULL
     OR to_regclass('public.roster_entries') IS NULL THEN
    RAISE EXCEPTION '0007 migration verification failed: org tables are missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'classes' AND column_name = 'type'
       AND is_nullable = 'NO'
  ) THEN
    RAISE EXCEPTION '0007 migration verification failed: classes.type is missing or nullable';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_indexes
     WHERE schemaname = 'public'
       AND indexname = 'uq_roster_entries_batch_row'
  ) THEN
    RAISE EXCEPTION '0007 migration verification failed: roster_entries unique(batch_id,row_no) is missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'student_id_10'
  ) OR NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'class_id'
  ) OR NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'elective_class_id'
  ) OR NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'status'
  ) OR NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'is_test'
  ) THEN
    RAISE EXCEPTION '0007 migration verification failed: users org columns are missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.users'::regclass AND conname = 'ck_users_role_id'
       AND convalidated = TRUE
  ) THEN
    RAISE EXCEPTION '0007 migration verification failed: ck_users_role_id is missing or not validated';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.users'::regclass AND conname = 'ck_users_student_ids_pair'
       AND convalidated = TRUE
  ) THEN
    RAISE EXCEPTION '0007 migration verification failed: ck_users_student_ids_pair is missing or not validated';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.users'::regclass AND conname = 'fk_users_class'
  ) OR NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.users'::regclass AND conname = 'fk_users_elective_class'
  ) THEN
    RAISE EXCEPTION '0007 migration verification failed: class foreign keys are missing';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM pg_indexes
     WHERE schemaname = 'public' AND indexname = 'uq_users_student_id_7'
  ) OR NOT EXISTS (
    SELECT 1 FROM pg_indexes
     WHERE schemaname = 'public' AND indexname = 'uq_users_student_id_10'
  ) THEN
    RAISE EXCEPTION '0007 migration verification failed: student id unique indexes are missing';
  END IF;

  -- 旧组模型必须已下线（回滚或漂移库上若残留会在这里显式失败）。
  IF to_regclass('public.groups') IS NOT NULL
     OR to_regclass('public.group_invites') IS NOT NULL THEN
    RAISE EXCEPTION '0007 migration verification failed: legacy group tables still exist';
  END IF;
  IF to_regclass('public.users') IS NOT NULL AND EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'group_id'
  ) THEN
    RAISE EXCEPTION '0007 migration verification failed: users.group_id still exists';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 仅用于空库/测试库迁移对称性验证；生产回滚走 DB dump + 回退二进制。
-- role3 行先降为 role1（旧 CHECK 只允许 0/1/2），再恢复 0001 的旧约束名。
ALTER TABLE users DROP CONSTRAINT IF EXISTS fk_users_elective_class;
ALTER TABLE users DROP CONSTRAINT IF EXISTS fk_users_class;
ALTER TABLE users DROP CONSTRAINT IF EXISTS ck_users_status;
ALTER TABLE users DROP CONSTRAINT IF EXISTS ck_users_student_ids_10to7;
ALTER TABLE users DROP CONSTRAINT IF EXISTS ck_users_student_ids_7to10;
ALTER TABLE users DROP CONSTRAINT IF EXISTS ck_users_student_id_10_format;
ALTER TABLE users DROP CONSTRAINT IF EXISTS ck_users_student_id_7_format;
ALTER TABLE users DROP CONSTRAINT IF EXISTS ck_users_student_ids_pair;
ALTER TABLE users DROP CONSTRAINT IF EXISTS ck_users_role_id;

DROP INDEX IF EXISTS uq_users_student_id_7;
DROP INDEX IF EXISTS uq_users_student_id_10;
DROP INDEX IF EXISTS idx_users_class_id;
DROP INDEX IF EXISTS idx_users_elective_class_id;
DROP INDEX IF EXISTS idx_users_status;

UPDATE users SET role_id = 1 WHERE role_id = 3;
ALTER TABLE users ADD CONSTRAINT users_role_id_check CHECK (role_id IN (0,1,2));

ALTER TABLE users DROP COLUMN IF EXISTS is_test;
ALTER TABLE users DROP COLUMN IF EXISTS status;
ALTER TABLE users DROP COLUMN IF EXISTS elective_class_id;
ALTER TABLE users DROP COLUMN IF EXISTS class_id;
ALTER TABLE users DROP COLUMN IF EXISTS student_id_10;
ALTER TABLE users DROP COLUMN IF EXISTS student_id_7;

-- 恢复旧组模型（结构与 0001 一致；旧组业务数据不重建）
CREATE TABLE IF NOT EXISTS groups (
  id         BIGSERIAL    PRIMARY KEY,
  created_at TIMESTAMPTZ,
  updated_at TIMESTAMPTZ,
  deleted_at TIMESTAMPTZ,
  name       VARCHAR(255),
  describe   TEXT         NOT NULL DEFAULT '',
  avatar     TEXT         NOT NULL DEFAULT '',
  owner_id   BIGINT       NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_groups_deleted_at ON groups (deleted_at);
INSERT INTO groups (id, name, describe, avatar, owner_id, created_at, updated_at)
VALUES (0, '未分组', '系统默认未分组', '', 0, NOW(), NOW())
ON CONFLICT (id) DO NOTHING;

ALTER TABLE users ADD COLUMN IF NOT EXISTS group_id BIGINT NOT NULL DEFAULT 0 REFERENCES groups(id);
CREATE INDEX IF NOT EXISTS idx_users_group_id ON users (group_id) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS group_invites (
  id         BIGSERIAL   PRIMARY KEY,
  created_at TIMESTAMPTZ,
  updated_at TIMESTAMPTZ,
  deleted_at TIMESTAMPTZ,
  group_id   BIGINT      NOT NULL REFERENCES groups(id),
  inviter_id BIGINT      NOT NULL REFERENCES users(id),
  invitee_id BIGINT      NOT NULL REFERENCES users(id),
  status     VARCHAR(32) NOT NULL DEFAULT 'pending',
  expires_at TIMESTAMPTZ NOT NULL DEFAULT (NOW() + INTERVAL '7 days')
);
CREATE INDEX IF NOT EXISTS idx_group_invites_deleted_at ON group_invites (deleted_at);
CREATE INDEX IF NOT EXISTS idx_group_invites_invitee_status ON group_invites (invitee_id, status) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_group_invites_pending
  ON group_invites (group_id, invitee_id)
  WHERE status = 'pending' AND deleted_at IS NULL;

DROP TABLE IF EXISTS roster_entries CASCADE;
DROP TABLE IF EXISTS roster_batches CASCADE;
DROP TABLE IF EXISTS classes CASCADE;
