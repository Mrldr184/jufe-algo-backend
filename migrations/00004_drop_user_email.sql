-- 00004_drop_user_email：删除邮箱列
--
-- 平台以用户名 / 学号识别账号，没有邮件登录或邮件通知；邮箱列与唯一索引一并删除，
-- 不保留历史数据、不做导出（00 D13）。
--
-- 空库重建时在 00003 之后执行；现网增量迁移只需执行本文件。

-- +goose Up
DROP INDEX IF EXISTS iam.uq_users_email_lower;
ALTER TABLE IF EXISTS iam.users DROP COLUMN IF EXISTS email;
