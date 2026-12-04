package service

// 服务层公共小工具：登录态兜底与会话错误脱敏（原 group.go 中的实现，旧组模型下线后保留在这里）。

import (
	"context"

	"cwxu-algo/app/common/utils/auth"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
)

// requireSession 从请求上下文取当前登录会话。
// 全局 SessionAuthMiddleware 已强制登录，这里兜底处理上下文缺失（直接调用 service 的单测等）。
func requireSession(ctx context.Context) (*auth.Session, error) {
	sess, err := auth.FromContext(ctx)
	if err != nil || sess == nil {
		return nil, errors.Unauthorized("未登录", "请先登录")
	}
	return sess, nil
}

// internalError 只把通用中文提示返回给前端，DB/内部原始错误仅写入内部日志（SEC-17）。
func internalError(reason, operation string, cause error) error {
	log.Errorf("%s failed: %v", operation, cause)
	return errors.InternalServer(reason, "服务器内部错误，请稍后重试")
}
