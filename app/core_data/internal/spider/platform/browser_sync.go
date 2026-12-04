package platform

// 本文件导出浏览器插件同步需要的判题/语言映射（与阶段 1 服务端抓取共用同一套口径）。

import (
	"fmt"
	"strings"
)

// NormalizeLuoGuStatus 导出洛谷数字状态 → 归一化 verdict（复用服务端抓取映射）。
func NormalizeLuoGuStatus(status int) string { return normalizeLuoGuStatus(status) }

// NormalizeQOJResult 导出 QOJ verdict 文本 → 归一化 verdict；空 verdict 视为非法。
func NormalizeQOJResult(raw string) (string, error) {
	status := strings.TrimSpace(raw)
	if status == "" {
		return "", fmt.Errorf("qoj verdict is empty")
	}
	normalized := normalizeQOJStatus(status)
	if normalized == "" {
		return "", fmt.Errorf("qoj verdict invalid: %q", raw)
	}
	return normalized, nil
}
