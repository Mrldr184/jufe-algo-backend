package service

// 阶段 2 洛谷/QOJ 浏览器插件同步服务：3 个无 Cookie 接口（start/status/page）+ Redis Lua
// 状态机。协议与状态机照 goalgo/app/core_data/internal/service/luogu_sync.go 移植，
// 落库复用 JUFE 的 submit_logs + user_solved_problems 事务骨架（biz/service/client_sync_import.go）。

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"jufe-algo/app/common/contracts"
	bizservice "jufe-algo/app/core_data/internal/biz/service"
	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"
	spiderpkg "jufe-algo/app/core_data/internal/spider"
	"jufe-algo/app/core_data/internal/spider/platform"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	// ClientSyncPluginTokenHeader 是插件 device_token 请求头。
	ClientSyncPluginTokenHeader = "X-Jufe-Plugin-Token"
	// ClientSyncSessionHeader 是同步会话 token 请求头。
	ClientSyncSessionHeader = "X-Jufe-Sync-Session"
	// ClientSyncScope 与 user 模块插件授权 scope 保持一致（v5 §6.4.1）。
	ClientSyncScope = "oj.sync"

	clientSyncSessionTTL     = 30 * time.Minute
	clientSyncCooldown       = 5 * time.Minute
	clientSyncPageDelay      = 500 * time.Millisecond
	clientSyncMaxRestarts    = 3
	clientSyncAbandonedGrace = 2 * time.Minute
	clientSyncLockTTL        = 10 * time.Second
	clientSyncRetention      = 7 * 24 * time.Hour
	// clientSyncTerminatedTTL 是「撤销授权终止会话」后保留终止标记的时长（供 Status 幂等读取）。
	clientSyncTerminatedTTL = 5 * time.Minute
	// 首次全量保护：单会话最多 500 页、最多写入 20000 条，超出终止并保留断点。
	clientSyncMaxPages     = 500
	clientSyncMaxInserted  = 20000
	clientSyncLuoguPerPage = 20
	clientSyncQOJPerPage   = 100
	clientSyncMaxRemote    = 10_000_000
	// clientSyncAuthorizationRevokedKeyPrefix 与 user 模块撤销授权时写的 Redis 标记键保持一致。
	clientSyncAuthorizationRevokedKeyPrefix = "luogu:plugin:authorization:revoked:"
)

var (
	clientSyncLuoguUIDPattern    = regexp.MustCompile("^[1-9][0-9]{0,18}$")
	clientSyncQOJUsernamePattern = regexp.MustCompile("^[A-Za-z0-9_]{1,64}$")
	clientSyncRequestIDPattern   = regexp.MustCompile("^[A-Za-z0-9_-]{43}$")
	clientSyncSubmitIDPattern    = regexp.MustCompile("^[1-9][0-9]{0,19}$")
	clientSyncLuoguProblemID     = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")
	clientSyncQOJProblemID       = regexp.MustCompile("^[1-9][0-9]{0,9}$")
	clientSyncQOJTimePattern     = regexp.MustCompile("^[0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2}$")

	errClientSyncSessionTokenEmpty = errors.New("client sync session token empty")
)

// pluginTokenValidator 由 contracts.UserBridge 提供（B2 已实现 ValidatePluginToken）。
type pluginTokenValidator interface {
	ValidatePluginToken(ctx context.Context, token, scope string) (*contracts.PluginTokenInfo, error)
}

// clientSyncImporter 由 biz/service.SpiderUseCase 实现，只写真实提交与去重过题表。
type clientSyncImporter interface {
	ImportClientSyncPage(ctx context.Context, userID int64, platform string, generation int64, logs []model.SubmitLog, meta bizservice.ClientSyncPageImport) (bizservice.ClientSyncPageImportResult, error)
}

// clientSyncSession 是 Redis 会话快照（字段名与 Lua HSET 保持一致）。
type clientSyncSession struct {
	ID              string
	TokenHash       string
	AuthorizationID int64
	UserID          int64
	OJUID           string
	Platform        string
	ClientKind      string
	ClientVersion   string
	Status          string // running / terminated
	RequestIDHash   string
	Generation      int64
	ExpectedPage    int32
	FirstSubmitID   string
	RemoteCount     int32
	PerPage         int32
	OldCheckpoint   string
	Inserted        int64
	ProcessedPages  int32
	Restarts        int32
	LastPage        int32
	LastPageDigest  string
	LastResponse    string
	LastProcessedMS int64
	StartedMS       int64
	ExpiresAt       int64
	NextAvailableAt int64
	Done            bool
}

func clientSyncSessionKey(id string) string { return "luogu:sync:session:" + id }
func clientSyncTokenKey(hash string) string { return "luogu:sync:token:" + hash }
func clientSyncActiveKey(userID int64, subject string) string {
	return fmt.Sprintf("luogu:sync:active:%d:%s", userID, subject)
}
func clientSyncCooldownKey(userID int64, subject string) string {
	return fmt.Sprintf("luogu:sync:cooldown:%d:%s", userID, subject)
}
func clientSyncAuthorizationRevokedKey(authorizationID int64) string {
	return fmt.Sprintf("%s%d", clientSyncAuthorizationRevokedKeyPrefix, authorizationID)
}
func clientSyncIssuanceKey(authorizationID int64, requestIDHash string) string {
	return fmt.Sprintf("luogu:sync:issuance:%d:%s", authorizationID, requestIDHash)
}
func clientSyncLockKey(id string) string { return "luogu:sync:lock:" + id }
func clientSyncUserSessionsKey(userID int64) string {
	return fmt.Sprintf("luogu:sync:user-sessions:%d", userID)
}
func clientSyncUserUIDsKey(userID int64) string {
	return fmt.Sprintf("luogu:sync:user-uids:%d", userID)
}

func lua(parts ...string) string { return strings.Join(parts, "\n") }

// clientSyncStartScript：issuance 重放 → active 忙/abandoned → cooldown → 建会话。
// KEYS: 1 active 2 cooldown 3 session 4 token 5 issuance 6 userSessions 7 userUIDs
// ARGV: 1 sessionKeyPrefix 2 nextAvailableAt 3 cooldownMS 4 sessionID 5 tokenHash 6 authorizationID
//
//	7 userID 8 ojUID 9 clientKind 10 generation 11 oldCheckpoint 12 expiresAt 13 sessionTTLMS
//	14 requestIDHash 15 platform 16 nowMS 17 abandonedGraceMS 18 clientVersion
var clientSyncStartScript = redis.NewScript(lua(
	"local issued = redis.call('GET', KEYS[5])",
	"if issued then",
	"  local issuedSession = ARGV[1] .. issued",
	"  if redis.call('EXISTS', issuedSession) == 1 and redis.call('HGET', issuedSession, 'request_id_hash') == ARGV[14] and redis.call('HGET', issuedSession, 'authorization_id') == ARGV[6] then",
	"    return {'REPLAY', issued}",
	"  end",
	"  redis.call('DEL', KEYS[5])",
	"end",
	"local active = redis.call('GET', KEYS[1])",
	"if active then",
	"  local activeSession = ARGV[1] .. active",
	"  if redis.call('EXISTS', activeSession) == 1 then",
	"    if redis.call('HGET', activeSession, 'done') == '1' then",
	"      redis.call('DEL', KEYS[1])",
	"    else",
	"      local lastMS = tonumber(redis.call('HGET', activeSession, 'last_processed_ms') or '0')",
	"      local startedMS = tonumber(redis.call('HGET', activeSession, 'started_ms') or '0')",
	"      local ref = lastMS",
	"      if ref == 0 then ref = startedMS end",
	"      if tonumber(ARGV[16]) - ref < tonumber(ARGV[17]) then",
	"        return {'BUSY', active}",
	"      end",
	"      redis.call('DEL', KEYS[1])",
	"    end",
	"  else",
	"    redis.call('DEL', KEYS[1])",
	"  end",
	"end",
	"local cooldown = redis.call('GET', KEYS[2])",
	"if cooldown then return {'COOLDOWN', cooldown} end",
	"redis.call('HSET', KEYS[3],",
	"  'id', ARGV[4], 'status', 'running', 'token_hash', ARGV[5], 'authorization_id', ARGV[6],",
	"  'user_id', ARGV[7], 'oj_uid', ARGV[8], 'client_kind', ARGV[9], 'client_version', ARGV[18],",
	"  'platform', ARGV[15], 'request_id_hash', ARGV[14], 'generation', ARGV[10],",
	"  'expected_page', '1', 'first_submit_id', '', 'remote_count', '-1', 'per_page', '0',",
	"  'old_checkpoint', ARGV[11], 'inserted', '0', 'processed_pages', '0', 'restarts', '0',",
	"  'last_page', '0', 'last_page_digest', '', 'last_response', '',",
	"  'last_processed_ms', '0', 'started_ms', ARGV[16], 'expires_at', ARGV[12],",
	"  'next_available_at', ARGV[2], 'done', '0')",
	"redis.call('PEXPIRE', KEYS[3], ARGV[13])",
	"redis.call('SET', KEYS[1], ARGV[4], 'PX', ARGV[13])",
	"redis.call('SET', KEYS[4], ARGV[4], 'PX', ARGV[13])",
	"redis.call('SET', KEYS[5], ARGV[4], 'PX', ARGV[13])",
	"redis.call('SADD', KEYS[6], ARGV[4])",
	"redis.call('PEXPIRE', KEYS[6], ARGV[13])",
	"redis.call('SADD', KEYS[7], ARGV[8])",
	"redis.call('PEXPIRE', KEYS[7], ARGV[13])",
	"return {'NEW', ARGV[4]}",
))

var clientSyncUnlockScript = redis.NewScript(lua(
	"if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end",
	"return 0",
))

// 终止会话：删 active/session/token/cooldown。
// P1-2：正常完成/abandoned 替换后不再写 5 分钟冷却，保证首次全量完成后可立刻开始下一次增量同步。
var clientSyncTerminateScript = redis.NewScript(lua(
	"if redis.call('GET', KEYS[1]) == ARGV[1] then redis.call('DEL', KEYS[1]) end",
	"redis.call('DEL', KEYS[2], KEYS[3], KEYS[4])",
	"return 1",
))

var clientSyncStoreSessionScript = redis.NewScript(lua(
	"for i = 4, #ARGV, 2 do redis.call('HSET', KEYS[1], ARGV[i], ARGV[i + 1]) end",
	"redis.call('PEXPIRE', KEYS[1], ARGV[1])",
	"redis.call('PEXPIRE', KEYS[2], ARGV[1])",
	"if ARGV[2] == '1' then",
	"  if redis.call('GET', KEYS[3]) == ARGV[3] then redis.call('DEL', KEYS[3]) end",
	"else",
	"  if redis.call('GET', KEYS[3]) == ARGV[3] then redis.call('PEXPIRE', KEYS[3], ARGV[1]) end",
	"end",
	"redis.call('PEXPIRE', KEYS[4], ARGV[1])",
	"return 1",
))

// ClientSyncService 实现插件同步的 3 个无 Cookie 接口。
type ClientSyncService struct {
	db        *gorm.DB
	rdb       *redis.Client
	validator pluginTokenValidator
	importer  clientSyncImporter
	auditDal  *dal.ClientSyncDal
	now       func() time.Time
	sleep     func(time.Duration)
}

// NewClientSyncService 构造插件同步服务。
func NewClientSyncService(db *gorm.DB, rdb *redis.Client, validator pluginTokenValidator, importer clientSyncImporter) *ClientSyncService {
	return &ClientSyncService{
		db:        db,
		rdb:       rdb,
		validator: validator,
		importer:  importer,
		auditDal:  dal.NewClientSyncDal(db),
		now:       func() time.Time { return time.Now().UTC() },
		sleep:     time.Sleep,
	}
}

// ClientSyncStartRequest 是 POST /v1/core/spider/luogu-sync/start 的入参。
type ClientSyncStartRequest struct {
	ClientKind    string `json:"clientKind"`
	ClientVersion string `json:"clientVersion"`
	RequestID     string `json:"requestId"`
	Platform      string `json:"platform"`
	OJUID         string `json:"ojUid"`
}

// ClientSyncStartReply 是 start 出参（字段与 goalgo proto JSON 一致）。
type ClientSyncStartReply struct {
	SessionID       string `json:"sessionId"`
	SessionToken    string `json:"sessionToken"`
	Resumed         bool   `json:"resumed"`
	NextPage        int32  `json:"nextPage"`
	PageDelayMS     int32  `json:"pageDelayMs"`
	ExpiresAt       int64  `json:"expiresAt"`
	NextAvailableAt int64  `json:"nextAvailableAt"`
	Platform        string `json:"platform"`
	OJUID           string `json:"ojUid"`
	TotalPages      int32  `json:"totalPages"`
}

// ClientSyncStatusReply 是 GET /v1/core/spider/luogu-sync/status 出参。
type ClientSyncStatusReply struct {
	SessionID        string `json:"sessionId"`
	NextPage         int32  `json:"nextPage"`
	Inserted         int64  `json:"inserted"`
	ProcessedPages   int32  `json:"processedPages"`
	TotalPages       int32  `json:"totalPages"`
	ExpiresAt        int64  `json:"expiresAt"`
	NextAvailableAt  int64  `json:"nextAvailableAt"`
	Connected        bool   `json:"connected"`
	Done             bool   `json:"done"`
	CompletionReason string `json:"completionReason"`
	Platform         string `json:"platform"`
	OJUID            string `json:"ojUid"`
}

// ClientSyncProblem 是提交记录里的题目信息。
type ClientSyncProblem struct {
	PID        string `json:"pid"`
	Title      string `json:"title"`
	Difficulty int32  `json:"difficulty"`
}

// ClientSyncRecord 是一条浏览器抓取的提交记录（洛谷用 status/language，
// QOJ 用 verdict/languageName/submitTimeText）。
type ClientSyncRecord struct {
	SubmitID       string             `json:"submitId"`
	SubmitTime     int64              `json:"submitTime"`
	Status         int32              `json:"status"`
	Language       int32              `json:"language"`
	Problem        *ClientSyncProblem `json:"problem"`
	Verdict        string             `json:"verdict"`
	LanguageName   string             `json:"languageName"`
	SubmitTimeText string             `json:"submitTimeText"`
}

// ClientSyncPageRequest 是 POST /v1/core/spider/luogu-sync/page 的入参。
type ClientSyncPageRequest struct {
	OJUID       string             `json:"ojUid"`
	Page        int32              `json:"page"`
	RemoteCount int32              `json:"remoteCount"`
	PerPage     int32              `json:"perPage"`
	Records     []ClientSyncRecord `json:"records"`
	Platform    string             `json:"platform"`
	HasNext     bool               `json:"hasNext"`
}

// ClientSyncPageReply 是 page 出参。
type ClientSyncPageReply struct {
	Connected        bool   `json:"connected"`
	Done             bool   `json:"done"`
	CompletionReason string `json:"completionReason"`
	NextPage         int32  `json:"nextPage"`
	Restart          int32  `json:"restart"`
	PageInserted     int64  `json:"pageInserted"`
	Inserted         int64  `json:"inserted"`
	ProcessedPages   int32  `json:"processedPages"`
	TotalPages       int32  `json:"totalPages"`
	NextAvailableAt  int64  `json:"nextAvailableAt"`
	Platform         string `json:"platform"`
	OJUID            string `json:"ojUid"`
}

// syncError 构造统一业务错误；HTTP 状态与错误码按 v5 §6.2 / §6.3 口径。
func syncError(status int, reason, message string) error {
	return kerrors.New(status, reason, message)
}

// Start 校验 token 并创建/恢复同步会话（调用方从 Header 取 token）。
func (s *ClientSyncService) Start(ctx context.Context, pluginToken string, req *ClientSyncStartRequest) (*ClientSyncStartReply, error) {
	if s == nil || s.rdb == nil || s.db == nil || s.validator == nil {
		return nil, syncError(http.StatusServiceUnavailable, "SYNC_UNAVAILABLE", "同步服务暂不可用")
	}
	pluginToken = strings.TrimSpace(pluginToken)
	if pluginToken == "" {
		return nil, syncError(http.StatusUnauthorized, "CONNECT_REQUIRED", "请先完成插件授权")
	}
	identity, err := s.validator.ValidatePluginToken(ctx, pluginToken, ClientSyncScope)
	if err != nil {
		return nil, mapPluginTokenError(err)
	}
	if err := validateStartRequest(req, identity); err != nil {
		return nil, err
	}
	platformName, ojUID, err := s.resolveSyncBinding(ctx, identity, req)
	if err != nil {
		return nil, err
	}
	binding, err := s.ensureSyncBinding(ctx, identity.UserID, platformName, ojUID)
	if err != nil {
		return nil, err
	}
	generation := int64(binding.BindingVersion)
	// v1 断点从同步状态机 spider_sync_statuses.head_submit_id 读取（绑定表不再存断点）。
	oldCheckpoint := ""
	var syncStatus model.SpiderSyncStatus
	if statusErr := s.db.WithContext(ctx).
		Select("head_submit_id").
		Where("user_id = ? AND platform = ?", identity.UserID, platformName).
		First(&syncStatus).Error; statusErr == nil {
		oldCheckpoint = strings.TrimSpace(syncStatus.HeadSubmitID)
	} else if !errors.Is(statusErr, gorm.ErrRecordNotFound) {
		log.Errorf("client sync start: 读取断点失败 userID=%d platform=%s err=%v", identity.UserID, platformName, statusErr)
	}

	now := s.now()
	expiresAt := now.Add(clientSyncSessionTTL)
	// P1-2：创建会话不写冷却；nextAvailableAt 仅作响应字段，表示当前即可开始。
	nextAvailableAt := time.Unix(nextAvailableAtForStart(now), 0)
	sessionID, err := secureSyncRandom(16)
	if err != nil {
		return nil, syncError(http.StatusInternalServerError, "SYNC_UNAVAILABLE", "同步服务暂不可用")
	}
	requestID := strings.TrimSpace(req.RequestID)
	requestIDHash := hashSyncString(requestID)
	sessionToken := deriveSyncSessionToken(pluginToken, identity.AuthorizationID, requestID, sessionID)
	tokenHash := hashSyncString(sessionToken)
	subject := syncSubject(platformName, ojUID)
	keys := []string{
		clientSyncActiveKey(identity.UserID, subject),
		clientSyncCooldownKey(identity.UserID, subject),
		clientSyncSessionKey(sessionID),
		clientSyncTokenKey(tokenHash),
		clientSyncIssuanceKey(identity.AuthorizationID, requestIDHash),
		clientSyncUserSessionsKey(identity.UserID),
		clientSyncUserUIDsKey(identity.UserID),
	}
	result, err := clientSyncStartScript.Run(ctx, s.rdb, keys,
		"luogu:sync:session:", nextAvailableAt.Unix(), clientSyncCooldown.Milliseconds(), sessionID, tokenHash,
		identity.AuthorizationID, identity.UserID, ojUID, identity.ClientKind, generation,
		oldCheckpoint, expiresAt.Unix(), clientSyncSessionTTL.Milliseconds(), requestIDHash, platformName,
		now.UnixMilli(), clientSyncAbandonedGrace.Milliseconds(), identity.ClientVersion,
	).Slice()
	if err != nil || len(result) != 2 {
		log.Errorf("client sync start: lua 失败 userID=%d err=%v", identity.UserID, err)
		return nil, syncError(http.StatusServiceUnavailable, "SYNC_UNAVAILABLE", "同步服务暂不可用")
	}
	mode := fmt.Sprint(result[0])
	switch mode {
	case "COOLDOWN":
		until, _ := strconv.ParseInt(fmt.Sprint(result[1]), 10, 64)
		return nil, syncError(http.StatusTooManyRequests, "SYNC_COOLDOWN", fmt.Sprintf("同步过于频繁，请在 %s 后重试", time.Unix(until, 0).Format("15:04")))
	case "BUSY":
		return nil, syncError(http.StatusConflict, "SYNC_IN_PROGRESS", "已有进行中的同步会话")
	case "REPLAY":
		sessionID = fmt.Sprint(result[1])
		state, loadErr := s.loadSession(ctx, sessionID)
		if loadErr != nil {
			return nil, loadErr
		}
		if state.UserID != identity.UserID || state.OJUID != ojUID || state.Platform != platformName ||
			state.AuthorizationID != identity.AuthorizationID || state.RequestIDHash != requestIDHash {
			s.terminateSession(ctx, state)
			return nil, syncError(http.StatusUnauthorized, "SESSION_EXPIRED", "同步会话已失效")
		}
		if state.TokenHash != tokenHash || state.Generation != generation {
			return nil, syncError(http.StatusUnauthorized, "SESSION_EXPIRED", "同步会话已失效")
		}
		s.recordAuditStart(ctx, state, identity)
		return syncStartReply(state, sessionToken, true), nil
	}
	state, err := s.loadSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	s.recordAuditStart(ctx, state, identity)
	return syncStartReply(state, sessionToken, false), nil
}

func syncStartReply(state *clientSyncSession, token string, resumed bool) *ClientSyncStartReply {
	return &ClientSyncStartReply{
		SessionID: state.ID, SessionToken: token, Resumed: resumed,
		NextPage: state.ExpectedPage, PageDelayMS: int32(clientSyncPageDelay / time.Millisecond),
		ExpiresAt: state.ExpiresAt, NextAvailableAt: state.NextAvailableAt,
		Platform: state.Platform, OJUID: state.OJUID,
		TotalPages: totalSyncPages(state.RemoteCount, state.PerPage),
	}
}

// mapPluginTokenError 把 contracts 层 token 错误映射成业务错误码（fail-closed）。
func mapPluginTokenError(err error) error {
	switch {
	case errors.Is(err, contracts.ErrPluginTokenScope):
		return syncError(http.StatusForbidden, "INVALID_SCOPE", "设备授权范围无效")
	case errors.Is(err, contracts.ErrPluginTokenRevoked):
		return syncError(http.StatusUnauthorized, "TOKEN_REVOKED", "设备授权已撤销，请重新授权")
	case errors.Is(err, contracts.ErrPluginTokenExpired):
		return syncError(http.StatusUnauthorized, "TOKEN_EXPIRED", "设备授权已过期，请重新授权")
	case errors.Is(err, contracts.ErrPluginTokenRiskReaccept):
		return syncError(http.StatusForbidden, "RISK_VERSION_MISMATCH", "风险协议已更新，请重新授权")
	case errors.Is(err, contracts.ErrPluginTokenInvalid):
		return syncError(http.StatusUnauthorized, "CONNECT_REQUIRED", "设备授权无效，请重新授权")
	default:
		return syncError(http.StatusServiceUnavailable, "SYNC_UNAVAILABLE", "设备授权校验暂不可用")
	}
}

// Status 查询会话进度：running 会话续期 30 分钟；done/terminated 会话允许只读（P1-4 幂等恢复）。
func (s *ClientSyncService) Status(ctx context.Context, sessionToken string) (*ClientSyncStatusReply, error) {
	state, revoked, err := s.authorizeSession(ctx, sessionToken)
	if err != nil {
		return nil, err
	}
	if revoked && !state.Done {
		// P1-1：授权已撤销但 Revoke 的主动清理未命中（例如跨实例/旧数据）时，这里补终止并返回 terminated。
		s.markSessionTerminated(ctx, state, "authorization_revoked")
	}
	reply := buildSyncStatusReply(state)
	if state.Status == "terminated" {
		s.terminateAudit(ctx, state, "terminated", "authorization_revoked", "SESSION_TERMINATED", "设备授权已撤销")
		return reply, nil
	}
	if state.Done {
		// P1-4：已完成会话允许通过 Status 幂等读取 done/最终 completionReason，最终页响应丢失时可恢复。
		s.terminateAudit(ctx, state, "success", reply.CompletionReason, "", "")
		return reply, nil
	}
	if err := s.refreshSessionTTL(ctx, state); err != nil {
		return nil, err
	}
	s.updateAuditProgress(ctx, state)
	return reply, nil
}

// Page 接收一页提交记录：幂等回执 + 顺序/重复页校验 + 写库 + 断点/完成判定。
func (s *ClientSyncService) Page(ctx context.Context, sessionToken string, req *ClientSyncPageRequest) (*ClientSyncPageReply, error) {
	state, revoked, err := s.authorizeSession(ctx, sessionToken)
	if err != nil {
		return nil, err
	}
	lockKey := clientSyncLockKey(state.ID)
	locked, err := s.rdb.SetNX(ctx, lockKey, sessionToken, clientSyncLockTTL).Result()
	if err != nil {
		return nil, syncError(http.StatusServiceUnavailable, "SYNC_UNAVAILABLE", "同步服务暂不可用")
	}
	if !locked {
		return nil, syncError(http.StatusConflict, "SYNC_IN_PROGRESS", "同步页正在处理")
	}
	defer func() {
		_ = clientSyncUnlockScript.Run(context.Background(), s.rdb, []string{lockKey}, sessionToken).Err()
	}()
	// 拿到锁后重读会话，避免并发 handler 使用过期状态。
	state, err = s.loadSession(ctx, state.ID)
	if err != nil {
		return nil, err
	}
	if reason := syncSessionRejectReason(state, revoked); reason != nil {
		return nil, reason
	}
	if err := s.validatePageRequest(state, req, s.now()); err != nil {
		return nil, err
	}
	digest := digestSyncPage(req)
	// 同页重放：响应完全一致时直接回放，不重复写库（幂等）。
	if req.Page == state.LastPage && digest == state.LastPageDigest && state.LastResponse != "" {
		var previous ClientSyncPageReply
		if json.Unmarshal([]byte(state.LastResponse), &previous) == nil {
			return &previous, nil
		}
	}
	if req.Page != state.ExpectedPage && req.Page != state.LastPage {
		return nil, syncError(http.StatusBadRequest, "LUOGU_LAYOUT_CHANGED", "同步页顺序无效")
	}
	// 页数/条数保护：超出即终止本次会话，保留断点（不更新完成时间与 head 断点）。
	if state.ProcessedPages >= clientSyncMaxPages || state.Inserted >= clientSyncMaxInserted {
		s.terminateWithPageLimit(ctx, state)
		return pageLimitReply(state), nil
	}
	if restartNeeded(state, req, digest) {
		return s.restartScan(ctx, state, req)
	}
	if req.Page != state.ExpectedPage {
		return nil, syncError(http.StatusBadRequest, "LUOGU_LAYOUT_CHANGED", "同步页顺序无效")
	}
	// 节奏控制：服务端强制每页间隔 500ms（脚本侧另加随机抖动）。
	if state.LastProcessedMS > 0 {
		notBefore := time.UnixMilli(state.LastProcessedMS).Add(clientSyncPageDelay)
		if wait := notBefore.Sub(s.now()); wait > 0 {
			s.sleep(wait)
		}
	}

	logs, err := syncRecordsToSubmitLogs(state.UserID, state.Platform, req.Records)
	if err != nil {
		return nil, err
	}
	if state.RemoteCount < 0 {
		state.RemoteCount = req.RemoteCount
	}
	state.PerPage = req.PerPage
	firstSubmitID := state.FirstSubmitID
	if firstSubmitID == "" && req.Page == 1 && len(req.Records) > 0 {
		firstSubmitID = req.Records[0].SubmitID
	}
	completionReason := syncCompletionReason(state, req)
	meta := bizservice.ClientSyncPageImport{
		SessionID: state.ID, Restart: int(state.Restarts), Page: int(req.Page), Digest: digest,
		FirstSubmitID: firstSubmitID, RemoteCount: int(req.RemoteCount), PerPage: int(req.PerPage),
		OJUID: state.OJUID, CompletionReason: completionReason, ResponseJSON: "{}",
		CompletedAt: s.now(),
	}
	imported, importErr := s.importer.ImportClientSyncPage(ctx, state.UserID, state.Platform, state.Generation, logs, meta)
	if importErr != nil {
		if errors.Is(importErr, bizservice.ErrClientSyncRecordsChanged) {
			return s.restartScan(ctx, state, req)
		}
		if errors.Is(importErr, bizservice.ErrClientSyncBindingChanged) {
			s.terminateSession(ctx, state)
			s.terminateAudit(ctx, state, "terminated", "binding_changed", "SYNC_BINDING_CHANGED", "绑定已变更")
			return nil, syncError(http.StatusUnauthorized, "SYNC_BINDING_CHANGED", "绑定已变更，请重新授权")
		}
		s.terminateAudit(ctx, state, "failed", "error", "TOKEN_VALIDATE_FAILED", "同步写库失败")
		return nil, syncError(http.StatusInternalServerError, "SYNC_WRITE_FAILED", "同步数据写入失败，请稍后重试")
	}
	state.FirstSubmitID = firstSubmitID
	state.Inserted += imported.PageInserted
	state.ProcessedPages++
	state.ExpectedPage++
	state.LastProcessedMS = s.now().UnixMilli()
	done := completionReason != ""
	reply := &ClientSyncPageReply{
		Connected: imported.DigestMatched, Done: done, CompletionReason: completionReason,
		NextPage: state.ExpectedPage, Restart: state.Restarts, PageInserted: imported.PageInserted,
		Inserted: state.Inserted, ProcessedPages: state.ProcessedPages,
		TotalPages: totalSyncPages(req.RemoteCount, req.PerPage), NextAvailableAt: state.NextAvailableAt,
		Platform: state.Platform, OJUID: state.OJUID,
	}
	if done {
		state.Done = true
		if state.Inserted > 0 {
			recordPluginSyncOperation(ctx, s.db, state)
		}
		s.terminateAudit(ctx, state, "success", completionReason, "", "")
	}
	encoded, _ := json.Marshal(reply)
	state.LastPage, state.LastPageDigest, state.LastResponse = req.Page, digest, string(encoded)
	if err := s.storeSession(ctx, state, clientSyncSessionTTL); err != nil {
		log.Errorf("client sync page: 保存会话失败 session=%s err=%v", state.ID, err)
		return nil, syncError(http.StatusServiceUnavailable, "SYNC_UNAVAILABLE", "同步服务暂不可用")
	}
	s.updateAuditProgress(ctx, state)
	return reply, nil
}

func pageLimitReply(state *clientSyncSession) *ClientSyncPageReply {
	return &ClientSyncPageReply{
		Connected: false, Done: true, CompletionReason: bizservice.ClientSyncCompletionPageLimit,
		NextPage: state.ExpectedPage, Restart: state.Restarts, Inserted: state.Inserted,
		ProcessedPages: state.ProcessedPages, TotalPages: totalSyncPages(state.RemoteCount, state.PerPage),
		NextAvailableAt: state.NextAvailableAt, Platform: state.Platform, OJUID: state.OJUID,
	}
}

// ------------------------------------------------------------ 绑定与协议辅助

// normalizeSyncPlatform 归一化平台名：QOJ 之外一律按洛谷处理（与 goalgo 一致）。
func normalizeSyncPlatform(value string) string {
	if strings.EqualFold(strings.TrimSpace(value), spiderpkg.QOJ) {
		return spiderpkg.QOJ
	}
	return spiderpkg.LuoGu
}

// syncSubject 是 Redis active/cooldown 键的账号主体（洛谷沿用 UID，QOJ 加前缀隔离）。
// nextAvailableAtForStart 返回 start 响应里的 nextAvailableAt：P1-2 起创建会话不写冷却，
// 首次全量完成后可立刻开始下一次增量同步。
func nextAvailableAtForStart(now time.Time) int64 { return now.Unix() }

func syncSubject(platformName, ojUID string) string {
	if normalizeSyncPlatform(platformName) == spiderpkg.QOJ {
		return spiderpkg.QOJ + ":" + ojUID
	}
	return ojUID
}

// resolveSyncBinding 决定本次同步平台与 OJ UID：请求优先，回退设备授权时绑定的那个账号。
func (s *ClientSyncService) resolveSyncBinding(ctx context.Context, identity *contracts.PluginTokenInfo, req *ClientSyncStartRequest) (string, string, error) {
	platformName := normalizeSyncPlatform(identity.Platform)
	if req != nil && strings.TrimSpace(req.Platform) != "" {
		requested := strings.TrimSpace(req.Platform)
		if !strings.EqualFold(requested, spiderpkg.LuoGu) && !strings.EqualFold(requested, spiderpkg.QOJ) {
			return "", "", syncError(http.StatusBadRequest, "INVALID_PLATFORM", "平台无效")
		}
		platformName = normalizeSyncPlatform(requested)
	}
	requestedUID := ""
	if req != nil {
		requestedUID = strings.TrimSpace(req.OJUID)
	}
	identityUID := strings.TrimSpace(identity.OjUID)
	if platformName == spiderpkg.QOJ {
		if clientSyncQOJUsernamePattern.MatchString(requestedUID) {
			return platformName, requestedUID, nil
		}
		if clientSyncQOJUsernamePattern.MatchString(identityUID) {
			return platformName, identityUID, nil
		}
		return "", "", syncError(http.StatusBadRequest, "INVALID_OJ_UID", "QOJ 用户名无效")
	}
	if clientSyncLuoguUIDPattern.MatchString(requestedUID) && (identityUID == "" || requestedUID == identityUID) {
		return platformName, requestedUID, nil
	}
	if clientSyncLuoguUIDPattern.MatchString(identityUID) {
		return platformName, identityUID, nil
	}
	return "", "", syncError(http.StatusBadRequest, "INVALID_OJ_UID", "洛谷 UID 无效")
}

// coreDataRoleTeacher 与 app/common/permission.RoleTeacher 保持一致；core_data 不 import user 模块，
// 这里只用于「教师不允许自动建 OJ 绑定」的兜底判定（spec §3.2 第三落点）。
const coreDataRoleTeacher = 3

// ensureSyncBinding 校验/建立 OJ 绑定；QOJ 首次同步允许自动建绑定，但必须账号一致。
func (s *ClientSyncService) ensureSyncBinding(ctx context.Context, userID int64, platformName, ojUID string) (*model.Platform, error) {
	// 首次同步自动建绑定前必须确认不是教师账号（教师无 OJ，禁止同步）。
	var userRoles []int
	if err := s.db.WithContext(ctx).Table("users").Where("id = ? AND deleted_at IS NULL", userID).Pluck("role_id", &userRoles).Error; err != nil {
		return nil, syncError(http.StatusInternalServerError, "SYNC_UNAVAILABLE", "同步服务暂不可用")
	}
	if len(userRoles) == 0 {
		return nil, syncError(http.StatusUnauthorized, "USER_NOT_FOUND", "账号不存在或已注销")
	}
	if userRoles[0] == coreDataRoleTeacher {
		return nil, syncError(http.StatusForbidden, "TEACHER_NOT_ALLOWED", "教师账号不支持绑定或同步 OJ")
	}
	var binding model.Platform
	err := s.db.WithContext(ctx).
		Where("user_id = ? AND platform = ?", userID, platformName).
		First(&binding).Error
	switch {
	case err == nil:
		if normalizeSyncPlatform(platformName) == spiderpkg.QOJ {
			if !strings.EqualFold(strings.TrimSpace(binding.Username), ojUID) {
				return nil, syncError(http.StatusConflict, "QOJ_ACCOUNT_MISMATCH", "当前 QOJ 账号与站内绑定不一致")
			}
		} else if strings.TrimSpace(binding.Username) != ojUID {
			return nil, syncError(http.StatusConflict, "LUOGU_UID_MISMATCH", "当前洛谷账号与站内绑定不一致")
		}
		// 兜底保证同步状态机行存在（v1 绑定时创建；插件平台恒为 mode=plugin/idle/无待补全量）。
		s.ensurePluginSyncStatus(ctx, userID, platformName)
		return &binding, nil
	case errors.Is(err, gorm.ErrRecordNotFound):
		if normalizeSyncPlatform(platformName) != spiderpkg.QOJ {
			return nil, syncError(http.StatusBadRequest, "CONNECT_REQUIRED", "请先在资料页绑定洛谷账号")
		}
		binding = model.Platform{UserID: userID, Platform: platformName, Username: ojUID, BindingVersion: 1}
		if createErr := s.db.WithContext(ctx).Create(&binding).Error; createErr != nil {
			return nil, syncError(http.StatusInternalServerError, "SYNC_UNAVAILABLE", "创建 QOJ 绑定失败")
		}
		s.ensurePluginSyncStatus(ctx, userID, platformName)
		return &binding, nil
	default:
		return nil, syncError(http.StatusInternalServerError, "SYNC_UNAVAILABLE", "同步服务暂不可用")
	}
}

// ensurePluginSyncStatus 保证插件平台（洛谷/QOJ）的同步状态机行存在：
// mode=plugin、idle、无待补全量、无断点；已存在时绝不覆盖进度（ON CONFLICT DO NOTHING）。
func (s *ClientSyncService) ensurePluginSyncStatus(ctx context.Context, userID int64, platformName string) {
	if err := s.db.WithContext(ctx).Exec(
		`INSERT INTO spider_sync_statuses
		   (user_id, platform, mode, status, pending_full_sync, head_submit_id, last_fetched_count, consecutive_failure, updated_at)
		 VALUES (?, ?, 'plugin', 'idle', FALSE, '', 0, 0, NOW())
		 ON CONFLICT (user_id, platform) DO NOTHING`,
		userID, platformName,
	).Error; err != nil {
		// 兜底失败只记日志：绑定本身已成功，下一次状态写入/插件同步会补齐。
		log.Errorf("ClientSync: ensure plugin sync status user=%d platform=%s failed: %v", userID, platformName, err)
	}
}

func secureSyncRandom(size int) (string, error) {
	secret := make([]byte, size)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(secret), nil
}

// hashSyncString 返回 hex(sha256(value))，用于会话 token / request_id 的 Redis 键。
func hashSyncString(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// deriveSyncSessionToken 由 device_token + 授权 + request_id + session_id 派生会话 token，
// 同一 request_id 重放会得到同一 token（幂等重放需要）。
func deriveSyncSessionToken(deviceToken string, authorizationID int64, requestID, sessionID string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%s|%s", deviceToken, authorizationID, requestID, sessionID)))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// totalSyncPages 洛谷用 remote_count/per_page 计算总页数；未知返回 0。
func totalSyncPages(remoteCount, perPage int32) int32 {
	if remoteCount <= 0 || perPage <= 0 {
		return 0
	}
	total := remoteCount / perPage
	if remoteCount%perPage != 0 {
		total++
	}
	return total
}

// digestSyncPage 对上传页内容做稳定摘要（同页重放 / digest 不一致触发 restart）。
func digestSyncPage(req *ClientSyncPageRequest) string {
	encoded, err := json.Marshal(req)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// syncCompletionReason 判定完成原因：断点命中 → checkpoint；洛谷最后一页 / QOJ 无下一页 → remote_end。
func syncCompletionReason(state *clientSyncSession, req *ClientSyncPageRequest) string {
	if state == nil || req == nil {
		return ""
	}
	if state.OldCheckpoint != "" {
		for i := range req.Records {
			if req.Records[i].SubmitID == state.OldCheckpoint {
				return bizservice.ClientSyncCompletionCheckpoint
			}
		}
	}
	if normalizeSyncPlatform(state.Platform) == spiderpkg.QOJ {
		if !req.HasNext {
			return bizservice.ClientSyncCompletionRemoteEnd
		}
		return ""
	}
	// P1-3：空历史账号（洛谷 remote_count=0）第 1 页（0 条记录）即视为完成，不能落进 LAYOUT_CHANGED。
	if req.RemoteCount == 0 && req.Page == 1 {
		return bizservice.ClientSyncCompletionRemoteEnd
	}
	if totalSyncPages(req.RemoteCount, req.PerPage) > 0 && req.Page >= totalSyncPages(req.RemoteCount, req.PerPage) {
		return bizservice.ClientSyncCompletionRemoteEnd
	}
	return ""
}

// restartNeeded 判定是否需要从第 1 页重扫：远端总数/页大小漂移，或同页内容变化。
func restartNeeded(state *clientSyncSession, req *ClientSyncPageRequest, digest string) bool {
	if state == nil || req == nil {
		return false
	}
	// QOJ 不公开稳定总数，完成靠 has_next，页大小变化不应触发 restart。
	if normalizeSyncPlatform(state.Platform) == spiderpkg.QOJ {
		return req.Page == state.LastPage && state.LastPage > 0 && digest != state.LastPageDigest
	}
	if state.RemoteCount >= 0 && state.RemoteCount != req.RemoteCount {
		return true
	}
	if state.PerPage > 0 && state.PerPage != req.PerPage {
		return true
	}
	return req.Page == state.LastPage && state.LastPage > 0 && digest != state.LastPageDigest
}

// recordPluginSyncOperation 写一条摘要操作日志（禁止 token / Cookie / HTML）。
func recordPluginSyncOperation(ctx context.Context, db *gorm.DB, state *clientSyncSession) {
	detail := pluginSyncOperationDetail(state.AuthorizationID, state.Platform, state.OJUID, state.ID, state.Inserted, int64(state.RemoteCount))
	encoded, err := json.Marshal(detail)
	if err != nil {
		encoded = []byte("{}")
	}
	entry := model.OperationLog{
		Service:    model.OperationLogServiceCoreData,
		Action:     "plugin_sync",
		TargetType: "user",
		TargetID:   state.UserID,
		Detail:     string(encoded),
	}
	if err := db.WithContext(ctx).Create(&entry).Error; err != nil {
		log.Errorf("client sync: 写操作日志失败 userID=%d session=%s err=%v", state.UserID, state.ID, err)
	}
}

// pluginSyncOperationDetail 只允许白名单字段进入审计摘要（单测会断言不存在敏感键）。
func pluginSyncOperationDetail(authorizationID int64, platform, ojUID, sessionID string, inserted, remoteCount int64) map[string]any {
	return map[string]any{
		"authorizationId": authorizationID,
		"platform":        platform,
		"ojUid":           ojUID,
		"sessionId":       sessionID,
		"inserted":        inserted,
		"remoteCount":     remoteCount,
	}
}

// ---------------------------------------------------------------- 审计

func (s *ClientSyncService) recordAuditStart(ctx context.Context, state *clientSyncSession, identity *contracts.PluginTokenInfo) {
	if state == nil {
		return
	}
	now := s.now()
	audit := model.ClientSyncAudit{
		SessionID: state.ID, AuthorizationID: state.AuthorizationID, UserID: state.UserID,
		Platform: state.Platform, OjUID: state.OJUID, ClientKind: state.ClientKind,
		ClientVersion: state.ClientVersion, Status: "running",
		StartedAt: now, UpdatedAt: now, RetentionUntil: now.Add(clientSyncRetention),
	}
	if err := s.auditDal.StartAudit(ctx, audit); err != nil {
		log.Errorf("client sync: 写审计 start 失败 session=%s err=%v", state.ID, err)
	}
}

func (s *ClientSyncService) updateAuditProgress(ctx context.Context, state *clientSyncSession) {
	if state == nil {
		return
	}
	if err := s.auditDal.UpdateProgress(ctx, state.ID, int(state.ProcessedPages), int(state.RemoteCount), state.Inserted, int(state.Restarts), s.now()); err != nil {
		log.Warnf("client sync: 更新审计进度失败 session=%s err=%v", state.ID, err)
	}
}

func (s *ClientSyncService) terminateAudit(ctx context.Context, state *clientSyncSession, status, reason, errorCode, errorMessage string) {
	if state == nil {
		return
	}
	if err := s.auditDal.TerminateAudit(ctx, state.ID, status, reason, errorCode, errorMessage, s.now()); err != nil {
		log.Warnf("client sync: 更新审计终态失败 session=%s err=%v", state.ID, err)
	}
}

// ------------------------------------------------------------ Redis 会话

// loadSession 读取 Redis 会话 hash；不存在返回 SESSION_EXPIRED。
func (s *ClientSyncService) loadSession(ctx context.Context, id string) (*clientSyncSession, error) {
	if strings.TrimSpace(id) == "" {
		return nil, syncError(http.StatusUnauthorized, "SESSION_EXPIRED", "同步会话已失效")
	}
	fields, err := s.rdb.HGetAll(ctx, clientSyncSessionKey(id)).Result()
	if err != nil {
		return nil, syncError(http.StatusServiceUnavailable, "SYNC_UNAVAILABLE", "同步服务暂不可用")
	}
	if len(fields) == 0 {
		return nil, syncError(http.StatusUnauthorized, "SESSION_EXPIRED", "同步会话已失效")
	}
	return decodeSyncSession(fields), nil
}

// decodeSyncSession 把 Redis hash 还原成会话快照（纯函数，便于单测）。
func decodeSyncSession(fields map[string]string) *clientSyncSession {
	return &clientSyncSession{
		ID:              fields["id"],
		TokenHash:       fields["token_hash"],
		AuthorizationID: parseInt64(fields["authorization_id"]),
		UserID:          parseInt64(fields["user_id"]),
		OJUID:           fields["oj_uid"],
		Platform:        fields["platform"],
		ClientKind:      fields["client_kind"],
		ClientVersion:   fields["client_version"],
		Status:          fields["status"],
		RequestIDHash:   fields["request_id_hash"],
		Generation:      parseInt64(fields["generation"]),
		ExpectedPage:    int32(parseInt64(fields["expected_page"])),
		FirstSubmitID:   fields["first_submit_id"],
		RemoteCount:     int32(parseInt64(fields["remote_count"])),
		PerPage:         int32(parseInt64(fields["per_page"])),
		OldCheckpoint:   fields["old_checkpoint"],
		Inserted:        parseInt64(fields["inserted"]),
		ProcessedPages:  int32(parseInt64(fields["processed_pages"])),
		Restarts:        int32(parseInt64(fields["restarts"])),
		LastPage:        int32(parseInt64(fields["last_page"])),
		LastPageDigest:  fields["last_page_digest"],
		LastResponse:    fields["last_response"],
		LastProcessedMS: parseInt64(fields["last_processed_ms"]),
		StartedMS:       parseInt64(fields["started_ms"]),
		ExpiresAt:       parseInt64(fields["expires_at"]),
		NextAvailableAt: parseInt64(fields["next_available_at"]),
		Done:            fields["done"] == "1",
	}
}

// storeSession 写回会话 hash 并续期 TTL；done=true 时释放 active 键。
func (s *ClientSyncService) storeSession(ctx context.Context, state *clientSyncSession, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = clientSyncSessionTTL
	}
	doneFlag := "0"
	if state.Done {
		doneFlag = "1"
	}
	status := strings.TrimSpace(state.Status)
	if status == "" {
		status = "running"
	}
	args := []any{
		ttl.Milliseconds(), doneFlag, state.ID,
		"id", state.ID,
		"token_hash", state.TokenHash,
		"authorization_id", state.AuthorizationID,
		"user_id", state.UserID,
		"oj_uid", state.OJUID,
		"client_kind", state.ClientKind,
		"client_version", state.ClientVersion,
		"status", status,
		"platform", state.Platform,
		"request_id_hash", state.RequestIDHash,
		"generation", state.Generation,
		"expected_page", state.ExpectedPage,
		"first_submit_id", state.FirstSubmitID,
		"remote_count", state.RemoteCount,
		"per_page", state.PerPage,
		"old_checkpoint", state.OldCheckpoint,
		"inserted", state.Inserted,
		"processed_pages", state.ProcessedPages,
		"restarts", state.Restarts,
		"last_page", state.LastPage,
		"last_page_digest", state.LastPageDigest,
		"last_response", state.LastResponse,
		"last_processed_ms", state.LastProcessedMS,
		"started_ms", state.StartedMS,
		"expires_at", state.ExpiresAt,
		"next_available_at", state.NextAvailableAt,
		"done", doneFlag,
	}
	keys := []string{
		clientSyncSessionKey(state.ID),
		clientSyncTokenKey(state.TokenHash),
		clientSyncActiveKey(state.UserID, syncSubject(state.Platform, state.OJUID)),
		clientSyncUserSessionsKey(state.UserID),
	}
	_, err := clientSyncStoreSessionScript.Run(ctx, s.rdb, keys, args...).Result()
	return err
}

// refreshSessionTTL 每次 status 续期 30 分钟（v5 §6.3）。
func (s *ClientSyncService) refreshSessionTTL(ctx context.Context, state *clientSyncSession) error {
	ttl := clientSyncSessionTTL.Milliseconds()
	keys := []string{
		clientSyncSessionKey(state.ID),
		clientSyncTokenKey(state.TokenHash),
		clientSyncActiveKey(state.UserID, syncSubject(state.Platform, state.OJUID)),
		clientSyncUserSessionsKey(state.UserID),
	}
	pipe := s.rdb.Pipeline()
	for _, key := range keys {
		pipe.PExpire(ctx, key, time.Duration(ttl)*time.Millisecond)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return syncError(http.StatusServiceUnavailable, "SYNC_UNAVAILABLE", "同步服务暂不可用")
	}
	state.ExpiresAt = s.now().Add(clientSyncSessionTTL).Unix()
	return nil
}

// authorizeSession 用 X-Jufe-Sync-Session 头解析会话，并校验 token 哈希 / TTL / 设备授权撤销。
// 返回 revoked=true 表示该会话对应的 plugin_authorization 已在 DB/Redis 标记撤销（fail-closed）。
func (s *ClientSyncService) authorizeSession(ctx context.Context, sessionToken string) (*clientSyncSession, bool, error) {
	sessionToken = strings.TrimSpace(sessionToken)
	if sessionToken == "" {
		return nil, false, syncError(http.StatusUnauthorized, "SESSION_EXPIRED", "同步会话已失效")
	}
	tokenHash := hashSyncString(sessionToken)
	sessionID, err := s.rdb.Get(ctx, clientSyncTokenKey(tokenHash)).Result()
	if err != nil || sessionID == "" {
		return nil, false, syncError(http.StatusUnauthorized, "SESSION_EXPIRED", "同步会话已失效")
	}
	state, err := s.loadSession(ctx, sessionID)
	if err != nil {
		return nil, false, err
	}
	if state == nil || state.TokenHash != tokenHash {
		return nil, false, syncError(http.StatusUnauthorized, "SESSION_EXPIRED", "同步会话已失效")
	}
	if state.ExpiresAt > 0 && s.now().Unix() > state.ExpiresAt {
		return nil, false, syncError(http.StatusUnauthorized, "SESSION_EXPIRED", "同步会话已失效")
	}
	revoked, err := s.authorizationRevoked(ctx, state.AuthorizationID)
	if err != nil {
		log.Errorf("client sync: 查询授权撤销标记失败 authorizationID=%d err=%v", state.AuthorizationID, err)
		return nil, false, syncError(http.StatusServiceUnavailable, "SYNC_UNAVAILABLE", "同步服务暂不可用")
	}
	return state, revoked, nil
}

// authorizationRevoked 查询 user 模块撤销授权时写的 Redis 标记（存在即视为已撤销）。
func (s *ClientSyncService) authorizationRevoked(ctx context.Context, authorizationID int64) (bool, error) {
	if authorizationID <= 0 {
		return false, nil
	}
	n, err := s.rdb.Exists(ctx, clientSyncAuthorizationRevokedKey(authorizationID)).Result()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// syncSessionRejectReason 是 Page 的纯函数拒绝判定（P1-1/P1-4）：
// 授权已撤销 / 会话已终止 → SESSION_TERMINATED；已完成 → SESSION_EXPIRED（Page 不允许再上传）。
func syncSessionRejectReason(state *clientSyncSession, revoked bool) error {
	if revoked || (state != nil && state.Status == "terminated") {
		return syncError(http.StatusUnauthorized, "SESSION_TERMINATED", "同步会话已终止（设备授权已撤销），请重新授权")
	}
	if state == nil {
		return syncError(http.StatusUnauthorized, "SESSION_EXPIRED", "同步会话已失效")
	}
	if state.Done {
		return syncError(http.StatusUnauthorized, "SESSION_EXPIRED", "同步会话已完成")
	}
	return nil
}

// buildSyncStatusReply 由会话快照构造 status 响应（含 done/terminated 的最终 completionReason，P1-4）。
func buildSyncStatusReply(state *clientSyncSession) *ClientSyncStatusReply {
	reply := &ClientSyncStatusReply{
		SessionID: state.ID, NextPage: state.ExpectedPage, Inserted: state.Inserted,
		ProcessedPages: state.ProcessedPages, TotalPages: totalSyncPages(state.RemoteCount, state.PerPage),
		ExpiresAt: state.ExpiresAt, NextAvailableAt: state.NextAvailableAt,
		Done: state.Done || state.Status == "terminated", Platform: state.Platform, OJUID: state.OJUID,
	}
	if state.LastResponse != "" {
		var previous ClientSyncPageReply
		if json.Unmarshal([]byte(state.LastResponse), &previous) == nil {
			reply.Connected, reply.CompletionReason = previous.Connected, previous.CompletionReason
		}
	}
	return reply
}

// terminateSession 终止会话：删 active/session/token/cooldown。
// P1-2：不写冷却——正常完成/失败终止后允许立即重新开始下一次同步（断点仍在 platforms 表）。
func (s *ClientSyncService) terminateSession(ctx context.Context, state *clientSyncSession) {
	if state == nil {
		return
	}
	keys := []string{
		clientSyncActiveKey(state.UserID, syncSubject(state.Platform, state.OJUID)),
		clientSyncSessionKey(state.ID),
		clientSyncTokenKey(state.TokenHash),
		clientSyncCooldownKey(state.UserID, syncSubject(state.Platform, state.OJUID)),
	}
	if _, err := clientSyncTerminateScript.Run(ctx, s.rdb, keys, state.ID).Result(); err != nil {
		log.Errorf("client sync: 终止会话失败 session=%s err=%v", state.ID, err)
	}
	_ = s.rdb.SRem(ctx, clientSyncUserSessionsKey(state.UserID), state.ID).Err()
}

// markSessionTerminated 把会话标记为 terminated（done=1）：保留 5 分钟供 Status 幂等读取，
// 同时清 active/cooldown，保证撤销授权后不再继续上传（P1-1）。
func (s *ClientSyncService) markSessionTerminated(ctx context.Context, state *clientSyncSession, completionReason string) {
	if state == nil {
		return
	}
	state.Done = true
	state.Status = "terminated"
	state.ExpiresAt = s.now().Add(clientSyncTerminatedTTL).Unix()
	reply := &ClientSyncPageReply{
		Connected: true, Done: true, CompletionReason: completionReason,
		NextPage: state.ExpectedPage, Restart: state.Restarts, Inserted: state.Inserted,
		ProcessedPages: state.ProcessedPages, TotalPages: totalSyncPages(state.RemoteCount, state.PerPage),
		NextAvailableAt: state.NextAvailableAt, Platform: state.Platform, OJUID: state.OJUID,
	}
	if encoded, err := json.Marshal(reply); err == nil {
		state.LastResponse = string(encoded)
	}
	if err := s.storeSession(ctx, state, clientSyncTerminatedTTL); err != nil {
		log.Errorf("client sync: 标记会话 terminated 失败 session=%s err=%v", state.ID, err)
	}
	_ = s.rdb.Del(ctx,
		clientSyncActiveKey(state.UserID, syncSubject(state.Platform, state.OJUID)),
		clientSyncCooldownKey(state.UserID, syncSubject(state.Platform, state.OJUID)),
	).Err()
}

// TerminateSessionsByAuthorization 终止某用户某平台在途同步会话（撤销插件授权时由 user 模块经 coreBridge 调用）。
// 只写会话终止标记与清 active/cooldown，不删除任何业务数据；无活跃会话时幂等返回 nil。
func (s *ClientSyncService) TerminateSessionsByAuthorization(ctx context.Context, userID int64, platform string) error {
	if s == nil || s.rdb == nil || userID <= 0 {
		return nil
	}
	sessions, err := s.rdb.SMembers(ctx, clientSyncUserSessionsKey(userID)).Result()
	if err != nil {
		return err
	}
	for _, id := range sessions {
		state, loadErr := s.loadSession(ctx, id)
		if loadErr != nil || state == nil {
			_ = s.rdb.SRem(ctx, clientSyncUserSessionsKey(userID), id).Err()
			continue
		}
		if platform != "" && normalizeSyncPlatform(platform) != normalizeSyncPlatform(state.Platform) {
			continue
		}
		s.markSessionTerminated(ctx, state, "authorization_revoked")
		s.terminateAudit(ctx, state, "terminated", "authorization_revoked", "SESSION_TERMINATED", "设备授权已撤销")
	}
	return nil
}

// restartScan 从第 1 页重扫（restart≤3）；超过上限终止会话并返回 SYNC_RESTART_EXCEEDED。
func (s *ClientSyncService) restartScan(ctx context.Context, state *clientSyncSession, req *ClientSyncPageRequest) (*ClientSyncPageReply, error) {
	if state.Restarts >= clientSyncMaxRestarts {
		s.terminateSession(ctx, state)
		s.terminateAudit(ctx, state, "terminated", "restart_exceeded", "SYNC_RESTART_EXCEEDED", "页面变化过于频繁")
		return nil, syncError(http.StatusConflict, "SYNC_RESTART_EXCEEDED", "页面变化过于频繁，请稍后重试")
	}
	state.Restarts++
	state.ExpectedPage = 1
	state.ProcessedPages = 0
	state.RemoteCount = -1
	state.PerPage = 0
	state.LastPage = 0
	state.LastPageDigest = ""
	state.LastResponse = ""
	state.LastProcessedMS = s.now().UnixMilli()
	if err := s.storeSession(ctx, state, clientSyncSessionTTL); err != nil {
		return nil, syncError(http.StatusServiceUnavailable, "SYNC_UNAVAILABLE", "同步服务暂不可用")
	}
	s.updateAuditProgress(ctx, state)
	return &ClientSyncPageReply{
		Connected: false, Done: false, Restart: state.Restarts, NextPage: 1,
		Inserted: state.Inserted, ProcessedPages: state.ProcessedPages, TotalPages: 0,
		NextAvailableAt: state.NextAvailableAt, Platform: state.Platform, OJUID: state.OJUID,
	}, nil
}

// terminateWithPageLimit 超过单会话页数/条数上限：终止会话、保留断点、写审计终态。
func (s *ClientSyncService) terminateWithPageLimit(ctx context.Context, state *clientSyncSession) {
	s.terminateSession(ctx, state)
	s.terminateAudit(ctx, state, "terminated", bizservice.ClientSyncCompletionPageLimit, "", "达到单会话页数/条数上限")
	state.Done = true
}

// PurgeClientSyncSessions 清理某用户（某平台）的 Redis 活跃会话、token、冷却键。
// 由换绑/解绑事务提交后 best-effort 调用；DB 数据已由 biz.PurgeClientSyncDataTx 清理。
func (s *ClientSyncService) PurgeClientSyncSessions(ctx context.Context, userID int64, platform string) {
	if s == nil || s.rdb == nil || userID <= 0 {
		return
	}
	sessions, err := s.rdb.SMembers(ctx, clientSyncUserSessionsKey(userID)).Result()
	if err != nil {
		log.Errorf("client sync purge: 读取会话集合失败 userID=%d err=%v", userID, err)
		return
	}
	for _, id := range sessions {
		state, loadErr := s.loadSession(ctx, id)
		if loadErr != nil || state == nil {
			_ = s.rdb.SRem(ctx, clientSyncUserSessionsKey(userID), id).Err()
			continue
		}
		if platform != "" && normalizeSyncPlatform(platform) != normalizeSyncPlatform(state.Platform) {
			continue
		}
		subject := syncSubject(state.Platform, state.OJUID)
		keys := []string{
			clientSyncSessionKey(id),
			clientSyncTokenKey(state.TokenHash),
			clientSyncActiveKey(state.UserID, subject),
			clientSyncCooldownKey(state.UserID, subject),
			clientSyncLockKey(id),
		}
		if err := s.rdb.Del(ctx, keys...).Err(); err != nil {
			log.Errorf("client sync purge: 删除会话键失败 userID=%d session=%s err=%v", userID, id, err)
		}
		_ = s.rdb.SRem(ctx, clientSyncUserSessionsKey(userID), id).Err()
	}
	if platform != "" {
		uids, uidErr := s.rdb.SMembers(ctx, clientSyncUserUIDsKey(userID)).Result()
		if uidErr == nil {
			for _, uid := range uids {
				_ = s.rdb.Del(ctx, clientSyncCooldownKey(userID, syncSubject(platform, uid)),
					clientSyncActiveKey(userID, syncSubject(platform, uid))).Err()
			}
		}
	}
}

// parseInt64 容忍空串/非法值，返回 0（会话字段由本服务写入，异常值按 0 处理）。
func parseInt64(value string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// ------------------------------------------------------ 页与大字段校验

func clientSyncBadRequest(platformName, message string) error {
	if normalizeSyncPlatform(platformName) == spiderpkg.QOJ {
		return syncError(http.StatusBadRequest, "QOJ_LAYOUT_CHANGED", message)
	}
	return syncError(http.StatusBadRequest, "LUOGU_LAYOUT_CHANGED", message)
}

// validatePageRequest 硬校验一页上传：协议字段 / 页大小 / 条数 / 记录字段。
// 洛谷：per_page≤20、records≤20、remote_count≤10,000,000，页内条数必须与远端总数一致；
// QOJ：per_page≤100、records≤100，has_next=true 时本页必须满页。
func (s *ClientSyncService) validatePageRequest(state *clientSyncSession, req *ClientSyncPageRequest, now time.Time) error {
	bad := func(message string) error { return clientSyncBadRequest(state.Platform, message) }
	if state == nil || req == nil {
		return bad("同步页内容无效")
	}
	if requested := strings.TrimSpace(req.Platform); requested != "" && normalizeSyncPlatform(requested) != normalizeSyncPlatform(state.Platform) {
		return syncError(http.StatusBadRequest, "CONNECT_REQUIRED", "客户端平台与会话不匹配")
	}
	uid := strings.TrimSpace(req.OJUID)
	if uid != "" && uid != state.OJUID {
		if normalizeSyncPlatform(state.Platform) == spiderpkg.QOJ {
			return syncError(http.StatusConflict, "QOJ_ACCOUNT_MISMATCH", "当前 QOJ 账号与同步会话不一致")
		}
		return syncError(http.StatusConflict, "LUOGU_UID_MISMATCH", "当前洛谷账号与绑定不一致")
	}
	if normalizeSyncPlatform(state.Platform) == spiderpkg.QOJ {
		return validateQOJPage(req, now, bad)
	}
	return validateLuoguPage(req, now, bad)
}

func validateLuoguPage(req *ClientSyncPageRequest, now time.Time, bad func(string) error) error {
	if req.Page <= 0 || req.RemoteCount < 0 || req.RemoteCount > clientSyncMaxRemote ||
		req.PerPage <= 0 || req.PerPage > clientSyncLuoguPerPage || len(req.Records) > clientSyncLuoguPerPage {
		return bad("同步页内容无效")
	}
	total := totalSyncPages(req.RemoteCount, req.PerPage)
	if req.RemoteCount == 0 {
		if req.Page != 1 || len(req.Records) != 0 {
			return bad("同步页内容无效")
		}
		return nil
	}
	if req.Page > total {
		return bad("同步页内容无效")
	}
	remaining := int(req.RemoteCount - (req.Page-1)*req.PerPage)
	expected := int(req.PerPage)
	if remaining < expected {
		expected = remaining
	}
	if expected <= 0 || len(req.Records) != expected {
		return bad("同步页内容无效")
	}
	seen := make(map[string]struct{}, len(req.Records))
	minTime := time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	maxTime := now.Add(5 * time.Minute).Unix()
	for i := range req.Records {
		record := req.Records[i]
		if !clientSyncSubmitIDPattern.MatchString(record.SubmitID) ||
			record.SubmitTime < minTime || record.SubmitTime > maxTime ||
			!validLuoguStatus(record.Status) || record.Language < 1 || record.Language > 34 ||
			record.Problem == nil || !clientSyncLuoguProblemID.MatchString(record.Problem.PID) ||
			len(record.Problem.Title) > 512 || record.Problem.Difficulty < 0 || record.Problem.Difficulty > 8 {
			return bad("同步页内容无效")
		}
		if _, ok := seen[record.SubmitID]; ok {
			return bad("同步页内容无效")
		}
		seen[record.SubmitID] = struct{}{}
	}
	return nil
}

func validateQOJPage(req *ClientSyncPageRequest, _ time.Time, bad func(string) error) error {
	if req.Page <= 0 || req.RemoteCount < 0 || req.RemoteCount > clientSyncMaxRemote ||
		req.PerPage <= 0 || req.PerPage > clientSyncQOJPerPage || len(req.Records) > clientSyncQOJPerPage {
		return bad("QOJ 页面结构已变化")
	}
	if len(req.Records) == 0 {
		if req.Page != 1 || req.HasNext || req.RemoteCount != 0 {
			return bad("QOJ 页面结构已变化")
		}
		return nil
	}
	if req.HasNext && len(req.Records) != int(req.PerPage) {
		return bad("QOJ 页面结构已变化")
	}
	seen := make(map[string]struct{}, len(req.Records))
	for i := range req.Records {
		record := req.Records[i]
		if !clientSyncSubmitIDPattern.MatchString(record.SubmitID) || record.Problem == nil ||
			!clientSyncQOJProblemID.MatchString(record.Problem.PID) || len(record.Problem.Title) > 512 {
			return bad("QOJ 页面结构已变化")
		}
		if _, err := platform.NormalizeQOJResult(record.Verdict); err != nil {
			return bad("QOJ 页面结构已变化")
		}
		language := strings.TrimSpace(record.LanguageName)
		if language == "" || len(language) > 64 || strings.ContainsAny(language, "\r\n\t") {
			return bad("QOJ 页面结构已变化")
		}
		if _, err := qojSubmittedAt(record); err != nil {
			return bad("QOJ 页面结构已变化")
		}
		if _, ok := seen[record.SubmitID]; ok {
			return bad("QOJ 页面结构已变化")
		}
		seen[record.SubmitID] = struct{}{}
	}
	return nil
}

// syncRecordsToSubmitLogs 把浏览器记录转换为 JUFE 的 SubmitLog（只写真实明细）。
func syncRecordsToSubmitLogs(userID int64, platformName string, records []ClientSyncRecord) ([]model.SubmitLog, error) {
	logs := make([]model.SubmitLog, 0, len(records))
	for i := range records {
		raw := records[i]
		if normalizeSyncPlatform(platformName) == spiderpkg.QOJ {
			verdict, err := platform.NormalizeQOJResult(raw.Verdict)
			if err != nil {
				return nil, syncError(http.StatusBadRequest, "QOJ_LAYOUT_CHANGED", "QOJ 页面结构已变化")
			}
			submittedAt, err := qojSubmittedAt(raw)
			if err != nil {
				return nil, syncError(http.StatusBadRequest, "QOJ_LAYOUT_CHANGED", "QOJ 页面结构已变化")
			}
			problemText := strings.TrimSpace(raw.Problem.Title)
			if problemText == "" {
				problemText = "#" + raw.Problem.PID
			}
			logs = append(logs, model.SubmitLog{
				UserID: userID, Platform: spiderpkg.QOJ, SubmitID: raw.SubmitID,
				ProblemName: problemText, ProblemKey: raw.Problem.PID,
				Language: strings.TrimSpace(raw.LanguageName), Verdict: verdict,
				RawStatus: strings.TrimSpace(raw.Verdict), Time: submittedAt,
			})
			continue
		}
		problemText := ""
		problemKey := ""
		if raw.Problem != nil {
			problemText = strings.TrimSpace(raw.Problem.Title)
			problemKey = raw.Problem.PID
		}
		if problemText == "" {
			problemText = problemKey
		}
		logs = append(logs, model.SubmitLog{
			UserID: userID, Platform: spiderpkg.LuoGu, SubmitID: raw.SubmitID,
			ProblemName: problemText, ProblemKey: problemKey,
			Language:  platform.LuoGuLanguageName(int(raw.Language)),
			Verdict:   platform.NormalizeLuoGuStatus(int(raw.Status)),
			RawStatus: fmt.Sprintf("LuoGu:%d", raw.Status),
			Time:      time.Unix(raw.SubmitTime, 0).UTC(),
		})
	}
	return logs, nil
}

func validLuoguStatus(status int32) bool {
	return (status >= 0 && status <= 14) || status == -1 || status == 21 || status == 22 || status == 23
}

func qojSubmittedAt(record ClientSyncRecord) (time.Time, error) {
	if text := strings.TrimSpace(record.SubmitTimeText); text != "" {
		if !clientSyncQOJTimePattern.MatchString(text) {
			return time.Time{}, fmt.Errorf("invalid qoj submit time")
		}
		return time.ParseInLocation("2006-01-02 15:04:05", text, time.Local)
	}
	if record.SubmitTime <= 0 {
		return time.Time{}, fmt.Errorf("missing qoj submit time")
	}
	return time.Unix(record.SubmitTime, 0), nil
}

// validateStartRequest 校验 start 入参：客户端类型/版本必须与设备授权一致，
// request_id 必须是 43 字符 base64url（脚本持久化的稳定随机 id，用于幂等重放）。
func validateStartRequest(req *ClientSyncStartRequest, identity *contracts.PluginTokenInfo) error {
	if req == nil || identity == nil {
		return syncError(http.StatusBadRequest, "INVALID_REQUEST", "请求参数错误")
	}
	clientKind := strings.TrimSpace(req.ClientKind)
	if clientKind != "userscript" || clientKind != strings.TrimSpace(identity.ClientKind) {
		return syncError(http.StatusBadRequest, "INVALID_CLIENT_KIND", "客户端类型无效")
	}
	version := strings.TrimSpace(req.ClientVersion)
	if version == "" || len(version) > 32 {
		return syncError(http.StatusBadRequest, "INVALID_CLIENT_VERSION", "客户端版本无效")
	}
	if !clientSyncRequestIDPattern.MatchString(strings.TrimSpace(req.RequestID)) {
		return syncError(http.StatusBadRequest, "INVALID_REQUEST", "requestId 无效")
	}
	return nil
}
