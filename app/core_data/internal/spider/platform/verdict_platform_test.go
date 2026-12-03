package platform

import (
	"cwxu-algo/app/core_data/internal/biz/service"
	"strconv"
	"testing"
)

// platformRawStatus 复刻 5 个 Provider 写入 model.SubmitLog.RawStatus 的取值方式：
//   - CodeForces / AtCoder / NowCoder 直接落平台原始判题文本；
//   - LuoGu 落整数状态码归一后的文本；
//   - QOJ 落页面状态文本归一后的文本。
func platformRawStatus(platform, raw string) string {
	switch platform {
	case "LuoGu":
		status, _ := strconv.Atoi(raw)
		return normalizeLuoGuStatus(status)
	case "QOJ":
		return normalizeQOJStatus(raw)
	default:
		return raw
	}
}

// 5 平台入口最终都走 service.NormalizeVerdict：这里用各平台真实原始状态验证
// 归一链路，覆盖 IOI 部分分（100/200 → UNKNOWN）等边界。
func TestPlatformRawStatusFlowsThroughNormalizeVerdict(t *testing.T) {
	cases := []struct {
		platform string
		raw      string
		want     string
	}{
		// CodeForces API verdict 原样落库
		{"CodeForces", "OK", "AC"},
		{"CodeForces", "WRONG_ANSWER", "WA"},
		{"CodeForces", "TIME_LIMIT_EXCEEDED", "TLE"},
		{"CodeForces", "MEMORY_LIMIT_EXCEEDED", "MLE"},
		{"CodeForces", "RUNTIME_ERROR", "RE"},
		{"CodeForces", "COMPILATION_ERROR", "CE"},
		{"CodeForces", "", "UNKNOWN"},
		// AtCoder API result 原样落库
		{"AtCoder", "AC", "AC"},
		{"AtCoder", "WA", "WA"},
		{"AtCoder", "TLE", "TLE"},
		{"AtCoder", "MLE", "MLE"},
		{"AtCoder", "RE", "RE"},
		{"AtCoder", "CE", "CE"},
		{"AtCoder", "QLE", "UNKNOWN"},
		// NowCoder 中文判题描述
		{"NowCoder", "答案正确", "AC"},
		{"NowCoder", "答案错误", "WA"},
		{"NowCoder", "运行超时", "TLE"},
		{"NowCoder", "运行错误", "RE"},
		{"NowCoder", "内存超限", "MLE"},
		{"NowCoder", "编译错误", "CE"},
		{"NowCoder", "输出超限", "OLE"},
		{"NowCoder", "格式错误", "PE"},
		{"NowCoder", "部分正确", "WA"},
		// LuoGu 整数状态码经 normalizeLuoGuStatus 归一
		{"LuoGu", "12", "AC"},
		{"LuoGu", "2", "CE"},
		{"LuoGu", "5", "TLE"},
		{"LuoGu", "6", "WA"},
		{"LuoGu", "7", "RE"},
		{"LuoGu", "3", "OLE"},
		{"LuoGu", "4", "MLE"},
		{"LuoGu", "0", "UNKNOWN"},
		{"LuoGu", "99", "UNKNOWN"},
		// QOJ：IOI 部分分 100/200 绝不能算 AC
		{"QOJ", "100", "AC"},
		{"QOJ", "Accepted", "AC"},
		{"QOJ", "100/100", "AC"},
		{"QOJ", "100/200", "UNKNOWN"},
		{"QOJ", "0/200", "UNKNOWN"},
		{"QOJ", "0", "WA"},
		{"QOJ", "Judging", "UNKNOWN"},
		{"QOJ", "Compile Error", "CE"},
		{"QOJ", "Time Limit Exceeded", "TLE"},
		{"QOJ", "Wrong Answer", "WA"},
		{"QOJ", "Runtime Error", "RE"},
		{"QOJ", "Memory Limit", "MLE"},
		// LeetCode 公开近期 AC 固定写入 AC
		{"LeetCode", "AC", "AC"},
	}
	for _, tt := range cases {
		got := service.NormalizeVerdict(platformRawStatus(tt.platform, tt.raw))
		if got != tt.want {
			t.Fatalf("%s NormalizeVerdict(%q) = %q, want %q", tt.platform, tt.raw, got, tt.want)
		}
	}
}
