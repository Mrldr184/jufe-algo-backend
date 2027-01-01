package http

import (
	"context"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

func TestHandlersRejectMissingBodyAndBadLimit(t *testing.T) {
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{
		UserID: "0192f0c4-7a3b-7c4d-8e9f-000000000001", Role: authz.RoleAdmin,
	})
	h := &PrivateHandler{}
	bodyCalls := []struct {
		name string
		call func() error
	}{
		{"PostTask", func() error {
			_, err := h.PostTask(ctx, privateapi.PostTaskRequestObject{})
			return err
		}},
		{"PatchTask", func() error {
			_, err := h.PatchTask(ctx, privateapi.PatchTaskRequestObject{})
			return err
		}},
		{"PostTaskCheck", func() error {
			_, err := h.PostTaskCheck(ctx, privateapi.PostTaskCheckRequestObject{})
			return err
		}},
	}
	for _, tc := range bodyCalls {
		payload := problem.FromError(tc.call())
		if payload.Status != 400 || payload.Code != problem.InvalidArgument || payload.Detail != "请求体缺失。" {
			t.Fatalf("%s missing body = %d/%s/%q, want 400/INVALID_ARGUMENT", tc.name,
				payload.Status, payload.Code, payload.Detail)
		}
	}

	zero := 0
	_, err := h.GetTasks(ctx, privateapi.GetTasksRequestObject{
		Params: privateapi.GetTasksParams{Limit: &zero},
	})
	limitPayload := problem.FromError(err)
	if limitPayload.Status != 400 || limitPayload.Code != problem.InvalidArgument ||
		limitPayload.Detail != "每页数量需在 1 到 100 之间。" {
		t.Fatalf("limit=0 error = %d/%s/%q, want 400/INVALID_ARGUMENT",
			limitPayload.Status, limitPayload.Code, limitPayload.Detail)
	}

	_, err = h.PostTask(context.Background(), privateapi.PostTaskRequestObject{})
	authPayload := problem.FromError(err)
	if authPayload.Status != 401 || authPayload.Code != problem.Unauthenticated {
		t.Fatalf("missing principal = %d/%s, want 401/UNAUTHENTICATED before body check",
			authPayload.Status, authPayload.Code)
	}
}
