package platform

import (
	"crypto/md5"
	"encoding/hex"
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

	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/app/core_data/internal/spider"

	"github.com/go-kratos/kratos/v2/log"
	"golang.org/x/sync/singleflight"
)

// QOJ URL / 登录重试参数提为包级变量，单测可用 httptest 替换，避免真的联网。
var (
	qojLoginURL             = "https://qoj.ac/login"
	qojHomeURL              = "https://qoj.ac/"
	qojSubmissionsURLFormat = "https://qoj.ac/submissions?submitter=%s&page=%d"

	qojLoginMaxRetry   = 20
	qojLoginRetryDelay = 500 * time.Millisecond
	qojPageDelay       = 500 * time.Millisecond
)

const (
	// qojMaxPages 单次抓取最大翻页数：页面结构异常时避免死循环/OOM（SPIDER-05）。
	qojMaxPages = 200
	// qojSessionTTL 登录态缓存有效期。
	qojSessionTTL = 30 * time.Minute
	// qojLoginRetryCap 登录重试退避上限。
	qojLoginRetryCap = 5 * time.Second
)

// QOJ 页面解析正则全部包级预编译（SPIDER-17：原实现在翻页/行循环里反复 MustCompile）。
var (
	qojTokenRe     = regexp.MustCompile(`_token\s*:\s*"([^"]+)"`)
	qojTbodyRe     = regexp.MustCompile(`(?s)<tbody>(.*?)</tbody>`)
	qojRowRe       = regexp.MustCompile(`(?s)<tr>(.*?)</tr>`)
	qojCellRe      = regexp.MustCompile(`(?s)<td[^>]*>(.*?)</td>`)
	qojTagRe       = regexp.MustCompile(`(?s)<[^>]*>`)
	qojScorePartRe = regexp.MustCompile(`^\s*(\d+)\s*/\s*(\d+)`)
)

// NewQOJ QOJ 抓取器。
//
// client / lastUsed 由 mu 保护；会话探测与登录网络 IO 全部在锁外进行，
// 并发登录用 loginGroup 单飞合并。
type NewQOJ struct {
	mu       sync.RWMutex
	client   *http.Client
	lastUsed time.Time

	loginGroup singleflight.Group
}

// 模拟真实浏览器的请求头
func setBrowserHeaders(req *http.Request) {
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	req.Header.Set("Sec-Ch-Ua", `"Chromium";v="124", "Google Chrome";v="124", "Not-A.Brand";v="99"`)
	req.Header.Set("Sec-Ch-Ua-Mobile", "?0")
	req.Header.Set("Sec-Ch-Ua-Platform", `"Windows"`)
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Sec-Fetch-User", "?1")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
	req.Header.Set("Connection", "keep-alive")
}

// doLogin 登录 QOJ；成功返回 true。响应体可能含会话信息，只用于判定，不落日志。
func (q *NewQOJ) doLogin(
	client *http.Client,
	username, password string,
) (success bool, err error) {
	// 第一步：访问 GET /login
	getReq, err := http.NewRequest(http.MethodGet, qojLoginURL, nil)
	if err != nil {
		return false, fmt.Errorf("创建 QOJ GET login 请求失败: %w", err)
	}
	setBrowserHeaders(getReq)

	getResp, err := client.Do(getReq)
	if err != nil {
		return false, fmt.Errorf("GET login 页面失败: %w", err)
	}
	getPageBytes, readErr := io.ReadAll(io.LimitReader(getResp.Body, 4<<20))
	getResp.Body.Close()
	if readErr != nil {
		return false, fmt.Errorf("读取 login 页面失败: %w", readErr)
	}
	if getResp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("GET login 页面响应码错误 %d", getResp.StatusCode)
	}

	// 使用正则匹配提取 _token
	matches := qojTokenRe.FindStringSubmatch(string(getPageBytes))
	if len(matches) < 2 {
		return false, fmt.Errorf("未能从登录页提取 _token，可能被 Cloudflare 拦截")
	}
	token := matches[1]

	// 第二步：MD5 加密
	hasher := md5.New()
	hasher.Write([]byte(password))
	passwordMD5 := hex.EncodeToString(hasher.Sum(nil))

	formData := url.Values{}
	formData.Set("_token", token)
	formData.Set("login", "")
	formData.Set("username", username)
	formData.Set("password", passwordMD5)
	formData.Set("trust", "")

	// 发起 POST 登录请求
	postReq, err := http.NewRequest(http.MethodPost, qojLoginURL, strings.NewReader(formData.Encode()))
	if err != nil {
		return false, fmt.Errorf("创建 QOJ POST 登录请求失败: %w", err)
	}
	setBrowserHeaders(postReq)
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.Header.Set("Origin", "https://qoj.ac")
	postReq.Header.Set("Referer", qojLoginURL)

	postResp, err := client.Do(postReq)
	if err != nil {
		return false, fmt.Errorf("POST 登录失败: %w", err)
	}
	bodyBytes, readErr := io.ReadAll(io.LimitReader(postResp.Body, 1<<20))
	postResp.Body.Close()
	if readErr != nil {
		return false, fmt.Errorf("读取 POST 登录响应失败: %w", readErr)
	}
	if postResp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("POST 登录响应码错误 %d", postResp.StatusCode)
	}
	return strings.TrimSpace(string(bodyBytes)) == "ok", nil
}

// waitLoginRetry 登录失败后的线性退避。
func (q *NewQOJ) waitLoginRetry(attempt int) {
	delay := time.Duration(attempt) * qojLoginRetryDelay
	if delay <= 0 {
		return
	}
	if delay > qojLoginRetryCap {
		delay = qojLoginRetryCap
	}
	time.Sleep(delay)
}

func (q *NewQOJ) login(username, password string) (*http.Client, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("创建 QOJ CookieJar 失败: %w", err)
	}
	client := spider.NewHTTPClient(jar)

	for attempt := 1; attempt <= qojLoginMaxRetry; attempt++ {
		ok, err := q.doLogin(client, username, password)
		if err != nil {
			return nil, err
		}
		if ok {
			return client, nil
		}
		log.Warnf("QOJ 登录失败，第 %d/%d 次重试", attempt, qojLoginMaxRetry)
		q.waitLoginRetry(attempt)
	}
	return nil, fmt.Errorf("QOJ 登录失败，已重试 %d 次", qojLoginMaxRetry)
}

// cachedClient 只读快照：绝不持有写锁做网络请求。
func (q *NewQOJ) cachedClient() (*http.Client, bool) {
	q.mu.RLock()
	defer q.mu.RUnlock()
	if q.client == nil || time.Since(q.lastUsed) >= qojSessionTTL {
		return nil, false
	}
	return q.client, true
}

func (q *NewQOJ) storeClient(client *http.Client) {
	q.mu.Lock()
	q.client = client
	q.lastUsed = time.Now()
	q.mu.Unlock()
}

// isSessionValid 探测传入 client 的登录态；client 传参避免数据竞争，探测不在锁内。
func (q *NewQOJ) isSessionValid(client *http.Client) bool {
	if client == nil {
		return false
	}
	req, err := http.NewRequest(http.MethodGet, qojHomeURL, nil)
	if err != nil {
		return false
	}
	setBrowserHeaders(req)

	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return false
	}
	return strings.Contains(string(b), "/logout?_token=")
}

// getClient 返回缓存的登录 client；失效时通过单飞登录重建。
func (q *NewQOJ) getClient() (*http.Client, error) {
	if cached, ok := q.cachedClient(); ok && q.isSessionValid(cached) {
		return cached, nil
	}

	value, err, _ := q.loginGroup.Do("qoj-login", func() (interface{}, error) {
		// singleflight 合并窗口内复查缓存，避免并发重复登录
		if cached, ok := q.cachedClient(); ok && q.isSessionValid(cached) {
			return cached, nil
		}
		username, password := os.Getenv("QOJ_USERNAME"), os.Getenv("QOJ_PASSWORD")
		if username == "" || password == "" {
			return nil, fmt.Errorf("%w: QOJ 未配置服务端抓取账号，请使用浏览器同步插件上传提交记录", spider.ErrCredentialsNotConfigured)
		}
		client, err := q.login(username, password)
		if err != nil {
			return nil, err
		}
		q.storeClient(client)
		return client, nil
	})
	if err != nil {
		return nil, err
	}
	client, _ := value.(*http.Client)
	if client == nil {
		return nil, fmt.Errorf("QOJ 登录返回空客户端")
	}
	return client, nil
}

func stripTags(s string) string {
	return strings.TrimSpace(qojTagRe.ReplaceAllString(s, ""))
}

func (q *NewQOJ) FetchSubmitLog(userId int64, username string, needAll bool) ([]model.SubmitLog, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, fmt.Errorf("QOJ 用户名不能为空")
	}
	client, err := q.getClient()
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}

	res := make([]model.SubmitLog, 0, qojMaxPages)
	seen := make(map[string]struct{})
	totalRows, skipped := 0, 0

	for page := 1; ; page++ {
		reqURL := fmt.Sprintf(qojSubmissionsURLFormat, url.QueryEscape(username), page)
		req, err := http.NewRequest(http.MethodGet, reqURL, nil)
		if err != nil {
			return nil, fmt.Errorf("构建 QOJ 第 %d 页请求失败: %w", page, err)
		}
		setBrowserHeaders(req)
		req.Header.Set("Referer", qojHomeURL)

		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("请求 QOJ 第 %d 页失败: %w", page, err)
		}
		rb, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("读取 QOJ 第 %d 页失败: %w", page, readErr)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("QOJ 第 %d 页请求响应码错误 %d", page, resp.StatusCode)
		}
		html := string(rb)

		tbodyMatch := qojTbodyRe.FindStringSubmatch(html)
		if len(tbodyMatch) < 2 {
			break
		}
		rows := qojRowRe.FindAllStringSubmatch(tbodyMatch[1], -1)
		if len(rows) == 0 {
			break
		}
		totalRows += len(rows)

		pageAdded := 0
		for _, row := range rows {
			cells := qojCellRe.FindAllStringSubmatch(row[1], -1)
			if len(cells) < 9 {
				skipped++
				continue
			}
			submitID := strings.TrimLeft(stripTags(cells[0][1]), "#")
			if submitID == "" {
				skipped++
				continue
			}
			if _, ok := seen[submitID]; ok {
				// 翻页边界重复出现的提交：不算解析失败，也不重复写入
				continue
			}
			timeStr := stripTags(cells[8][1])
			t, parseErr := time.ParseInLocation("2006-01-02 15:04:05", timeStr, loc)
			if parseErr != nil {
				// 单行时间解析失败只跳过该行并计数，不允许丢掉整批（SPIDER-04）
				skipped++
				log.Warnf("QOJ 第 %d 页提交时间解析失败，已跳过该行: submitID=%s", page, submitID)
				continue
			}
			seen[submitID] = struct{}{}
			res = append(res, model.SubmitLog{
				UserID:      userId,
				Platform:    spider.QOJ,
				SubmitID:    submitID,
				ProblemName: stripTags(cells[1][1]),
				Language:    stripTags(cells[6][1]),
				RawStatus:   normalizeQOJStatus(stripTags(cells[3][1])),
				Time:        t,
			})
			pageAdded++
		}

		if !needAll {
			break
		}
		if pageAdded == 0 {
			// 已见 submitID 没有新增：说明已经翻到重复页/最后一页，停止翻页
			break
		}
		if page >= qojMaxPages {
			log.Warnf("QOJ 抓取达到最大页数 %d，停止翻页: user=%s", qojMaxPages, username)
			break
		}
		if !strings.Contains(html, fmt.Sprintf("page=%d", page+1)) {
			break
		}
		if qojPageDelay > 0 {
			time.Sleep(qojPageDelay)
		}
	}

	// 原始抓取非空但一条都没解析出来，说明页面结构已变：必须显式报错而不是静默返回空。
	if totalRows > 0 && len(res) == 0 {
		return nil, fmt.Errorf("QOJ 抓取到 %d 行提交记录但全部解析失败（skipped=%d），请检查页面结构是否变更", totalRows, skipped)
	}
	if skipped > 0 {
		log.Warnf("QOJ 抓取完成，跳过 %d 行无法解析的提交记录: user=%s", skipped, username)
	}
	return res, nil
}

// qojPartialScore 判断状态是否是部分分（如 "100/200"）：
// 部分分不是满分通过，必须保持原始文本交给上层归一化为 UNKNOWN，绝不能算 AC。
func qojPartialScore(status string) bool {
	matches := qojScorePartRe.FindStringSubmatch(status)
	if len(matches) < 3 {
		return false
	}
	got, errGot := strconv.Atoi(matches[1])
	total, errTotal := strconv.Atoi(matches[2])
	if errGot != nil || errTotal != nil {
		return false
	}
	return got < total
}

// isQOJFullScoreStatus 精确匹配满分状态（入参已 ToUpper），不能再用 HasPrefix("100")。
func isQOJFullScoreStatus(upper string) bool {
	switch upper {
	case "100", "100/100", "100 PTS", "100 分", "100分":
		return true
	default:
		return false
	}
}

func normalizeQOJStatus(rawStatus string) string {
	status := strings.TrimSpace(rawStatus)
	if status == "" {
		return "UNKNOWN"
	}
	upper := strings.ToUpper(status)
	if qojPartialScore(status) {
		return status
	}
	switch {
	case strings.Contains(status, "✓") || isQOJFullScoreStatus(upper):
		return "AC"
	case strings.HasPrefix(upper, "AC") || strings.HasPrefix(upper, "ACCEPTED"):
		return "AC"
	case strings.HasPrefix(upper, "CE") || strings.Contains(upper, "COMPILE"):
		return "CE"
	case strings.HasPrefix(upper, "TLE") || upper == "TL" || strings.Contains(upper, "TIME LIMIT"):
		return "TLE"
	case strings.HasPrefix(upper, "WA") || strings.Contains(upper, "WRONG"):
		return "WA"
	case strings.HasPrefix(upper, "RE") || strings.Contains(upper, "RUNTIME"):
		return "RE"
	case strings.HasPrefix(upper, "MLE") || upper == "ML" || strings.Contains(upper, "MEMORY"):
		return "MLE"
	case status == "0":
		return "WA"
	default:
		return status
	}
}

// HasServerCredentials 报告服务端是否配置了可选公用 QOJ 抓取凭据。
func (q *NewQOJ) HasServerCredentials() bool {
	return strings.TrimSpace(os.Getenv("QOJ_USERNAME")) != "" &&
		strings.TrimSpace(os.Getenv("QOJ_PASSWORD")) != ""
}

func (q *NewQOJ) Name() string {
	return spider.QOJ
}

func init() {
	spider.Register(&NewQOJ{})
}
