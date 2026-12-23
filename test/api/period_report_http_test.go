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
	if week.Period != "WEEK" || len(week.Sections) != 30 {
		t.Fatalf("week report period=%s sections=%d, want WEEK/30", week.Period, len(week.Sections))
	}
	requirePeriodReportCompatPlaceholders(t, "ADMIN WEEK", body, 30)
	weekKeys := map[string]bool{}
	for _, section := range week.Sections {
		weekKeys[section.Key] = true
		if section.Key == "submit_weekday_distribution" {
			t.Fatal("weekly report must omit weekday distribution")
		}
	}
	for _, removed := range []string{"classes", "export_activity", "ops_actions", "source_health"} {
		if weekKeys[removed] {
			t.Fatalf("weekly report must omit %s", removed)
		}
	}
	for _, want := range []string{"admin_classes", "elective_classes"} {
		if !weekKeys[want] {
			t.Fatalf("weekly report must include %s", want)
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
	if len(month.Sections) != 31 {
		t.Fatalf("month sections=%d, want 31", len(month.Sections))
	}
	contractkit.AssertResponse(t, spec, "getPeriodReport", http.StatusOK, resp.Header, body)
	requirePeriodReportCompatPlaceholders(t, "ADMIN MONTH", body, 31)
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
			requirePeriodReportCompatPlaceholders(t, fixture.role+" WEEK", body, 30)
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

// requirePeriodReportCompatPlaceholders locks the deprecated wire placeholders:
// top-level notes is always [] and every section note is always null, while
// comment stays the non-empty display copy and old clients can still decode.
func requirePeriodReportCompatPlaceholders(t *testing.T, label string, body []byte, wantSections int) {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("%s: decode report: %v", label, err)
	}
	notes, ok := raw["notes"]
	if !ok || strings.TrimSpace(string(notes)) != "[]" {
		t.Fatalf("%s: notes=%q (present=%v), want exact []", label, string(notes), ok)
	}
	var sections []map[string]json.RawMessage
	if err := json.Unmarshal(raw["sections"], &sections); err != nil {
		t.Fatalf("%s: decode sections: %v", label, err)
	}
	if len(sections) != wantSections {
		t.Fatalf("%s: sections=%d, want %d", label, len(sections), wantSections)
	}
	for i, section := range sections {
		note, ok := section["note"]
		if !ok || strings.TrimSpace(string(note)) != "null" {
			t.Fatalf("%s: section %d note=%q (present=%v), want exact null", label, i, string(note), ok)
		}
		var comment string
		if err := json.Unmarshal(section["comment"], &comment); err != nil || strings.TrimSpace(comment) == "" {
			t.Fatalf("%s: section %d comment=%q err=%v, want non-empty", label, i, comment, err)
		}
	}
	var legacy struct {
		Notes    []string `json:"notes"`
		Sections []struct {
			Note *string `json:"note"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(body, &legacy); err != nil {
		t.Fatalf("%s: legacy client cannot parse report: %v", label, err)
	}
	if legacy.Notes == nil || len(legacy.Notes) != 0 {
		t.Fatalf("%s: legacy notes=%#v, want non-nil empty slice", label, legacy.Notes)
	}
	if len(legacy.Sections) != wantSections {
		t.Fatalf("%s: legacy sections=%d, want %d", label, len(legacy.Sections), wantSections)
	}
	for i, section := range legacy.Sections {
		if section.Note != nil {
			t.Fatalf("%s: legacy section %d note=%q, want null", label, i, *section.Note)
		}
	}
}
