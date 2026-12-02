package platform

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// 测试用 URL 覆盖：牛客抓取页改为 httptest，避免联网。
func overrideNowCoderTestURLs(t *testing.T, server *httptest.Server) {
	t.Helper()
	oldProfile := nowCoderProfileURLFormat
	nowCoderProfileURLFormat = server.URL + "/profile/%s?page=%d"
	t.Cleanup(func() { nowCoderProfileURLFormat = oldProfile })
}

func nowCoderRowHTML(runID, problemID, title, result, submitTime string) string {
	return "<tr><td>" + runID + "</td><td><a href=\"/acm/problem/" + problemID + "\">" + title +
		"</a></td><td>" + result + "</td><td>100</td><td>1</td><td>2</td><td>3</td><td>C++</td><td>" +
		submitTime + "</td></tr>"
}

func nowCoderPageHTML(rows string) string {
	return "<html><body><table class=\"table-hover\"><tbody>" + rows + "</tbody></table></body></html>"
}

// 单行时间解析失败只跳过该行并继续，不能丢整批（SPIDER-04）。
func TestNowCoderFetchSubmitLogSkipsBadTimeRow(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(nowCoderPageHTML(
			nowCoderRowHTML("1001", "101", "A+B", "答案正确", "2024-01-02 03:04:05") +
				nowCoderRowHTML("1002", "102", "C+D", "答案错误", "not-a-time"),
		)))
	}))
	defer server.Close()
	overrideNowCoderTestURLs(t, server)

	logs, err := NewNowCoder{}.FetchSubmitLog(7, "tester", false)
	if err != nil {
		t.Fatalf("FetchSubmitLog returned error: %v", err)
	}
	if len(logs) != 1 || logs[0].SubmitID != "1001" || logs[0].RawStatus != "答案正确" {
		t.Fatalf("logs = %+v, want only run 1001", logs)
	}
}

// 原始抓取非空但全部解析失败，必须返回显式告警错误（SPIDER-04 / SPIDER-16）。
func TestNowCoderFetchSubmitLogAllBadTimesReturnsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(nowCoderPageHTML(
			nowCoderRowHTML("1001", "101", "A+B", "答案正确", "bad-time") +
				nowCoderRowHTML("1002", "102", "C+D", "答案错误", "worse-time"),
		)))
	}))
	defer server.Close()
	overrideNowCoderTestURLs(t, server)

	if logs, err := (NewNowCoder{}).FetchSubmitLog(7, "tester", false); err == nil {
		t.Fatalf("expected explicit error, got logs=%+v", logs)
	}
}
