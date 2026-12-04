package platform

// 洛谷服务端抓取已下线（v5 §6.7 / D9）：提交记录只允许阶段 2 浏览器插件在学生本人登录态下同步。
// 本文件不再包含账号密码登录、图形验证码与第三方 OCR（api.alistgo.com）链路；
// 只保留判题状态 / 语言映射等纯函数，供插件同步、前端展示与注册表复用。

import (
	"cwxu-algo/app/core_data/internal/data/model"
	"cwxu-algo/app/core_data/internal/spider"
	"fmt"
)

// NewLuoGu 是洛谷 Provider 的占位实现：服务端提交抓取已硬禁用，永远返回明确错误。
type NewLuoGu struct{}

// FetchSubmitLog 明确拒绝服务端抓取（阶段 2 起由浏览器插件同步）。
// IsServerSyncEnabled(LuoGu) 恒为 false，正常情况下该函数不会被调用；
// 这里仍返回可识别的错误，保证任何遗留调用方 fail-closed 且拿到用户可读提示。
func (lg *NewLuoGu) FetchSubmitLog(int64, string, bool) ([]model.SubmitLog, error) {
	return nil, fmt.Errorf("LuoGu 服务端抓取已下线，请安装浏览器同步插件同步提交记录: %w", spider.ErrCredentialsNotConfigured)
}

// luoguLanguageName 洛谷提交记录 language 字段（整数 ID 1..34）→ 可读语言名。
// 同时供阶段 2 浏览器同步插件上报复用。
var luoguLanguageName = map[int]string{
	1:  "Pascal",
	2:  "C",
	3:  "C++98",
	4:  "C++11",
	5:  "提交答案",
	6:  "Python 2",
	7:  "Python 3",
	8:  "Java 8",
	9:  "Node.js LTS",
	10: "Shell",
	11: "C++14",
	12: "C++17",
	13: "Ruby",
	14: "Go",
	15: "Rust",
	16: "PHP",
	17: "C# Mono",
	18: "Visual Basic Mono",
	19: "Haskell",
	20: "Kotlin/Native",
	21: "Kotlin/JVM",
	22: "Scala",
	23: "Perl",
	24: "PyPy 2",
	25: "PyPy 3",
	26: "文言",
	27: "C++20",
	28: "C++14 (GCC 9)",
	29: "F#.NET",
	30: "OCaml",
	31: "Julia",
	32: "Lua",
	33: "Java 21",
	34: "C++23",
}

// LuoGuLanguageName 将洛谷数字语言 ID 映射为展示语言名，未知 ID 回退 "Others"。
func LuoGuLanguageName(language int) string {
	if name, ok := luoguLanguageName[language]; ok {
		return name
	}
	return "Others"
}

func normalizeLuoGuStatus(status int) string {
	switch status {
	case 12:
		return "AC"
	case 2:
		return "CE"
	case 5:
		return "TLE"
	case 6:
		return "WA"
	case 7:
		return "RE"
	case 11, 14:
		return "WA"
	case 0, 1:
		return "UNKNOWN"
	case 3:
		return "OLE"
	case 4:
		return "MLE"
	default:
		return fmt.Sprintf("LuoGu:%d", status)
	}
}

// NormalizeLuoGuStatus 导出洛谷数字状态 → 归一化 verdict（插件同步复用同一口径）。
func NormalizeLuoGuStatus(status int) string { return normalizeLuoGuStatus(status) }

func (lg *NewLuoGu) Name() string { return spider.LuoGu }

func init() {
	spider.Register(&NewLuoGu{})
}
