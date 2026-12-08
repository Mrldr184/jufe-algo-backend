package filefmt

import "strings"

// SanitizeCell 防 CSV/TSV 公式注入：忽略前导空格/Tab/CR/LF 后，若首字符是 = + - @，
// 就在原始值前加单引号。保留原始值（包括前导空白），避免吞掉用户正文。
func SanitizeCell(value string) string {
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
