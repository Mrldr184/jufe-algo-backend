package platform

import (
	"bytes"
	"cwxu-algo/app/core_data/internal/data/model"
	"cwxu-algo/app/core_data/internal/spider"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"golang.org/x/sync/singleflight"
)

// 洛谷 URL / 登录重试参数提为包级变量，单测可用 httptest 替换，避免真的联网。
var (
	luoguCaptchaURL      = "https://www.luogu.com.cn/lg4/captcha"
	luoguOCRURL          = "https://api.alistgo.com/ocr/file"
	luoguLoginURL        = "https://www.luogu.com.cn/do-auth/password"
	luoguSessionProbeURL = "https://www.luogu.com.cn/api/user/search?user="
	luoguRecordURLFormat = "https://www.luogu.com.cn/record/list?user=%s&page=%d"

	luoguLoginMaxRetry   = 20
	luoguLoginRetryDelay = 500 * time.Millisecond
	luoguPageDelay       = 300 * time.Millisecond
)

const (
	// luoguSessionTTL 登录态缓存有效期；超时后重新探测/登录。
	luoguSessionTTL = 30 * time.Minute
	// luoguLoginRetryCap 登录重试退避上限。
	luoguLoginRetryCap = 5 * time.Second
)

var luoguInjectionRe = regexp.MustCompile(`window\._feInjection\s*=\s*JSON\.parse\(decodeURIComponent\("(.+?)"\)\)`)

// NewLuoGu 洛谷抓取器。
//
// client / lastUsed 由 mu 保护；网络请求（会话探测、登录）一律在锁外进行，
// 并发登录用 loginGroup 合并，避免持写锁做网络请求把整个抓取队列串行化。
type NewLuoGu struct {
	mu       sync.RWMutex
	client   *http.Client
	lastUsed time.Time

	loginGroup singleflight.Group
}

func (lg *NewLuoGu) ocrImage(client *http.Client, ocrURL string, img []byte) (string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)

	part, err := w.CreateFormFile("image", "captcha.png")
	if err != nil {
		return "", err
	}
	if _, err = part.Write(img); err != nil {
		return "", err
	}
	w.Close()
	req, err := http.NewRequest(http.MethodPost, ocrURL, &buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OCR 服务响应码错误 %d", resp.StatusCode)
	}

	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// doLogin 用 json.Marshal 构造登录请求体。
//
// 历史实现用 fmt.Sprintf 手工拼 JSON，用户名/密码里出现引号或反斜杠就会
// 拼出非法 JSON；这里改为标准库序列化。响应体只用于判断 errorCode，
// 绝不写日志（可能含会话/账号信息）。
func (lg *NewLuoGu) doLogin(
	client *http.Client,
	loginURL, username, password, captcha string,
) (success bool, err error) {
	payload, err := json.Marshal(map[string]string{
		"username": username,
		"password": password,
		"captcha":  captcha,
	})
	if err != nil {
		return false, fmt.Errorf("洛谷登录请求序列化失败: %w", err)
	}
	resp, err := client.Post(loginURL, "application/json", bytes.NewReader(payload))
	if err != nil {
		return false, fmt.Errorf("洛谷登录请求失败: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return false, fmt.Errorf("读取洛谷登录响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return false, nil
	}
	// 只要出现 errorCode，就认为失败，交给外层退避重试
	return !strings.Contains(string(b), "errorCode"), nil
}

// waitLoginRetry 登录失败后的线性退避，避免高频重试触发风控。
func (lg *NewLuoGu) waitLoginRetry(attempt int) {
	delay := time.Duration(attempt) * luoguLoginRetryDelay
	if delay <= 0 {
		return
	}
	if delay > luoguLoginRetryCap {
		delay = luoguLoginRetryCap
	}
	time.Sleep(delay)
}

func (lg *NewLuoGu) login(username, password string) (*http.Client, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("创建洛谷 CookieJar 失败: %w", err)
	}
	client := spider.NewHTTPClient(jar)

	for attempt := 1; attempt <= luoguLoginMaxRetry; attempt++ {
		// 1. 拉验证码（cookie 在这里生成）
		resp, err := client.Get(luoguCaptchaURL)
		if err != nil {
			return nil, fmt.Errorf("拉取洛谷验证码失败: %w", err)
		}
		imgBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("读取洛谷验证码失败: %w", readErr)
		}
		if resp.StatusCode != http.StatusOK {
			log.Warnf("洛谷验证码接口响应码 %d，第 %d/%d 次重试", resp.StatusCode, attempt, luoguLoginMaxRetry)
			lg.waitLoginRetry(attempt)
			continue
		}
		// 2. OCR 识别验证码
		code, err := lg.ocrImage(client, luoguOCRURL, imgBytes)
		if err != nil {
			log.Warnf("洛谷验证码识别失败，第 %d/%d 次重试", attempt, luoguLoginMaxRetry)
			lg.waitLoginRetry(attempt)
			continue
		}
		code = strings.TrimSpace(code)
		// 3. 发起登录（日志脱敏：不打验证码、密码与登录响应体）
		ok, err := lg.doLogin(client, luoguLoginURL, username, password, code)
		if err != nil {
			return nil, err
		}
		if ok {
			return client, nil
		}
		log.Warnf("洛谷登录失败，第 %d/%d 次重试", attempt, luoguLoginMaxRetry)
		lg.waitLoginRetry(attempt)
	}
	return nil, fmt.Errorf("洛谷登录失败，已重试 %d 次", luoguLoginMaxRetry)
}

type Injection struct {
	Code        int `json:"code"`
	CurrentData struct {
		Records struct {
			Result  []Record `json:"result"`
			PerPage int      `json:"perPage"`
			Count   int      `json:"count"`
		} `json:"records"`
	} `json:"currentData"`
}

type Record struct {
	ID         int64 `json:"id"`
	SubmitTime int64 `json:"submitTime"`
	Status     int   `json:"status"`
	Score      *int  `json:"score"`
	Time       int   `json:"time"`
	Memory     int   `json:"memory"`
	Language   int   `json:"language"`
	Problem    struct {
		Pid        string `json:"pid"`
		Title      string `json:"title"`
		Difficulty int    `json:"difficulty"`
	} `json:"problem"`
}

func (lg *NewLuoGu) parseLuoGuHTML(html string) (*Injection, error) {
	// 抠 decodeURIComponent 里的字符串
	m := luoguInjectionRe.FindStringSubmatch(html)
	if len(m) != 2 {
		return nil, fmt.Errorf("未找到 _feInjection")
	}

	// URL 解码
	decoded, err := url.QueryUnescape(m[1])
	if err != nil {
		return nil, err
	}

	var inj Injection
	if err := json.Unmarshal([]byte(decoded), &inj); err != nil {
		return nil, err
	}

	return &inj, nil
}

// cachedClient 只读快照：绝不持有写锁做网络请求。
func (lg *NewLuoGu) cachedClient() (*http.Client, bool) {
	lg.mu.RLock()
	defer lg.mu.RUnlock()
	if lg.client == nil || time.Since(lg.lastUsed) >= luoguSessionTTL {
		return nil, false
	}
	return lg.client, true
}

func (lg *NewLuoGu) storeClient(client *http.Client) {
	lg.mu.Lock()
	lg.client = client
	lg.lastUsed = time.Now()
	lg.mu.Unlock()
}

// isSessionValid 探测传入 client 的登录态。
//
// client 由调用方传参（而不是方法内部读 lg.client），避免数据竞争；
// 探测本身也不在锁内进行。探测失败一律视为失效，由上层重新登录。
func (lg *NewLuoGu) isSessionValid(client *http.Client) bool {
	if client == nil {
		return false
	}
	probeUser := strings.TrimSpace(os.Getenv("LUOGU_USERNAME"))
	if probeUser == "" {
		return false
	}
	resp, err := client.Get(luoguSessionProbeURL + url.QueryEscape(probeUser))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	// If redirected to login page, session is invalid
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusUnauthorized:
		return false
	}
	return true
}

// getClient 返回缓存的登录 client；失效时通过单飞登录重建。
func (lg *NewLuoGu) getClient() (*http.Client, error) {
	if cached, ok := lg.cachedClient(); ok && lg.isSessionValid(cached) {
		return cached, nil
	}

	value, err, _ := lg.loginGroup.Do("luogu-login", func() (interface{}, error) {
		// singleflight 合并窗口内复查缓存，避免并发重复登录
		if cached, ok := lg.cachedClient(); ok && lg.isSessionValid(cached) {
			return cached, nil
		}
		username, password := os.Getenv("LUOGU_USERNAME"), os.Getenv("LUOGU_PASSWORD")
		if username == "" || password == "" {
			return nil, fmt.Errorf("%w: 洛谷未配置服务端抓取账号，请使用浏览器同步插件上传提交记录", spider.ErrCredentialsNotConfigured)
		}
		client, err := lg.login(username, password)
		if err != nil {
			return nil, err
		}
		lg.storeClient(client)
		return client, nil
	})
	if err != nil {
		return nil, err
	}
	client, _ := value.(*http.Client)
	if client == nil {
		return nil, fmt.Errorf("洛谷登录返回空客户端")
	}
	return client, nil
}

func (lg *NewLuoGu) FetchSubmitLog(userId int64, username string, needAll bool) ([]model.SubmitLog, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, fmt.Errorf("LuoGu 用户编号不能为空")
	}
	client, err := lg.getClient()
	if err != nil {
		return nil, err
	}

	type recordPage struct {
		records []Record
		perPage int
		count   int
	}
	fetchPage := func(page int) (recordPage, error) {
		pageURL := fmt.Sprintf(luoguRecordURLFormat, url.QueryEscape(username), page)
		req, err := http.NewRequest(http.MethodGet, pageURL, nil)
		if err != nil {
			return recordPage{}, fmt.Errorf("构建 LuoGu 第 %d 页请求失败: %w", page, err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return recordPage{}, fmt.Errorf("请求 LuoGu 第 %d 页失败: %w", page, err)
		}
		rb, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if readErr != nil {
			return recordPage{}, fmt.Errorf("读取 LuoGu 第 %d 页失败: %w", page, readErr)
		}
		if resp.StatusCode != http.StatusOK {
			return recordPage{}, fmt.Errorf("LuoGu 第 %d 页请求响应码错误 %d", page, resp.StatusCode)
		}
		inj, err := lg.parseLuoGuHTML(string(rb))
		if err != nil {
			return recordPage{}, err
		}
		return recordPage{
			records: inj.CurrentData.Records.Result,
			perPage: inj.CurrentData.Records.PerPage,
			count:   inj.CurrentData.Records.Count,
		}, nil
	}

	first, err := fetchPage(1)
	if err != nil {
		return nil, err
	}
	subs := first.records
	if needAll {
		if first.perPage <= 0 {
			return nil, fmt.Errorf("LuoGu 返回非法分页大小: %d", first.perPage)
		}
		totalPages := (first.count + first.perPage - 1) / first.perPage
		for page := 2; page <= totalPages; page++ {
			pageData, err := fetchPage(page)
			if err != nil {
				return nil, err
			}
			if len(pageData.records) == 0 {
				break
			}
			subs = append(subs, pageData.records...)
			if luoguPageDelay > 0 {
				time.Sleep(luoguPageDelay)
			}
		}
	}

	res := make([]model.SubmitLog, 0, len(subs))
	for _, sub := range subs {
		status := normalizeLuoGuStatus(sub.Status)
		res = append(res, model.SubmitLog{
			UserID:    userId,
			Platform:  spider.LuoGu,
			SubmitID:  fmt.Sprint(sub.ID),
			Problem:   sub.Problem.Pid + " " + sub.Problem.Title,
			Lang:      LuoGuLanguageName(sub.Language),
			RawStatus: status,
			Time:      time.Unix(sub.SubmitTime, 0),
		})
	}
	return res, nil
}

// luoguLanguageName 洛谷提交记录 language 字段（整数 ID 1..34）→ 可读语言名。
// 同时供服务端爬虫与阶段 2 浏览器同步插件上报复用。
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

// HasServerCredentials 报告服务端是否配置了可选公用洛谷抓取凭据。
func (lg *NewLuoGu) HasServerCredentials() bool {
	return strings.TrimSpace(os.Getenv("LUOGU_USERNAME")) != "" &&
		strings.TrimSpace(os.Getenv("LUOGU_PASSWORD")) != ""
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

func (lg *NewLuoGu) Name() string {
	return spider.LuoGu
}

func init() {
	spider.Register(&NewLuoGu{})
}
