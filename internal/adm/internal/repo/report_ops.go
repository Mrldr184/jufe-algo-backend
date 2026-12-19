package repo

import (
	"context"
	"fmt"
	"time"

	admapp "jufe-algo/internal/adm/app"
	admrepo "jufe-algo/internal/adm/internal/repo/db"
)

type ReportOperationsRepo struct {
	src func(context.Context) admrepo.DBTX
}

func NewReportOperationsRepo(src func(context.Context) admrepo.DBTX) *ReportOperationsRepo {
	if src == nil {
		panic("adm repo: nil query source")
	}
	return &ReportOperationsRepo{src: src}
}

func (r *ReportOperationsRepo) ReportOperations(ctx context.Context, from, to time.Time) (admapp.OpsReportData, error) {
	q := admrepo.New(r.src(ctx))
	totals, err := q.ReportOperationTotals(ctx, admrepo.ReportOperationTotalsParams{FromAt: from, ToAt: to})
	if err != nil {
		return admapp.OpsReportData{}, fmt.Errorf("adm report operation totals: %w", err)
	}
	rows, err := q.ReportOperationActions(ctx, admrepo.ReportOperationActionsParams{FromAt: from, ToAt: to})
	if err != nil {
		return admapp.OpsReportData{}, fmt.Errorf("adm report operation actions: %w", err)
	}
	out := admapp.OpsReportData{Total: totals.Total, Actors: totals.Actors, Actions: make([]admapp.OpsActionReport, 0, len(rows))}
	for _, row := range rows {
		out.Actions = append(out.Actions, admapp.OpsActionReport{Action: row.Action, Value: row.Value})
	}
	return out, nil
}
