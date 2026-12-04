-- 0010_culture：二期文化板块（spec §9 / §13.1；决策 R11、R12、R18、R20、R22）
--
-- 设计要点：
--   1. culture_assets：图片元数据；文件本体落在 UPLOAD_DIR/yyyy/mm/<uuid>.<ext>，
--      DB 只存相对路径（stored_name），mime 由服务端二次嗅探后写入，扩展名也由服务端决定。
--   2. culture_articles：5 栏目（news/note/gallery/honor/club）+ 置顶 + 审核状态机
--      draft|pending|published|rejected|archived；学生投稿 pending，教师/助教/管理员直接 published；
--      计数（阅读/点赞/收藏）冗余在文章行，点赞/收藏在事务内 ±1。
--      category='honor' 只作为「关联荣誉长文」的载体，不出现在普通文章列表（由 service 过滤）。
--   3. culture_likes / culture_favorites：PK(article_id,user_id)，toggle 幂等；删除文章级联清理。
--   4. culture_honors：结构化荣誉墙（比赛/奖项/成员数组/时间/证书/关联文章/链接），
--      成员用 BIGINT[] 保存用户 ID，展示名由 user 模块 contracts 批量补全（core_data 不 JOIN users）。
--   5. 幂等：CREATE TABLE/INDEX IF NOT EXISTS；post-check DO 块显式校验表、列、CHECK、唯一约束、
--      数组列与列表索引。Down 仅用于空库/测试库对称性验证（生产回滚走 DB dump + 回退二进制）。
--
-- +goose Up

-- 1. culture_assets：上传图片元数据（文件路径不超过 128 字符；禁止路径穿越）
CREATE TABLE IF NOT EXISTS culture_assets (
  id            BIGSERIAL    PRIMARY KEY,
  uploader_id   BIGINT       NOT NULL CHECK (uploader_id > 0),
  stored_name   VARCHAR(128) NOT NULL,
  original_name VARCHAR(255) NOT NULL DEFAULT '',
  mime          VARCHAR(64)  NOT NULL CHECK (mime IN ('image/jpeg','image/png','image/webp')),
  size_bytes    INT          NOT NULL CHECK (size_bytes > 0 AND size_bytes <= 2097152),
  created_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT uq_culture_assets_stored_name UNIQUE (stored_name),
  CONSTRAINT ck_culture_assets_stored_name CHECK (
    btrim(stored_name) <> '' AND position('..' in stored_name) = 0
  )
);
CREATE INDEX IF NOT EXISTS idx_culture_assets_uploader ON culture_assets (uploader_id, created_at DESC);

-- 2. culture_articles：文章主体 + 审核状态机 + 冗余计数
CREATE TABLE IF NOT EXISTS culture_articles (
  id             BIGSERIAL    PRIMARY KEY,
  category       VARCHAR(16)  NOT NULL,
  title          VARCHAR(200) NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 200),
  summary        VARCHAR(500) NOT NULL DEFAULT '',
  content_md     TEXT         NOT NULL DEFAULT '',
  cover_asset_id BIGINT       NOT NULL DEFAULT 0,
  tags           TEXT[]       NOT NULL DEFAULT '{}',
  status         VARCHAR(16)  NOT NULL DEFAULT 'pending',
  pinned         BOOLEAN      NOT NULL DEFAULT FALSE,
  author_id      BIGINT       NOT NULL CHECK (author_id > 0),
  published_at   TIMESTAMPTZ,
  reviewer_id    BIGINT       NOT NULL DEFAULT 0,
  reject_reason  TEXT         NOT NULL DEFAULT '',
  view_count     BIGINT       NOT NULL DEFAULT 0 CHECK (view_count >= 0),
  like_count     INT          NOT NULL DEFAULT 0 CHECK (like_count >= 0),
  favorite_count INT          NOT NULL DEFAULT 0 CHECK (favorite_count >= 0),
  created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT ck_culture_articles_category CHECK (category IN ('news','note','gallery','honor','club')),
  CONSTRAINT ck_culture_articles_status CHECK (status IN ('draft','pending','published','rejected','archived')),
  -- 已发布文章必须有发布时间（审核通过时写 published_at）。
  CONSTRAINT ck_culture_articles_published CHECK (status <> 'published' OR published_at IS NOT NULL)
);
-- spec §13.3：列表按 (分类, 状态, 置顶, 发布时间) 过滤排序。
CREATE INDEX IF NOT EXISTS idx_culture_articles_list ON culture_articles (category, status, pinned DESC, published_at DESC);
-- 待审列表 / 后台按状态过滤。
CREATE INDEX IF NOT EXISTS idx_culture_articles_review ON culture_articles (status, created_at DESC, id DESC);
-- 我的投稿。
CREATE INDEX IF NOT EXISTS idx_culture_articles_author ON culture_articles (author_id, status, created_at DESC);
-- 置顶上限校验只扫已发布置顶行。
CREATE INDEX IF NOT EXISTS idx_culture_articles_pinned ON culture_articles (pinned, published_at DESC) WHERE pinned;

-- 3. culture_likes：点赞（toggle 幂等；删除文章级联清理）
CREATE TABLE IF NOT EXISTS culture_likes (
  article_id BIGINT      NOT NULL REFERENCES culture_articles(id) ON DELETE CASCADE,
  user_id    BIGINT      NOT NULL CHECK (user_id > 0),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (article_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_culture_likes_user ON culture_likes (user_id, created_at DESC);

-- 4. culture_favorites：收藏（「我的收藏」按 user_id + 收藏时间倒序）
CREATE TABLE IF NOT EXISTS culture_favorites (
  article_id BIGINT      NOT NULL REFERENCES culture_articles(id) ON DELETE CASCADE,
  user_id    BIGINT      NOT NULL CHECK (user_id > 0),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (article_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_culture_favorites_user ON culture_favorites (user_id, created_at DESC);

-- 5. culture_honors：结构化荣誉墙（成员数组 + 证书图 + 关联文章）
CREATE TABLE IF NOT EXISTS culture_honors (
  id                   BIGSERIAL    PRIMARY KEY,
  contest_name         VARCHAR(200) NOT NULL CHECK (length(btrim(contest_name)) BETWEEN 1 AND 200),
  award_level          VARCHAR(32)  NOT NULL CHECK (length(btrim(award_level)) BETWEEN 1 AND 32),
  member_user_ids      BIGINT[]     NOT NULL DEFAULT '{}',
  award_date           DATE,
  certificate_asset_id BIGINT       NOT NULL DEFAULT 0,
  article_id           BIGINT       NOT NULL DEFAULT 0,
  link                 TEXT         NOT NULL DEFAULT '',
  created_by           BIGINT       NOT NULL CHECK (created_by > 0),
  created_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_culture_honors_award_date ON culture_honors (award_date DESC NULLS LAST, id DESC);
CREATE INDEX IF NOT EXISTS idx_culture_honors_article ON culture_honors (article_id) WHERE article_id > 0;

-- 6. 迁移后置校验（表 / 关键列 / CHECK / 唯一约束 / 主键 / 数组列 / 索引）
-- +goose StatementBegin
DO $$
BEGIN
  IF to_regclass('public.culture_assets') IS NULL
     OR to_regclass('public.culture_articles') IS NULL
     OR to_regclass('public.culture_likes') IS NULL
     OR to_regclass('public.culture_favorites') IS NULL
     OR to_regclass('public.culture_honors') IS NULL THEN
    RAISE EXCEPTION '0010 migration verification failed: culture tables are missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'culture_articles'
       AND column_name = 'tags' AND udt_name = '_text'
  ) THEN
    RAISE EXCEPTION '0010 migration verification failed: culture_articles.tags is missing or not text[]';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'culture_honors'
       AND column_name = 'member_user_ids' AND udt_name = '_int8'
  ) THEN
    RAISE EXCEPTION '0010 migration verification failed: culture_honors.member_user_ids is missing or not bigint[]';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'culture_articles'
       AND column_name = 'published_at' AND is_nullable = 'YES'
  ) THEN
    RAISE EXCEPTION '0010 migration verification failed: culture_articles.published_at is missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.culture_articles'::regclass
       AND conname = 'ck_culture_articles_category'
       AND contype = 'c'
  ) THEN
    RAISE EXCEPTION '0010 migration verification failed: ck_culture_articles_category is missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.culture_articles'::regclass
       AND conname = 'ck_culture_articles_status'
       AND contype = 'c'
  ) THEN
    RAISE EXCEPTION '0010 migration verification failed: ck_culture_articles_status is missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.culture_assets'::regclass
       AND conname = 'uq_culture_assets_stored_name'
       AND contype = 'u'
  ) THEN
    RAISE EXCEPTION '0010 migration verification failed: uq_culture_assets_stored_name is missing';
  END IF;

  -- 点赞/收藏主键必须是 (article_id,user_id) 两列。
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.culture_likes'::regclass
       AND contype = 'p'
       AND array_length(conkey, 1) = 2
  ) THEN
    RAISE EXCEPTION '0010 migration verification failed: culture_likes primary key (article_id,user_id) is missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_indexes
     WHERE schemaname = 'public' AND indexname = 'idx_culture_articles_list'
  ) THEN
    RAISE EXCEPTION '0010 migration verification failed: idx_culture_articles_list is missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_indexes
     WHERE schemaname = 'public' AND indexname = 'idx_culture_articles_pinned'
  ) THEN
    RAISE EXCEPTION '0010 migration verification failed: idx_culture_articles_pinned is missing';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 仅用于空库/测试库迁移对称性验证；生产回滚走 DB dump + 回退二进制。
DROP TABLE IF EXISTS culture_honors CASCADE;
DROP TABLE IF EXISTS culture_favorites CASCADE;
DROP TABLE IF EXISTS culture_likes CASCADE;
DROP TABLE IF EXISTS culture_articles CASCADE;
DROP TABLE IF EXISTS culture_assets CASCADE;
