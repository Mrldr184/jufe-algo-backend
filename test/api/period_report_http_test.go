package api_test

// 真 PG + 真二进制：管理员周期报告的权限矩阵、参数校验与契约。
// 未设置 JUFE_TEST_POSTGRES_DSN 时按测试协议 skip（不等于通过）。

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"jufe-algo/test/contractkit"
	"jufe-algo/test/testutil"
)

func TestPeriodReportHTTPPermissions(t *testing.T) {
	testutil.RequirePostgres(t, "周期报告权限")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)
	resp, body := st.do(t, http.MethodGet, "/api/admin/period-reports?period=WEEK", nil, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ADMIN = %d, want 200; body=%s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control=%q, want no-store", got)
	}
	spec, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("load OpenAPI: %v", err)
	}
	contractkit.AssertResponse(t, spec, "getPeriodReport", http.StatusOK, resp.Header, body)
	var week struct {
		Period   string `json:"period"`
		Sections []struct {
			Key string `json:"key"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(body, &week); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if week.Period != "WEEK" || len(week.Sections) != 32 {
		t.Fatalf("week report period=%s sections=%d, want WEEK/32", week.Period, len(week.Sections))
	}
	for _, section := range week.Sections {
		if section.Key == "submit_weekday_distribution" {
			t.Fatal("weekly report must omit weekday distribution")
		}
	}
	resp, body = st.do(t, http.MethodGet, "/api/admin/period-reports?period=MONTH", nil, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ADMIN MONTH = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var month struct {
		Sections []struct {
			Key string `json:"key"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(body, &month); err != nil {
		t.Fatalf("decode month report: %v", err)
	}
	if len(month.Sections) != 33 {
		t.Fatalf("month sections=%d, want 33", len(month.Sections))
	}
	contractkit.AssertResponse(t, spec, "getPeriodReport", http.StatusOK, resp.Header, body)
	for _, fixture := range []struct {
		username, name, role string
		want                 int
	}{
		{"t16_perm_student", "周期学生", "STUDENT", http.StatusForbidden},
		{"t16_perm_teacher", "周期教师", "TEACHER", http.StatusOK},
		{"t16_perm_assistant", "周期助教", "ASSISTANT", http.StatusOK},
	} {
		seedLoginUser(t, dsn, fixture.username, fixture.name, fixture.role, "ACTIVE", nil)
		client, csrf := loginInto(t, st, fixture.username)
		resp, body = client.do(t, http.MethodGet, "/api/admin/period-reports?period=WEEK", nil, csrf)
		if fixture.want == http.StatusOK {
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s = %d, want 200; body=%s", fixture.role, resp.StatusCode, body)
			}
			if got := resp.Header.Get("Cache-Control"); got != "no-store" {
				t.Fatalf("%s Cache-Control=%q, want no-store", fixture.role, got)
			}
			contractkit.AssertResponse(t, spec, "getPeriodReport", http.StatusOK, resp.Header, body)
			var staffWeek struct {
				Sections []struct {
					Key     string `json:"key"`
					Comment string `json:"comment"`
				} `json:"sections"`
			}
			if err := json.Unmarshal(body, &staffWeek); err != nil {
				t.Fatalf("%s decode report: %v", fixture.role, err)
			}
			if len(staffWeek.Sections) != 32 {
				t.Fatalf("%s sections=%d, want 32", fixture.role, len(staffWeek.Sections))
			}
			for _, section := range staffWeek.Sections {
				if strings.TrimSpace(section.Comment) == "" {
					t.Fatalf("%s section %s lacks comment", fixture.role, section.Key)
				}
			}
			if strings.Contains(string(body), `"note":`) || strings.Contains(string(body), `"notes":`) {
				t.Fatalf("%s response still exposes removed note fields", fixture.role)
			}
			continue
		}
		requireProblemCode(t, resp, body, http.StatusForbidden, "PERMISSION_DENIED", fixture.role+" GET period report")
		if err := contractkit.CheckProblem(spec, "getPeriodReport", http.StatusForbidden, resp.Header, body, "PERMISSION_DENIED"); err != nil {
			t.Errorf("%s 403 body violates the problem contract: %v", fixture.role, err)
		}
	}
	resp, body = freshClient(t, st).do(t, http.MethodGet, "/api/admin/period-reports?period=WEEK", nil, "")
	requireProblemCode(t, resp, body, http.StatusUnauthorized, "UNAUTHENTICATED", "anonymous GET period report")
	if err := contractkit.CheckProblem(spec, "getPeriodReport", http.StatusUnauthorized, resp.Header, body, "UNAUTHENTICATED"); err != nil {
		t.Errorf("anonymous 401 body violates the problem contract: %v", err)
	}
}

func TestPeriodReportHTTPInputValidation(t *testing.T) {
	testutil.RequirePostgres(t, "管理员周期报告参数校验")
	st, _ := startServer(t)
	csrf := st.unlockAdmin(t)
	for _, path := range []string{
		"/api/admin/period-reports",
		"/api/admin/period-reports?period=YEAR",
		"/api/admin/period-reports?period=week",
		"/api/admin/period-reports?period=WEEK&anchor=2026-13-40",
		"/api/admin/period-reports?period=WEEK&anchor=not-a-date",
	} {
		resp, body := st.do(t, http.MethodGet, path, nil, csrf)
		requireProblemCode(t, resp, body, http.StatusBadRequest, "INVALID_ARGUMENT", path)
	}
}
