package domain

// 插件同步会话的纯规则（W3d 切片 B；《数据从哪里来》）。
//
// 不 import pgx/http/river：只做限额、摘要、页序/重扫、完成判定等可单测的纯函数。
// restart 的可持久化状态在分页回执（plugin_sync_pages.restart），不在 sessions 表；
// generation 是绑定代次（platform_accounts.binding_version），与 restart 无关。

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"jufe-algo/internal/platform/problem"
)

// 平台硬上限（《数据从哪里来》 / OpenAPI PluginSyncLimits）。
const (
	PluginLuoguPerPage    = 20
	PluginLuoguMaxPages   = 500
	PluginLuoguMaxRecords = 10000

	PluginQOJPerPage    = 100
	PluginQOJMaxPages   = 200
	PluginQOJMaxRecords = 20000

	PluginAtCoderPerPage    = 100
	PluginAtCoderMaxPages   = 2000
	PluginAtCoderMaxRecords = 200000
)

const (
	// PluginSyncAbandonedGrace 是无进展会话可被新 start 替换前的等待时间。
	PluginSyncAbandonedGrace = 2 * time.Minute
	// PluginSyncMaxRestarts 是单会话最大重扫次数（0=首次，1..3=重扫）。
	PluginSyncMaxRestarts = 3
	// PluginSyncMaxRemoteCount 是 start 请求可声明的远端总数上限（OpenAPI maximum）。
	PluginSyncMaxRemoteCount = 10_000_000
)

// 会话 / 运行状态（对齐 db CHECK）。
const (
	PluginSyncSessionActive     = "ACTIVE"
	PluginSyncSessionDone       = "DONE"
	PluginSyncSessionTerminated = "TERMINATED"

	PluginSyncRunRunning    = "RUNNING"
	PluginSyncRunSucceeded  = "SUCCEEDED"
	PluginSyncRunFailed     = "FAILED"
	PluginSyncRunTerminated = "TERMINATED"
)

// 完成原因（runs.completion_reason / status API 的 last_error 口径）。
const (
	PluginSyncCompletionRemoteEnd   = "remote_end"
	PluginSyncCompletionRemoteCount = "remote_count"
)

// 终止原因（会话/运行终态；restart 超限对外映射 409 SYNC_RESTART_EXCEEDED）。
const (
	PluginSyncTerminationRestartExceeded = "restart_exceeded"
	PluginSyncTerminationPageLimit       = "page_limit"
	PluginSyncTerminationRecordLimit     = "record_limit"
	// PluginSyncTerminationExpired 是 TTL 过期清理写 run.completion_reason 的终态原因
	// （《数据从哪里来》：会话 30 分钟 TTL；会话过期后不允许留下 RUNNING 的运行审计行）。
	PluginSyncTerminationExpired = "expired"
)

var (
	// ErrPluginSyncPageInvalid 是页参数/页大小错误（400/422）。
	ErrPluginSyncPageInvalid = problem.ErrInvalid("同步页参数无效。")
	// ErrPluginSyncPageOrder 是页序错误（422）。
	ErrPluginSyncPageOrder = problem.ErrUnprocessable("同步页顺序无效。")
)

// PluginSyncRecordDigest 是参与摘要的四字段子集；可选字段（题名/语言/比赛号等）不参与。
type PluginSyncRecordDigest struct {
	ExternalSubmitID string
	ProblemKey       string
	Verdict          string
	SubmittedAt      time.Time
}

// PluginSyncPageDigest 按负责人裁决 I-166 逐字节计算：
// hex(sha256(UTF-8))；每条 record 用 0x1f 连接四个字段，record 之间用 0x1e，末尾不加；
// 时间戳取 Unix 毫秒的十进制表示。
func PluginSyncPageDigest(records []PluginSyncRecordDigest) string {
	encoded := make([]string, 0, len(records))
	for _, record := range records {
		encoded = append(encoded, strings.Join([]string{
			record.ExternalSubmitID,
			record.ProblemKey,
			record.Verdict,
			strconv.FormatInt(record.SubmittedAt.UnixMilli(), 10),
		}, ""))
	}
	sum := sha256.Sum256([]byte(strings.Join(encoded, "")))
	return hex.EncodeToString(sum[:])
}

// ValidatePluginSyncRecord 拒绝摘要/入库都无法接受的最小字段缺失。
func ValidatePluginSyncRecord(record PluginSyncRecordDigest) error {
	switch {
	case strings.TrimSpace(record.ExternalSubmitID) == "":
		return ErrPluginSyncPageInvalid
	case strings.TrimSpace(record.ProblemKey) == "":
		return ErrPluginSyncPageInvalid
	case strings.TrimSpace(record.Verdict) == "":
		return ErrPluginSyncPageInvalid
	case record.SubmittedAt.IsZero():
		return ErrPluginSyncPageInvalid
	}
	return nil
}

// NewPluginSyncToken 生成 32 字节随机十六进制会话 token（明文只返回一次，落库只存 sha256）。
func NewPluginSyncToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// PluginSyncPageState 是判定一页所需的会话事实（累计计数不含本页）。
type PluginSyncPageState struct {
	ExpectedPage    int
	MaxRestart      int
	PagesReceived   int64
	RecordsReceived int64
	RemoteCount     int64
	Limits          SyncLimits
}

// PluginSyncPageInput 是本页输入（Digest 为客户端摘要，ReceiptDigest 为同页已有回执摘要）。
type PluginSyncPageInput struct {
	Page          int
	RecordsCount  int
	Digest        string
	HasNext       bool
	HasReceipt    bool
	ReceiptDigest string
}

// PluginSyncPageOutcome 是页处理决策。Ingest=false 时不得写 submissions/solved 或回执。
type PluginSyncPageOutcome struct {
	Duplicate         bool
	Restart           bool
	RestartIndex      int
	Ingest            bool
	Completed         bool
	CompletionReason  string
	NextExpectedPage  int
	Terminated        bool
	TerminationReason string
}

// CheckPluginSyncPage 校验并分类一页：
//   - page==expected 且无回执 -> 正常页；
//   - page==expected 或 expected-1 且回执 digest 相同 -> duplicate；
//   - page==expected 或 expected-1 且回执 digest 不同（或 expected-1 无回执）-> restart；
//   - 其他 -> ErrPluginSyncPageOrder。
//
// restart 时触发页本身按 newRestart=max+1 ingest，expected_page 回到 1；超过 3 次则 Terminated。
// 累计 pages/records 超限同样 Terminated（不 ingest）。
func CheckPluginSyncPage(state PluginSyncPageState, in PluginSyncPageInput) (PluginSyncPageOutcome, error) {
	if err := validatePluginSyncPageShape(state, in); err != nil {
		return PluginSyncPageOutcome{}, err
	}
	if in.Page > state.Limits.MaxPages {
		return terminatedPluginSyncPage(state, PluginSyncTerminationPageLimit), nil
	}
	duplicate, restart, err := classifyPluginSyncPage(state, in)
	if err != nil {
		return PluginSyncPageOutcome{}, err
	}
	if duplicate {
		return PluginSyncPageOutcome{
			Duplicate: true, RestartIndex: state.MaxRestart, NextExpectedPage: state.ExpectedPage,
		}, nil
	}
	restartIndex := state.MaxRestart
	if restart {
		restartIndex++
		if restartIndex > PluginSyncMaxRestarts {
			return terminatedPluginSyncPage(state, PluginSyncTerminationRestartExceeded), nil
		}
	}
	if limit := pluginSyncLimit(state, in); limit != "" {
		return terminatedPluginSyncPage(state, limit), nil
	}
	nextPage := in.Page + 1
	if restart {
		nextPage = 1
	}
	outcome := PluginSyncPageOutcome{
		Restart: restart, RestartIndex: restartIndex, Ingest: true, NextExpectedPage: nextPage,
	}
	if !restart {
		outcome.Completed, outcome.CompletionReason = PluginSyncComplete(
			state.RemoteCount, state.RecordsReceived+int64(in.RecordsCount), in.HasNext)
	}
	return outcome, nil
}

// PluginSyncComplete 按 《数据从哪里来》 判定完成：has_next=false 优先 remote_end；
// 否则 remote_count>0 且累计 records>=remote_count 时 remote_count。
func PluginSyncComplete(remoteCount, recordsReceived int64, hasNext bool) (bool, string) {
	if !hasNext {
		return true, PluginSyncCompletionRemoteEnd
	}
	if remoteCount > 0 && recordsReceived >= remoteCount {
		return true, PluginSyncCompletionRemoteCount
	}
	return false, ""
}

func validatePluginSyncPageShape(state PluginSyncPageState, in PluginSyncPageInput) error {
	if state.Limits.PerPage <= 0 || state.Limits.MaxPages <= 0 || state.Limits.MaxRecords <= 0 {
		return ErrPluginSyncPageInvalid
	}
	if in.Page < 1 || in.RecordsCount < 0 || in.RecordsCount > state.Limits.PerPage {
		return ErrPluginSyncPageInvalid
	}
	return nil
}

func classifyPluginSyncPage(state PluginSyncPageState, in PluginSyncPageInput) (bool, bool, error) {
	switch {
	case in.Page == state.ExpectedPage:
		if !in.HasReceipt {
			return false, false, nil
		}
		return in.ReceiptDigest == in.Digest, in.ReceiptDigest != in.Digest, nil
	case in.Page == state.ExpectedPage-1:
		if in.HasReceipt && in.ReceiptDigest == in.Digest {
			return true, false, nil
		}
		return false, true, nil
	default:
		return false, false, ErrPluginSyncPageOrder
	}
}

func pluginSyncLimit(state PluginSyncPageState, in PluginSyncPageInput) string {
	if state.PagesReceived+1 > int64(state.Limits.MaxPages) {
		return PluginSyncTerminationPageLimit
	}
	if state.RecordsReceived+int64(in.RecordsCount) > int64(state.Limits.MaxRecords) {
		return PluginSyncTerminationRecordLimit
	}
	return ""
}

func terminatedPluginSyncPage(state PluginSyncPageState, reason string) PluginSyncPageOutcome {
	return PluginSyncPageOutcome{
		Terminated: true, TerminationReason: reason,
		RestartIndex: state.MaxRestart, NextExpectedPage: state.ExpectedPage,
	}
}
