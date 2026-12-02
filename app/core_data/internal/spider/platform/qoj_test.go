package platform

import (
	"crypto/md5"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cwxu-algo/app/core_data/internal/spider"
)

// 测试用 URL 覆盖：所有测试串行执行，结束后恢复包级变量。
func overrideQOJTestURLs(t *testing.T, homeURL, submissionsURLFormat, loginURL string) {
	t.Helper()
	oldHome, oldSubmissions, oldLogin := qojHomeURL, qojSubmissionsURLFormat, qojLoginURL
	oldMaxRetry, oldRetryDelay, oldPageDelay := qojLoginMaxRetry, qojLoginRetryDelay, qojPageDelay
	qojHomeURL, qojSubmissionsURLFormat, qojLoginURL = homeURL, submissionsURLFormat, loginURL
	qojLoginMaxRetry, qojLoginRetryDelay, qojPageDelay = 3, 0, 0
	t.Cleanup(func() {
		qojHomeURL, qojSubmissionsURLFormat, qojLoginURL = oldHome, oldSubmissions, oldLogin
		qojLoginMaxRetry, qojLoginRetryDelay, qojPageDelay = oldMaxRetry, oldRetryDelay, oldPageDelay
	})
}

func qojRowHTML(submitID, status, timeStr string) string {
	return "<tr><td>#" + submitID + "</td><td>P" + submitID + "</td><td></td><td>" + status +
		"</td><td></td><td></td><td>C++</td><td></td><td>" + timeStr + "</td></tr>"
}

func qojPageHTML(rows string) string {
	return "<html><body><table><tbody>" + rows + "</tbody></table></body></html>"
}

func newQOJTestFetcher(t *testing.T, server *httptest.Server) *NewQOJ {
	t.Helper()
	overrideQOJTestURLs(t, server.URL+"/", server.URL+"/submissions?submitter=%s&page=%d", server.URL+"/login")
	q := &NewQOJ{}
	q.client = spider.NewHTTPClient(nil)
	q.lastUsed = time.Now()
	return q
}

func qojHomeHandler(w http.ResponseWriter, r *http.Request) {
	_, _ = w.Write([]byte("<a href=\"/logout?_token=abc\">logout</a>"))
}

// 单行时间解析失败只跳过该行，不许丢整批（SPIDER-04）。
func TestQOJFetchSubmitLogSkipsBadTimeRow(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			qojHomeHandler(w, r)
			return
		}
		_, _ = w.Write([]byte(qojPageHTML(
			qojRowHTML("1", "AC", "2024-01-02 03:04:05") +
				qojRowHTML("2", "WA", "not-a-time"),
		)))
	}))
	defer server.Close()
	q := newQOJTestFetcher(t, server)

	logs, err := q.FetchSubmitLog(7, "tester", false)
	if err != nil {
		t.Fatalf("FetchSubmitLog returned error: %v", err)
	}
	if len(logs) != 1 || logs[0].SubmitID != "1" || logs[0].RawStatus != "AC" {
		t.Fatalf("logs = %+v, want only submit 1/AC", logs)
	}
}

// 原始抓取非空但全部解析失败，必须返回显式告警错误（SPIDER-04 / SPIDER-16）。
func TestQOJFetchSubmitLogAllBadTimesReturnsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			qojHomeHandler(w, r)
			return
		}
		_, _ = w.Write([]byte(qojPageHTML(
			qojRowHTML("1", "AC", "bad-time") +
				qojRowHTML("2", "WA", "worse-time"),
		)))
	}))
	defer server.Close()
	q := newQOJTestFetcher(t, server)

	if logs, err := q.FetchSubmitLog(7, "tester", false); err == nil {
		t.Fatalf("expected explicit error, got logs=%+v", logs)
	}
}

// 翻页上限 const qojMaxPages=200：页面一直返回新数据也必须停下（SPIDER-05）。
func TestQOJFetchSubmitLogStopsAtMaxPages(t *testing.T) {
	if qojMaxPages != 200 {
		t.Fatalf("qojMaxPages = %d, want 200", qojMaxPages)
	}
	var requests int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			qojHomeHandler(w, r)
			return
		}
		atomic.AddInt32(&requests, 1)
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		next := strconv.Itoa(page + 1)
		_, _ = w.Write([]byte(qojPageHTML(
			qojRowHTML(strconv.Itoa(page), "AC", "2024-01-02 03:04:05") +
				"<a href=\"/submissions?submitter=tester&page=" + next + "\">next</a>",
		)))
	}))
	defer server.Close()
	q := newQOJTestFetcher(t, server)

	logs, err := q.FetchSubmitLog(7, "tester", true)
	if err != nil {
		t.Fatalf("FetchSubmitLog returned error: %v", err)
	}
	if got := atomic.LoadInt32(&requests); got != qojMaxPages {
		t.Fatalf("requests = %d, want %d", got, qojMaxPages)
	}
	if len(logs) != qojMaxPages {
		t.Fatalf("len(logs) = %d, want %d", len(logs), qojMaxPages)
	}
}

// 已见 submitID 无新增即退出：翻页边界重复返回同一批记录时不能死循环（SPIDER-05）。
func TestQOJFetchSubmitLogStopsOnDuplicateSubmitIDs(t *testing.T) {
	var requests int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			qojHomeHandler(w, r)
			return
		}
		atomic.AddInt32(&requests, 1)
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		_, _ = w.Write([]byte(qojPageHTML(
			qojRowHTML("42", "AC", "2024-01-02 03:04:05") +
				"<a href=\"/submissions?submitter=tester&page=" + strconv.Itoa(page+1) + "\">next</a>",
		)))
	}))
	defer server.Close()
	q := newQOJTestFetcher(t, server)

	logs, err := q.FetchSubmitLog(7, "tester", true)
	if err != nil {
		t.Fatalf("FetchSubmitLog returned error: %v", err)
	}
	if got := atomic.LoadInt32(&requests); got != 2 {
		t.Fatalf("requests = %d, want 2 (page 1 + duplicate page 2)", got)
	}
	if len(logs) != 1 {
		t.Fatalf("len(logs) = %d, want 1", len(logs))
	}
}

// 并发 getClient 只触发一次登录网络 IO（singleflight 合并）；密码仍然按 MD5 提交。
func TestQOJGetClientMergesConcurrentLogins(t *testing.T) {
	t.Setenv("QOJ_USERNAME", "bot")
	t.Setenv("QOJ_PASSWORD", "secret")

	var loginCalls int32
	var passwordMu sync.Mutex
	var gotPassword string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			qojHomeHandler(w, r)
			return
		}
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("<script>var _token : \"tok\";</script>"))
			return
		}
		atomic.AddInt32(&loginCalls, 1)
		passwordMu.Lock()
		gotPassword = r.FormValue("password")
		passwordMu.Unlock()
		time.Sleep(20 * time.Millisecond)
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	overrideQOJTestURLs(t, server.URL+"/", server.URL+"/submissions?submitter=%s&page=%d", server.URL+"/login")

	q := &NewQOJ{}
	const goroutines = 8
	errs := make([]error, goroutines)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, errs[index] = q.getClient()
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
	passwordMu.Lock()
	submittedPassword := gotPassword
	passwordMu.Unlock()
	sum := md5.Sum([]byte("secret"))
	if submittedPassword != hex.EncodeToString(sum[:]) {
		t.Fatalf("password form value = %q, want md5(secret)", submittedPassword)
	}
}
