package http

// GET /api/users/{id}/statistics/overview: the home-page overview projection.

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/httpkit"
)

// GetUserStatisticsOverview implements GET /api/users/{id}/statistics/overview.
func (h *Handler) GetUserStatisticsOverview(ctx context.Context, request privateapi.GetUserStatisticsOverviewRequestObject) (privateapi.GetUserStatisticsOverviewResponseObject, error) {
	principal, err := requestPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	overview, err := h.statistics.Overview(ctx, principal, request.Id.String())
	if err != nil {
		return nil, err
	}
	return privateapi.GetUserStatisticsOverview200JSONResponse(mapStatisticsOverview(overview)), nil
}

func mapStatisticsOverview(o app.StatisticsOverview) privateapi.UserStatisticsOverview {
	return privateapi.UserStatisticsOverview{
		UserId: httpkit.MustUUID(o.UserID), CareerAcSubmits: int(o.CareerACSubmits),
		CareerSolvedProblems: int(o.CareerSolvedProblems), TodayAcSubmits: int(o.TodayACSubmits),
		Year: mapPeriodComparison(o.Year), Month: mapPeriodComparison(o.Month),
		Week: mapPeriodComparison(o.Week), Submits: mapOverviewSubmits(o.Submits),
		Availability: mapStatisticsAvailability(o.Availability),
	}
}

func mapPeriodComparison(p app.PeriodComparison) privateapi.StatisticsPeriodComparison {
	item := privateapi.StatisticsPeriodComparison{
		AcSubmits: int(p.ACSubmits), PreviousAcSubmits: int(p.PreviousACSubmits),
		Delta: int(p.Delta), Direction: privateapi.StatisticsChangeDirection(p.Direction),
	}
	if p.DeltaPercent != nil {
		value := float32(*p.DeltaPercent)
		item.DeltaPercent = &value
	}
	return item
}

func mapOverviewSubmits(s app.StatisticsOverviewSubmits) privateapi.StatisticsOverviewSubmits {
	return privateapi.StatisticsOverviewSubmits{
		Career: int(s.Career), Today: int(s.Today),
		Year: mapSubmitComparison(s.Year), Month: mapSubmitComparison(s.Month),
		Week: mapSubmitComparison(s.Week),
	}
}

func mapSubmitComparison(p app.SubmitComparison) privateapi.StatisticsSubmitPeriodComparison {
	item := privateapi.StatisticsSubmitPeriodComparison{
		Submits: int(p.Submits), PreviousSubmits: int(p.PreviousSubmits),
		Delta: int(p.Delta), Direction: privateapi.StatisticsChangeDirection(p.Direction),
	}
	if p.DeltaPercent != nil {
		value := float32(*p.DeltaPercent)
		item.DeltaPercent = &value
	}
	return item
}
