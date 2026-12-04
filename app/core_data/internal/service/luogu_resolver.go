package service

import (
	"context"
	spiderpkg "cwxu-algo/app/core_data/internal/spider"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

const (
	luoguResolverCacheTTL  = time.Minute
	luoguResolverCacheMax  = 500
	luoguResolverUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"
	// luoguResolverEnabledEnv 是洛谷用户名→UID 解析的显式开关（默认开）。
	// 运维在 deploy/.env 里设 LUOGU_RESOLVE_USER_ENABLED=0/ false 即可整体关闭网络解析。
	luoguResolverEnabledEnv = "LUOGU_RESOLVE_USER_ENABLED"
)

// luoguResolverEnabled 读取解析开关：只有显式 0/false/no/off 才关闭，未配置默认开启。
func luoguResolverEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(luoguResolverEnabledEnv))) {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

// luoguSearchURLFormat 提为包级变量，单测可用 httptest 替换，避免联网。
var luoguSearchURLFormat = "https://www.luogu.com.cn/api/user/search?keyword=%s"

var luoguResolverQueryPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ResolveLuoguUserReply 是 GET /v1/core/spider/luogu/resolve-user 的响应体。
type ResolveLuoguUserReply struct {
	Code     int64  `json:"code"`
	Message  string `json:"message"`
	Uid      string `json:"uid"`
	Username string `json:"username"`
}

type luoguResolvedUser struct {
	UID      string
	Username string
}

type luoguResolverCacheEntry struct {
	user      luoguResolvedUser
	expiresAt time.Time
}

// luoguResolverCacheStore 是带容量上限的进程内短缓存。
//
// 洛谷用户名解析结果只用于绑定时的展示/校验，TTL 1 分钟即可；这里显式限制最多 500 条，
// 写入时先清过期项、再淘汰最老写入项，避免异常关键词/攻击请求把内存撑大（B12）。
type luoguResolverCacheStore struct {
	mu      sync.Mutex
	entries map[string]luoguResolverCacheEntry
	order   []string // 写入顺序，仅用于淘汰最老项（允许存在已删除的过期 key）
}

var luoguResolverCache = &luoguResolverCacheStore{entries: make(map[string]luoguResolverCacheEntry)}

func (c *luoguResolverCacheStore) load(key string, now time.Time) (luoguResolvedUser, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return luoguResolvedUser{}, false
	}
	if now.Before(entry.expiresAt) {
		return entry.user, true
	}
	delete(c.entries, key)
	return luoguResolvedUser{}, false
}

func (c *luoguResolverCacheStore) store(key string, user luoguResolvedUser, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.removeExpiredLocked(now)
	if _, exists := c.entries[key]; !exists {
		c.order = append(c.order, key)
	}
	c.entries[key] = luoguResolverCacheEntry{user: user, expiresAt: now.Add(luoguResolverCacheTTL)}
	for len(c.entries) > luoguResolverCacheMax {
		if !c.evictOldestLocked() {
			break
		}
	}
}

func (c *luoguResolverCacheStore) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// reset 清空缓存（单测隔离用）。
func (c *luoguResolverCacheStore) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = make(map[string]luoguResolverCacheEntry)
	c.order = nil
}

func (c *luoguResolverCacheStore) removeExpiredLocked(now time.Time) {
	for key, entry := range c.entries {
		if !now.Before(entry.expiresAt) {
			delete(c.entries, key)
		}
	}
}

func (c *luoguResolverCacheStore) evictOldestLocked() bool {
	for len(c.order) > 0 {
		oldest := c.order[0]
		c.order = c.order[1:]
		if _, ok := c.entries[oldest]; ok {
			delete(c.entries, oldest)
			return true
		}
	}
	return false
}

// newLuoguResolverHTTPClient 为每次搜索请求新建独立 CookieJar：
// 洛谷的 C3VK 会话只用于本次请求的 302+Set-Cookie 校验，绝不与其他用户共享；
// Transport 留空即复用 http.DefaultTransport 的共享连接池，不会每次新建 TCP 连接（B12）。
func newLuoguResolverHTTPClient() *http.Client {
	jar, err := cookiejar.New(nil)
	if err != nil {
		jar = nil
	}
	return spiderpkg.NewHTTPClient(jar)
}

// ResolveLuoguUser 根据洛谷 UID 或用户名解析出标准数字 UID（登录保护 + 限流 + 短缓存）。
func (s *SpiderService) ResolveLuoguUser(ctx context.Context, query string) (*ResolveLuoguUserReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	resolved, err := s.resolveLuoguIdentity(ctx, sess.UserID, query)
	if err != nil {
		return nil, err
	}
	return &ResolveLuoguUserReply{
		Code:     0,
		Message:  "解析洛谷用户成功",
		Uid:      resolved.UID,
		Username: resolved.Username,
	}, nil
}

func (s *SpiderService) resolveLuoguIdentity(ctx context.Context, requesterUserID int64, raw string) (luoguResolvedUser, error) {
	if !luoguResolverEnabled() {
		return luoguResolvedUser{}, kerrors.New(503, "LUOGU_RESOLVER_DISABLED", "洛谷用户解析已关闭，请直接填写洛谷数字 UID")
	}
	query := strings.TrimSpace(raw)
	if query == "" || !luoguResolverQueryPattern.MatchString(query) {
		return luoguResolvedUser{}, kerrors.BadRequest("参数错误", "请输入有效的洛谷 UID 或用户名（仅支持字母、数字、下划线和连字符）")
	}
	// 纯正整数 UID 零网络直通
	if user, ok := resolveNumericLuoguUID(query); ok {
		return user, nil
	}

	key := strings.ToLower(query)
	if cached, ok := luoguResolverCache.load(key, time.Now()); ok {
		return cached, nil
	}

	if s != nil {
		limiter := s.getLimiterByKey(fmt.Sprintf("luogu:resolve:%d", requesterUserID), time.Second)
		if !limiter.Allow() {
			return luoguResolvedUser{}, RateLimitError
		}
	}

	resolved, err := fetchLuoguUserBySearch(ctx, query)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			return luoguResolvedUser{}, kerrors.NotFound("未找到洛谷用户", "洛谷无法识别该用户名，请核对拼写或直接填写数字 UID")
		}
		return luoguResolvedUser{}, kerrors.New(502, "LUOGU_RESOLVER_UNAVAILABLE", "洛谷用户查询暂不可用，请直接填写洛谷数字 UID 或稍后重试")
	}
	luoguResolverCache.store(key, resolved, time.Now())
	return resolved, nil
}

func resolveNumericLuoguUID(query string) (luoguResolvedUser, bool) {
	uid, err := strconv.ParseInt(query, 10, 64)
	if err != nil || uid <= 0 {
		return luoguResolvedUser{}, false
	}
	value := strconv.FormatInt(uid, 10)
	return luoguResolvedUser{UID: value, Username: value}, true
}

func fetchLuoguUserBySearch(ctx context.Context, query string) (luoguResolvedUser, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint := fmt.Sprintf(luoguSearchURLFormat, url.QueryEscape(query))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return luoguResolvedUser{}, err
	}
	req.Header.Set("User-Agent", luoguResolverUserAgent)
	resp, err := newLuoguResolverHTTPClient().Do(req)
	if err != nil {
		return luoguResolvedUser{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return luoguResolvedUser{}, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return luoguResolvedUser{}, err
	}
	return parseLuoguSearchBody(body, query)
}

func parseLuoguSearchBody(body []byte, query string) (luoguResolvedUser, error) {
	var payload struct {
		Users []struct {
			UID  int64  `json:"uid"`
			Name string `json:"name"`
		} `json:"users"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return luoguResolvedUser{}, err
	}
	// 只接受大小写不敏感的精确匹配；搜索只返回 1 个近似结果时也绝不模糊兜底，
	// 否则搜索 abc 可能绑定成 abcdef（B12）。
	want := strings.TrimSpace(query)
	for _, candidate := range payload.Users {
		name := strings.TrimSpace(candidate.Name)
		if candidate.UID > 0 && strings.EqualFold(name, want) {
			return luoguResolvedUser{UID: strconv.FormatInt(candidate.UID, 10), Username: name}, nil
		}
	}
	return luoguResolvedUser{}, fmt.Errorf("not found")
}
