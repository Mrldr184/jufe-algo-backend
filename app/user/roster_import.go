package user

// 名单导入的 CLI 复入口：cmd/roster-import 只能 import 本包（不能直接 import internal），
// 这里把 internal/service 的 RosterService 包装成「预览 + 提交」一次性调用，保证 CLI 与后台接口行为一致。
// v1：无学期参数、无离校标记（导入不自动推断移除，离校由后台手动改 users.status）。

import (
	"context"
	"os"
	"path/filepath"

	"jufe-algo/app/common/permission"
	"jufe-algo/app/user/internal/data"
	"jufe-algo/app/user/internal/service"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// RosterImportOptions CLI 导入参数。
type RosterImportOptions struct {
	Kind         string // admin | elective
	FilePath     string // .xlsx / .csv 路径
	UploadedBy   int64  // 上传者用户 ID（审计用，可为 0）
	OperatorRole int    // 操作者角色（默认管理员）
}

// RosterImportResult CLI 导入结果（JSON 可序列化；v1 无移除/离校标记字段）。
type RosterImportResult struct {
	BatchID   int64  `json:"batchId"`
	Kind      string `json:"kind"`
	Total     int    `json:"total"`
	Added     int    `json:"added"`
	Updated   int    `json:"updated"`
	Unchanged int    `json:"unchanged"`
}

// ImportRosterFromFile 读取名单文件 → 预览批次 → 立即提交（CLI 首次上线专用）。
// 解析/校验失败（含重复学号、异常行、选班姓名匹配失败）会整批拒绝，不写入任何用户数据。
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
	preview, err := svc.PreviewBytes(ctx, opts.Kind, filepath.Base(opts.FilePath), content, opts.UploadedBy)
	if err != nil {
		return nil, err
	}
	commit, err := svc.Commit(ctx, preview.BatchID, opts.UploadedBy, role)
	if err != nil {
		return nil, err
	}
	return &RosterImportResult{
		BatchID:   preview.BatchID,
		Kind:      preview.Kind,
		Total:     preview.Total,
		Added:     commit.Added,
		Updated:   commit.Updated,
		Unchanged: commit.Unchanged,
	}, nil
}
