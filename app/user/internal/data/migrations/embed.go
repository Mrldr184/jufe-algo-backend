// Package migrations 内嵌本服务的版本化迁移 SQL。
package migrations

import "embed"

// FS 包含目录下全部 *.sql 迁移文件。
//
//go:embed *.sql
var FS embed.FS
