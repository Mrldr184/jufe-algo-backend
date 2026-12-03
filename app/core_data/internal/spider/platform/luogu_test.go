package platform

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cwxu-algo/app/core_data/internal/spider"
)

// 测试用 URL 覆盖：所有测试串行执行，结束后恢复包级变量。
func overrideLuoGuTestURLs(t *testing.T, captchaURL, ocrURL, loginURL, probeURL string) {
	t.Helper()
	oldCaptcha, oldOCR, oldLogin, oldProbe := luoguCaptchaURL, luoguOCRURL, luoguLoginURL, luoguSessionProbeURL
	oldMaxRetry, oldRetryDelay := luoguLoginMaxRetry, luoguLoginRetryDelay
	luoguCaptchaURL, luoguOCRURL, luoguLoginURL, luoguSessionProbeURL = captchaURL, ocrURL, loginURL, probeURL
	luoguLoginMaxRetry, luoguLoginRetryDelay = 3, 0
	t.Cleanup(func() {
		luoguCaptchaURL, luoguOCRURL, luoguLoginURL, luoguSessionProbeURL = oldCaptcha, oldOCR, oldLogin, oldProbe
		luoguLoginMaxRetry, luoguLoginRetryDelay = oldMaxRetry, oldRetryDelay
	})
}

// 登录必须用 json.Marshal 构造请求体：用户名/密码含引号或反斜杠时不能拼坏 JSON（SPIDER-14）。
func TestLuoGuDoLoginMarshalsCredentialsAsJSON(t *testing.T) {
	var (
		mu      sync.Mutex
		payload map[string]string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]string
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Errorf("login body is not valid JSON: %v, body=%q", err, string(body))
			_, _ = w.Write([]byte("{}"))
			return
		}
		mu.Lock()
		payload = decoded
		mu.Unlock()
		_, _ = w.Write([]byte("{}"))
	}))
	defer server.Close()

	lg := &NewLuoGu{}
	client := spider.NewHTTPClient(nil)
	ok, err := lg.doLogin(client, server.URL, "u\"ser\\name", "p\"a\\ss", "12ab")
	if err != nil || !ok {
		t.Fatalf("doLogin = (%v,%v), want (true,nil)", ok, err)
	}
	mu.Lock()
	got := payload
	mu.Unlock()
	if got["username"] != "u\"ser\\name" || got["password"] != "p\"a\\ss" || got["captcha"] != "12ab" {
		t.Fatalf("login payload = %+v", got)
	}
}

// 登录失败要退避重试，且成功后返回带 CookieJar 的 30s client（SPIDER-14）。
func TestLuoGuLoginRetriesWithBackoff(t *testing.T) {
	var captchaCalls, loginCalls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/captcha":
			atomic.AddInt32(&captchaCalls, 1)
			_, _ = w.Write([]byte("img"))
		case "/ocr":
			_, _ = w.Write([]byte("abcd"))
		case "/login":
			if atomic.AddInt32(&loginCalls, 1) < 3 {
				_, _ = w.Write([]byte("{\"errorCode\":1}"))
				return
			}
			_, _ = w.Write([]byte("{}"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	overrideLuoGuTestURLs(t, server.URL+"/captcha", server.URL+"/ocr", server.URL+"/login", server.URL+"/probe")

	lg := &NewLuoGu{}
	client, err := lg.login("bot", "secret")
	if err != nil || client == nil {
		t.Fatalf("login returned (%v,%v)", client, err)
	}
	if client.Timeout != spider.DefaultHTTPTimeout {
		t.Fatalf("login client timeout = %v, want %v", client.Timeout, spider.DefaultHTTPTimeout)
	}
	if client.Jar == nil {
		t.Fatal("login client should carry a cookie jar")
	}
	if got := atomic.LoadInt32(&loginCalls); got != 3 {
		t.Fatalf("loginCalls = %d, want 3", got)
	}
	if got := atomic.LoadInt32(&captchaCalls); got != 3 {
		t.Fatalf("captchaCalls = %d, want 3", got)
	}
}

// 并发 getClient 只能触发一次登录网络 IO（singleflight 合并 + 不在写锁内做网络请求）。
func TestLuoGuGetClientMergesConcurrentLogins(t *testing.T) {
	t.Setenv("LUOGU_USERNAME", "bot")
	t.Setenv("LUOGU_PASSWORD", "secret")

	var loginCalls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/captcha":
			time.Sleep(5 * time.Millisecond)
			_, _ = w.Write([]byte("img"))
		case "/ocr":
			_, _ = w.Write([]byte("abcd"))
		case "/login":
			atomic.AddInt32(&loginCalls, 1)
			time.Sleep(20 * time.Millisecond)
			_, _ = w.Write([]byte("{}"))
		case "/probe":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	overrideLuoGuTestURLs(t, server.URL+"/captcha", server.URL+"/ocr", server.URL+"/login", server.URL+"/probe?user=")

	lg := &NewLuoGu{}
	const goroutines = 8
	errs := make([]error, goroutines)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, errs[index] = lg.getClient()
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("getClient #%d returned error: %v", i, err)
		}
	}
	if got := atomic.LoadInt32(&loginCalls); got != 1 {
		t.Fatalf("loginCalls = %d, want 1 (singleflight)", got)
	}
}

// isSessionValid 必须使用调用方传入的 client（传参读），不能无锁读 lg.client。
func TestLuoGuIsSessionValidUsesPassedClient(t *testing.T) {
	t.Setenv("LUOGU_USERNAME", "bot")
	var probes int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&probes, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	oldProbe := luoguSessionProbeURL
	luoguSessionProbeURL = server.URL + "/probe?user="
	t.Cleanup(func() { luoguSessionProbeURL = oldProbe })

	lg := &NewLuoGu{}
	if lg.isSessionValid(nil) {
		t.Fatal("nil client must be treated as invalid session")
	}
	if !lg.isSessionValid(server.Client()) {
		t.Fatal("200 probe response should be treated as valid session")
	}
	if got := atomic.LoadInt32(&probes); got != 1 {
		t.Fatalf("probes = %d, want 1", got)
	}
}

func TestLuoGuLanguageNameAndMissingCredentials(t *testing.T) {
	if got := LuoGuLanguageName(27); got != "C++20" {
		t.Fatalf("LuoGuLanguageName(27) = %q, want C++20", got)
	}
	if got := LuoGuLanguageName(34); got != "C++23" {
		t.Fatalf("LuoGuLanguageName(34) = %q, want C++23", got)
	}
	if got := LuoGuLanguageName(7); got != "Python 3" {
		t.Fatalf("LuoGuLanguageName(7) = %q, want Python 3", got)
	}
	if got := LuoGuLanguageName(999); got != "Others" {
		t.Fatalf("LuoGuLanguageName(999) = %q, want Others", got)
	}

	t.Setenv("LUOGU_USERNAME", "")
	t.Setenv("LUOGU_PASSWORD", "")
	lg := &NewLuoGu{}
	if lg.HasServerCredentials() {
		t.Fatal("HasServerCredentials should be false when env vars are empty")
	}
	_, err := lg.FetchSubmitLog(1, "123456", false)
	if err == nil {
		t.Fatal("expected error when credentials are missing")
	}
	if !strings.Contains(err.Error(), spider.ErrCredentialsNotConfigured.Error()) {
		t.Fatalf("err = %v, want wrapping ErrCredentialsNotConfigured", err)
	}
}
