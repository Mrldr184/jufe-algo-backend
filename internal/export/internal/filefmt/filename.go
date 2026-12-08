package filefmt

import (
	"strings"
	"unicode/utf8"
)

const maxFilenameRunes = 80

// Filename 生成「学号-姓名.ext」：学号优先 10 位、回落 7 位、再回落 username，
// 都为空时回落 user；姓名与学号相同则不重复拼接。非法字符与控制字符直接删除，
// 整个文件名（含扩展名）截断到 80 个字符。
func Filename(studentNo10, studentNo7, name, username, ext string) string {
	id := strings.TrimSpace(studentNo10)
	if id == "" {
		id = strings.TrimSpace(studentNo7)
	}
	if id == "" {
		id = strings.TrimSpace(username)
	}
	if id == "" {
		id = "user"
	}
	base := id
	if n := strings.TrimSpace(name); n != "" && n != id {
		base = id + "-" + n
	}
	base = cleanFilename(base)
	if base == "" || base == "." || base == ".." {
		base = "user"
	}
	suffix := ""
	if e := cleanExtension(ext); e != "" {
		suffix = "." + e
	}
	budget := maxFilenameRunes - utf8.RuneCountInString(suffix)
	if budget < 1 {
		budget = 1
	}
	return truncateRunes(base, budget) + suffix
}

// ContentDisposition 生成 RFC 6266 下载响应头：filename= ASCII 兜底 + filename*= RFC 5987。
func ContentDisposition(filename string) string {
	name := strings.TrimSpace(filename)
	if name == "" {
		name = "export"
	}
	return "attachment; filename=\"" + asciiFallback(name) + "\"; filename*=UTF-8''" + encodeRFC5987(name)
}

func cleanExtension(ext string) string {
	ext = strings.TrimPrefix(strings.TrimSpace(ext), ".")
	ext = cleanFilename(ext)
	if ext == "" {
		return ""
	}
	return truncateRunes(ext, 10)
}

func cleanFilename(raw string) string {
	var out strings.Builder
	out.Grow(len(raw))
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			continue
		}
		switch r {
		case '\\', '/', ':', '*', '?', '"', '<', '>', '|':
			continue
		}
		out.WriteRune(r)
	}
	return strings.TrimSpace(out.String())
}

func truncateRunes(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	return strings.TrimRight(string([]rune(value)[:limit]), " ")
}

func asciiFallback(name string) string {
	var out strings.Builder
	out.Grow(len(name))
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '_', r == '.', r == ' ':
			out.WriteRune(r)
		default:
			out.WriteByte('_')
		}
	}
	if out.Len() == 0 {
		return "export"
	}
	return out.String()
}

// encodeRFC5987 严格按 RFC 5987 attr-char percent-encode（UTF-8 字节逐字节编码）。
func encodeRFC5987(name string) string {
	const upperHex = "0123456789ABCDEF"
	var out strings.Builder
	out.Grow(len(name) * 3)
	for i := 0; i < len(name); i++ {
		c := name[i]
		if isRFC5987AttrChar(c) {
			out.WriteByte(c)
			continue
		}
		out.WriteByte('%')
		out.WriteByte(upperHex[c>>4])
		out.WriteByte(upperHex[c&0x0f])
	}
	return out.String()
}

func isRFC5987AttrChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	switch c {
	case '!', '#', '$', '&', '+', '-', '.', '^', '_', 0x60, '|', '~':
		return true
	default:
		return false
	}
}
