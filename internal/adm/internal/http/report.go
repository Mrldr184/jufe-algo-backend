package http

// GetPeriodReport adapts the strict HTTP contract to the staff report use case.

import (
	"context"
	"encoding/json"
	"net/http"

	privateapi "jufe-algo/api/gen/go/private"
	admapp "jufe-algo/internal/adm/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	taskapp "jufe-algo/internal/task/app"
)

// GetPeriodReport implements GET /api/admin/period-reports.
func (h *PrivateHandler) GetPeriodReport(ctx context.Context, request privateapi.GetPeriodReportRequestObject) (privateapi.GetPeriodReportResponseObject, error) {
	actor, err := h.authorize(ctx, authz.PeriodReportRead)
	if err != nil {
		return nil, err
	}
	if h.reports == nil {
		return nil, problem.ErrUnavailable("周期报告服务未接线。")
	}
	input := admapp.PeriodReportInput{Period: string(request.Params.Period), Actor: taskapp.Actor{
		ID: actor.ID, Name: actor.Name, Role: authz.Role(actor.Role), RequestID: actor.RequestID,
	}}
	if request.Params.Anchor != nil {
		anchor := request.Params.Anchor.Time.Format("2006-01-02")
		input.Anchor = &anchor
	}
	report, err := h.reports.Generate(ctx, input)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	var out privateapi.PeriodReport
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	if out.Notes == nil {
		out.Notes = []string{}
	}
	return periodReportNoStoreResponse{GetPeriodReport200JSONResponse: privateapi.GetPeriodReport200JSONResponse(out)}, nil
}

// periodReportNoStoreResponse attaches the private, per-response cache policy before the generated JSON visitor.
type periodReportNoStoreResponse struct {
	privateapi.GetPeriodReport200JSONResponse
}

func (r periodReportNoStoreResponse) VisitGetPeriodReportResponse(w http.ResponseWriter) error {
	w.Header().Set("Cache-Control", "no-store")
	return r.GetPeriodReport200JSONResponse.VisitGetPeriodReportResponse(w)
}
