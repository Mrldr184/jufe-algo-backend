package dal

import (
	"context"
	"cwxu-algo/app/user/internal/data/model"
)

// RecordOperation 写入 user 模块的操作日志（service 固定为 user）。
func (d *ProfileDal) RecordOperation(ctx context.Context, item model.OperationLog) error {
	item.Service = model.OperationLogServiceUser
	return d.db.WithContext(ctx).Create(&item).Error
}

// RecordOperation 写入 user 模块的操作日志（service 固定为 user）。
func (d *GroupDal) RecordOperation(ctx context.Context, item model.OperationLog) error {
	item.Service = model.OperationLogServiceUser
	return d.db.WithContext(ctx).Create(&item).Error
}
