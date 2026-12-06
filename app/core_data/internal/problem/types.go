package problem

// Phase 2：统一题号 / 题目链接解析的纯规则层。
//
// 本包不依赖数据库、不联网、不 import 其它业务包，便于表驱动单测。
// 约定：
//   - Platform 取值与 submit_logs / user_solved_problems.platform 完全一致（PascalCase）；
//   - UnifyKey 把「用户手填的题号 / 旧版含题名的 key / 规范题号」收敛成同一 canonical key；
//   - ParseLink 只做解析，不判断题目是否存在（存在性由 DAL 反查 user_solved_problems）。

// Platform 是受支持的 OJ 平台（与库表 platform 列取值一致）。
type Platform string

const (
	CodeForces Platform = "CodeForces"
	AtCoder    Platform = "AtCoder"
	NowCoder   Platform = "NowCoder"
	LuoGu      Platform = "LuoGu"
	QOJ        Platform = "QOJ"
	LeetCode   Platform = "LeetCode"
)

// taskProblemPlatforms 是允许作为「指定题」判定的平台。
// 力扣只有生涯汇总/近期明细，没有完整提交流水，只能用于刷题量或手动项。
var taskProblemPlatforms = []Platform{CodeForces, AtCoder, NowCoder, LuoGu, QOJ}

// IsTaskProblemPlatform 判断平台是否允许作为指定题。
func IsTaskProblemPlatform(p Platform) bool {
	for _, allowed := range taskProblemPlatforms {
		if p == allowed {
			return true
		}
	}
	return false
}

// ParsePlatform 把平台名归一为 Platform（大小写/首尾空格不敏感；LeetCode 也识别）。
func ParsePlatform(raw string) (Platform, bool) {
	switch normalizeToken(raw) {
	case "codeforces", "cf":
		return CodeForces, true
	case "atcoder", "atc":
		return AtCoder, true
	case "nowcoder", "nc", "牛客":
		return NowCoder, true
	case "luogu", "洛谷":
		return LuoGu, true
	case "qoj":
		return QOJ, true
	case "leetcode", "lc", "力扣":
		return LeetCode, true
	default:
		return "", false
	}
}

// Kind 是链接指向的对象类型。
type Kind string

const (
	KindProblem Kind = "problem" // 题目页
	KindContest Kind = "contest" // 比赛页（不能建指定题）
	KindOther   Kind = "other"   // 提交记录/用户页/题单等
)

// Link 是一次链接解析的结果。
type Link struct {
	Platform Platform `json:"platform"`
	Kind     Kind     `json:"kind"`
	// RawID 是平台原始标识（CF=contest-index、AtCoder=taskId、洛谷=PID…）。
	RawID string `json:"rawId"`
	// Key 是 UnifyKey 后的规范题号（可直接作为 task_items.problem_key）。
	Key string `json:"key"`
	// URL 是规范题目链接（纯题号输入时按平台规则生成，无法生成时为空）。
	URL string `json:"url"`
}

// Info 是 resolve 接口的逐行对外结果（字段名是前端契约，不能改）。
type Info struct {
	Raw          string   `json:"raw"`
	OK           bool     `json:"ok"`
	Platform     Platform `json:"platform,omitempty"`
	ProblemKey   string   `json:"problemKey,omitempty"`
	ProblemName  string   `json:"problemName,omitempty"`
	ProblemURL   string   `json:"problemUrl,omitempty"`
	Known        bool     `json:"known"`
	MySolved     bool     `json:"mySolved"`
	Solvers      int64    `json:"solvers"`
	Source       string   `json:"source"` // parsed=仅解析；db=解析+DB 补全；mixed=DB 命中但题名缺失
	ErrorCode    string   `json:"errorCode,omitempty"`
	ErrorMessage string   `json:"errorMessage,omitempty"`
}

// Meta 是可选联网元数据（当前不联网，保留结构供后续扩展）。
type Meta struct {
	Rating     int      `json:"rating,omitempty"`
	Difficulty string   `json:"difficulty,omitempty"`
	Tags       []string `json:"tags,omitempty"`
}

// 稳定错误码（前端按 errorCode 展示中文提示；errorMessage 由服务端给中文）。
const (
	CodeEmpty      = "LINK_EMPTY"
	CodeInvalid    = "LINK_INVALID"
	CodeAmbiguous  = "LINK_AMBIGUOUS"
	CodeNotProblem = "LINK_NOT_PROBLEM"
	CodeNotOJ      = "LINK_NOT_OJ"
)

// Error 是带稳定错误码的解析错误。
type Error struct {
	Code    string
	Message string
}

// Error 实现 error 接口。
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// NewError 构造带错误码的解析错误。
func NewError(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

// CodeOf 返回错误的稳定错误码；非本包错误返回 LINK_INVALID。
func CodeOf(err error) string {
	if e, ok := err.(*Error); ok && e != nil && e.Code != "" {
		return e.Code
	}
	return CodeInvalid
}

// MessageOf 返回错误的中文提示；非本包错误返回通用提示。
func MessageOf(err error) string {
	if e, ok := err.(*Error); ok && e != nil && e.Message != "" {
		return e.Message
	}
	return "无法识别的题号或链接"
}
