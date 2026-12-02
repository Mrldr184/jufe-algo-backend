// Package migrations 内嵌 JUXFE Algo 的版本化数据库迁移 SQL（pressly/goose/v3 格式）。
//
// 第 1A 批起全站使用单一 PostgreSQL 库 algo，迁移由 goose 的 goose_db_version 表记录版本，
// 因此本目录是唯一一套迁移文件，不再按模块拆分。
package migrations

import "embed"

// FS 包含目录下全部 *.sql 迁移文件（goose 通过文件名前缀 NUMBER_ 解析版本号）。
//
//go:embed *.sql
var FS embed.FS
