package user

// 名单导入的 CLI 复入口：cmd/roster-import 只能 import 本包（不能直接 import internal），
// 这里把 internal/service 的 RosterService 包装成「预览 + 提交」一次性调用，保证 CLI 与后台接口行为一致。

import (
	"context"
	"os"
	"path/filepath"

	"cwxu-algo/app/common/permission"
	"cwxu-algo/app/user/internal/data"
	"cwxu-algo/app/user/internal/service"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// RosterImportOptions CLI 导入参数。
type RosterImportOptions struct {
	Kind         string // admin | elective
	Term         string // 2026-1
	FilePath     string // .xlsx / .csv 路径
	MarkLeft     bool   // 名单消失者是否标离校（默认只标 absent）
	UploadedBy   int64  // 上传者用户 ID（审计用，可为 0）
	OperatorRole int    // 操作者角色（默认管理员）
}

// RosterImportResult CLI 导入结果（JSON 可序列化）。
type RosterImportResult struct {
	BatchID  int64  `json:"batchId"`
	Kind     string `json:"kind"`
	Term     string `json:"term"`
	Total    int    `json:"total"`
	Added    int    `json:"added"`
	Updated  int    `json:"updated"`
	Removed  int    `json:"removed"`
	MarkLeft bool   `json:"markLeft"`
}

// ImportRosterFromFile 读取名单文件 → 预览批次 → 立即提交（CLI 首次上线专用）。
// 解析/校验失败（含重复学号、异常行）会整批拒绝，不写入任何用户数据。
func ImportRosterFromFile(ctx context.Context, db *gorm.DB, rdb *redis.Client, opts RosterImportOptions) (*RosterImportResult, error) {
	if db == nil {
		return nil, errRosterImportNoDB
	}
	content, err := os.ReadFile(opts.FilePath)
	if err != nil {
		return nil, err
	}
	role := opts.OperatorRole
	if role == 0 {
		role = permission.RoleAdmin
	}
	svc := service.NewRosterService(&data.Data{DB: db, RDB: rdb})
	preview, err := svc.PreviewBytes(ctx, opts.Kind, opts.Term, filepath.Base(opts.FilePath), content, opts.UploadedBy)
	if err != nil {
		return nil, err
	}
	commit, err := svc.Commit(ctx, preview.BatchID, opts.MarkLeft, opts.UploadedBy, role)
	if err != nil {
		return nil, err
	}
	return &RosterImportResult{
		BatchID:  preview.BatchID,
		Kind:     preview.Kind,
		Term:     preview.Term,
		Total:    preview.Total,
		Added:    commit.Added,
		Updated:  commit.Updated,
		Removed:  commit.Removed,
		MarkLeft: commit.MarkLeft,
	}, nil
}

// RosterImportErrorNoDB 数据库未初始化的错误（导出便于 CLI 打印）。
var RosterImportErrorNoDB = errRosterImportNoDB
