package http_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	privateapi "jufe-algo/api/gen/go/private"
	admapp "jufe-algo/internal/adm/app"
	admhttp "jufe-algo/internal/adm/internal/http"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
)

type zeroReportSources struct{}

func (zeroReportSources) ReportStructure(context.Context, time.Time, time.Time) (admapp.IAMReportData, error) {
	return admapp.IAMReportData{}, nil
}
func (zeroReportSources) EligibleUserIDs(context.Context) ([]string, error) { return nil, nil }
func (zeroReportSources) ReportOrganization(context.Context, time.Time, time.Time) (admapp.ORGReportData, error) {
	return admapp.ORGReportData{}, nil
}
func (zeroReportSources) ReportTeamActivity(context.Context, time.Time, time.Time) (admapp.TeamActivityData, error) {
	return admapp.TeamActivityData{}, nil
}
func (zeroReportSources) ReportTasks(context.Context, authz.Principal, time.Time, time.Time) (admapp.TaskReportData, error) {
	return admapp.TaskReportData{}, nil
}
func (zeroReportSources) ReportActivity(context.Context, time.Time, time.Time) (admapp.OJDReportActivity, error) {
	return admapp.OJDReportActivity{}, nil
}
func (zeroReportSources) ReportRanking(context.Context, time.Time, time.Time) (admapp.OJDReportRanking, error) {
	return admapp.OJDReportRanking{}, nil
}
func (zeroReportSources) ReportClasses(context.Context, time.Time, time.Time) ([]admapp.OJDReportClass, error) {
	return nil, nil
}
func (zeroReportSources) ReportTeams(context.Context, time.Time, time.Time) ([]admapp.OJDReportTeam, error) {
	return nil, nil
}
func (zeroReportSources) ReportContests(context.Context, time.Time, time.Time) ([]admapp.OJDReportContest, error) {
	return nil, nil
}
func (zeroReportSources) ReportAchievements(context.Context, time.Time, time.Time) (admapp.OJDReportAchievements, error) {
	return admapp.OJDReportAchievements{}, nil
}
func (zeroReportSources) ReportOJIState(context.Context, []string, time.Time) (admapp.OJIReportState, error) {
	return admapp.OJIReportState{}, nil
}
func (zeroReportSources) ReportOJIWindow(context.Context, []string, time.Time, time.Time) (admapp.OJIReportWindow, error) {
	return admapp.OJIReportWindow{}, nil
}
func (zeroReportSources) ReportCulture(context.Context, time.Time, time.Time, time.Time) (admapp.CultureReportData, error) {
	return admapp.CultureReportData{}, nil
}
func (zeroReportSources) ReportBulletins(context.Context, time.Time, time.Time) (int64, error) {
	return 0, nil
}

type zeroTx struct{}

func (zeroTx) WithTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

type actorCaptureSources struct {
	zeroReportSources
	actor authz.Principal
}

func (s *actorCaptureSources) ReportTasks(_ context.Context, actor authz.Principal, _, _ time.Time) (admapp.TaskReportData, error) {
	s.actor = actor
	return admapp.TaskReportData{}, nil
}

func emptyReportSources() admapp.PeriodReportSources {
	return admapp.PeriodReportSources{IAM: zeroReportSources{}, ORG: zeroReportSources{}, Team: zeroReportSources{}, Task: zeroReportSources{},
		OJD: zeroReportSources{}, OJI: zeroReportSources{}, Culture: zeroReportSources{}, Content: zeroReportSources{}}
}

func newPeriodReportHandler(sources admapp.PeriodReportSources) *admhttp.PrivateHandler {
	svc := admapp.NewPeriodReportService(clock.NewFixed(fixedNow), zeroTx{}, sources, nil)
	return admhttp.NewPrivateHandler(nil, nil, clock.NewFixed(fixedNow), nil, svc)
}

func renderPeriodReport(t *testing.T, response privateapi.GetPeriodReportResponseObject) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := response.VisitGetPeriodReportResponse(rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestGetPeriodReportSuccess(t *testing.T) {
	t.Run("admin captures actor and no-store", func(t *testing.T) {
		userID := "admin-report"
		sources := emptyReportSources()
		capture := &actorCaptureSources{}
		sources.Task = capture
		h := newPeriodReportHandler(sources)
		response, err := h.GetPeriodReport(callerContextNamed(userID, "ADMIN", "管理员"), reportRequest())
		if err != nil {
			t.Fatal(err)
		}
		rec := renderPeriodReport(t, response)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("status=%d header=%v", rec.Code, rec.Header())
		}
		if !strings.Contains(rec.Body.String(), `"period":"WEEK"`) || !strings.Contains(rec.Body.String(), `"sections":[`) {
			t.Fatalf("body=%s", rec.Body.String())
		}
		if capture.actor.UserID != userID || capture.actor.Role != authz.RoleAdmin || capture.actor.Name != "管理员" {
			t.Fatalf("TASK actor = %+v, want real authorized admin", capture.actor)
		}
	})

	for _, role := range []string{"ADMIN", "ASSISTANT", "TEACHER"} {
		role := role
		t.Run("staff "+role, func(t *testing.T) {
			userID := "staff-report-" + role
			h := newPeriodReportHandler(emptyReportSources())
			response, err := h.GetPeriodReport(callerContextNamed(userID, role, "内容管理员"), reportRequest())
			if err != nil {
				t.Fatalf("%s: %v", role, err)
			}
			rec := renderPeriodReport(t, response)
			if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s: status=%d header=%v", role, rec.Code, rec.Header())
			}
			body := rec.Body.String()
			if !strings.Contains(body, `"comment":`) {
				t.Fatalf("%s: body lacks comment: %s", role, body)
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
				t.Fatalf("%s: decode body: %v", role, err)
			}
			notes, ok := raw["notes"]
			if !ok || strings.TrimSpace(string(notes)) != "[]" {
				t.Fatalf("%s: notes=%q (present=%v), want exact [] for the empty report", role, string(notes), ok)
			}
			var sections []map[string]json.RawMessage
			if err := json.Unmarshal(raw["sections"], &sections); err != nil {
				t.Fatalf("%s: decode sections: %v", role, err)
			}
			if len(sections) != 30 {
				t.Fatalf("%s: sections=%d, want 30", role, len(sections))
			}
			for i, section := range sections {
				note, ok := section["note"]
				if !ok || strings.TrimSpace(string(note)) != "null" {
					t.Fatalf("%s: section %d note=%q (present=%v), want exact null", role, i, string(note), ok)
				}
				var comment string
				if err := json.Unmarshal(section["comment"], &comment); err != nil || strings.TrimSpace(comment) == "" {
					t.Fatalf("%s: section %d comment=%q err=%v, want non-empty", role, i, comment, err)
				}
			}
		})
	}
}
