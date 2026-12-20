package http_test

import (
	"context"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
)

func reportRequest() privateapi.GetPeriodReportRequestObject {
	return privateapi.GetPeriodReportRequestObject{Params: privateapi.GetPeriodReportParams{Period: "WEEK"}}
}

func TestGetPeriodReportDeniesStudent(t *testing.T) {
	f := newFixture("student-1", "STUDENT")
	_, err := f.handler.GetPeriodReport(context.Background(), reportRequest())
	requireProblemStatus(t, err, 403)
}

func TestGetPeriodReportUnwiredIsUnavailableForAdmin(t *testing.T) {
	f, ctx := newAdminFixture()
	_, err := f.handler.GetPeriodReport(ctx, reportRequest())
	requireProblemStatus(t, err, 503)
}
