package service

// CSV 单元格格式化工具（导出场景共用）。
//
// safeCSVCell 原在 task_stats.go，03 §4.8 要求「抽到 csvutil.go 并增强后任务完成度 CSV 一并复用」：
// 旧实现只看首字符 = + - @，前导空格/Tab/CR/LF 可以绕过（" =1+1"、"\t=cmd|..."）。
// 现在先 TrimLeft 空白再判断首字符，命中则在原值前加单引号；一份实现避免任务导出与做题记录导出漂移。

import "strings"

// safeCSVCell 防 CSV 公式注入：忽略前导空白后若以 = + - @ 开头，则前缀单引号。
// 反斜杠不做特殊处理（Excel 不把反斜杠当公式起始符）；中文/URL/题号（如 P1001）原样返回。
func safeCSVCell(value string) string {
	if value == "" {
		return value
	}
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed == "" {
		return value
	}
	switch trimmed[0] {
	case '=', '+', '-', '@':
		return "'" + value
	default:
		return value
	}
}
