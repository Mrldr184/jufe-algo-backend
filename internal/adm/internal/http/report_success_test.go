package http_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	admapp "jufe-algo/internal/adm/app"
	admhttp "jufe-algo/internal/adm/internal/http"
	"jufe-algo/internal/platform/clock"
	taskapp "jufe-algo/internal/task/app"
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
func (zeroReportSources) ReportTasks(context.Context, taskapp.Actor, time.Time, time.Time) (admapp.TaskReportData, error) {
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
func (zeroReportSources) ReportExport(context.Context, time.Time, time.Time) (admapp.ExportReportData, error) {
	return admapp.ExportReportData{}, nil
}
func (zeroReportSources) ReportOperations(context.Context, time.Time, time.Time) (admapp.OpsReportData, error) {
	return admapp.OpsReportData{}, nil
}

type zeroTx struct{}

func (zeroTx) WithTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

type actorCaptureSources struct {
	zeroReportSources
	actor taskapp.Actor
}

func (s *actorCaptureSources) ReportTasks(_ context.Context, actor taskapp.Actor, _, _ time.Time) (admapp.TaskReportData, error) {
	s.actor = actor
	return admapp.TaskReportData{}, nil
}

func TestGetPeriodReportAdminSuccessAndNoStore(t *testing.T) {
	userID := "admin-report"
	users := &fakeUsers{summaries: map[string]admapp.UserSummary{userID: {ID: userID, Username: "report_admin", Name: "管理员", Role: "ADMIN"}}}
	sources := admapp.PeriodReportSources{IAM: zeroReportSources{}, ORG: zeroReportSources{}, Team: zeroReportSources{}, Task: zeroReportSources{},
		OJD: zeroReportSources{}, OJI: zeroReportSources{}, Culture: zeroReportSources{}, Content: zeroReportSources{}, Export: zeroReportSources{}, Ops: zeroReportSources{}}
	capture := &actorCaptureSources{}
	sources.Task = capture
	svc := admapp.NewPeriodReportService(clock.NewFixed(fixedNow), zeroTx{}, sources, nil)
	h := admhttp.NewPrivateHandler(nil, nil, users, &fakeSessions{id: userID}, clock.NewFixed(fixedNow), nil, svc)
	response, err := h.GetPeriodReport(context.Background(), reportRequest())
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := response.VisitGetPeriodReportResponse(rec); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status=%d header=%v", rec.Code, rec.Header())
	}
	if !strings.Contains(rec.Body.String(), `"period":"WEEK"`) || !strings.Contains(rec.Body.String(), `"sections":[`) {
		t.Fatalf("body=%s", rec.Body.String())
	}
	if capture.actor.ID != userID || capture.actor.Role != "ADMIN" || capture.actor.Name != "管理员" {
		t.Fatalf("TASK actor = %+v, want real authorized admin", capture.actor)
	}
}

func TestGetPeriodReportAllowsStaffRoles(t *testing.T) {
	for _, role := range []string{"ADMIN", "ASSISTANT", "TEACHER"} {
		t.Run(role, func(t *testing.T) {
			userID := "staff-report-" + role
			users := &fakeUsers{summaries: map[string]admapp.UserSummary{userID: {ID: userID, Username: "report_staff", Name: "内容管理员", Role: role}}}
			sources := admapp.PeriodReportSources{IAM: zeroReportSources{}, ORG: zeroReportSources{}, Team: zeroReportSources{}, Task: zeroReportSources{},
				OJD: zeroReportSources{}, OJI: zeroReportSources{}, Culture: zeroReportSources{}, Content: zeroReportSources{}, Export: zeroReportSources{}, Ops: zeroReportSources{}}
			svc := admapp.NewPeriodReportService(clock.NewFixed(fixedNow), zeroTx{}, sources, nil)
			h := admhttp.NewPrivateHandler(nil, nil, users, &fakeSessions{id: userID}, clock.NewFixed(fixedNow), nil, svc)
			response, err := h.GetPeriodReport(context.Background(), reportRequest())
			if err != nil {
				t.Fatalf("%s: %v", role, err)
			}
			rec := httptest.NewRecorder()
			if err := response.VisitGetPeriodReportResponse(rec); err != nil {
				t.Fatal(err)
			}
			if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s: status=%d header=%v", role, rec.Code, rec.Header())
			}
			body := rec.Body.String()
			if !strings.Contains(body, `"comment":`) || strings.Contains(body, `"note":`) || strings.Contains(body, `"notes":`) {
				t.Fatalf("%s: body does not use the comment contract: %s", role, body)
			}
		})
	}
}
