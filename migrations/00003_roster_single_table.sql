-- 00003_roster_single_table：名单改为 `org.students` 单表 + 导入日志
--
-- 设计依据：docs/架构重构/07-数据库设计-v2.md §3.3、08 §2.4。
-- 名单不再有「批次 / 预览 / 提交」三步：一次上传即写 students（按学号逐行新增或更新），
-- 另记一条 org.roster_imports 日志。org.roster_batches / org.roster_entries 删除，
-- org.memberships 去掉指向批次的 source_batch_id。
--
-- 现网没有真实名单数据，本迁移不回填旧表内容（按设计直接删表）。空库重建时在 00001、00002 之后执行。

-- +goose Up
CREATE SCHEMA IF NOT EXISTS org;

-- 1. 导入日志（只记摘要，不存文件内容/哈希/diff；error_message 仅后台可见）
CREATE TABLE IF NOT EXISTS org.roster_imports (
  id             uuid        PRIMARY KEY,
  kind           text        NOT NULL CONSTRAINT ck_roster_imports_kind CHECK (kind IN ('ADMIN','ELECTIVE')),
  file_name      text        NOT NULL,
  total_rows     integer     NOT NULL DEFAULT 0 CONSTRAINT ck_roster_imports_total_rows CHECK (total_rows >= 0),
  inserted_rows  integer     NOT NULL DEFAULT 0 CONSTRAINT ck_roster_imports_inserted_rows CHECK (inserted_rows >= 0),
  updated_rows   integer     NOT NULL DEFAULT 0 CONSTRAINT ck_roster_imports_updated_rows CHECK (updated_rows >= 0),
  unchanged_rows integer     NOT NULL DEFAULT 0 CONSTRAINT ck_roster_imports_unchanged_rows CHECK (unchanged_rows >= 0),
  status         text        NOT NULL CONSTRAINT ck_roster_imports_status CHECK (status IN ('SUCCEEDED','FAILED')),
  error_message  text,
  uploaded_by    uuid        NOT NULL,
  created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_roster_imports_created ON org.roster_imports (created_at DESC);

-- 2. 名单学生（10 位学号主键；行政班/选课班各最多一个，至少一个非空）
CREATE TABLE IF NOT EXISTS org.students (
  student_id        varchar(10) PRIMARY KEY CONSTRAINT ck_students_student_id_format CHECK (student_id ~ '^[0-9]{10}$'),
  name              text        NOT NULL CONSTRAINT ck_students_name_length CHECK (char_length(name) BETWEEN 1 AND 64),
  college           text        NOT NULL DEFAULT '',
  major             text        NOT NULL DEFAULT '',
  admin_class_id    uuid        CONSTRAINT fk_students_admin_class REFERENCES org.classes(id) ON DELETE RESTRICT,
  elective_class_id uuid        CONSTRAINT fk_students_elective_class REFERENCES org.classes(id) ON DELETE RESTRICT,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT ck_students_has_class CHECK (admin_class_id IS NOT NULL OR elective_class_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS idx_students_admin_class ON org.students (admin_class_id);
CREATE INDEX IF NOT EXISTS idx_students_elective_class ON org.students (elective_class_id);

-- 3. 归属投影不再记录来源批次（先删外键约束，再删列）
ALTER TABLE IF EXISTS org.memberships DROP CONSTRAINT IF EXISTS fk_memberships_source_batch;
ALTER TABLE IF EXISTS org.memberships DROP COLUMN IF EXISTS source_batch_id;

-- 4. 删除旧批次表（先删条目，再删批次）
DROP TABLE IF EXISTS org.roster_entries;
DROP TABLE IF EXISTS org.roster_batches;
