package http

import (
	"context"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/problem"
)

func TestWriteHandlersCheckBodyBeforeAuthorization(t *testing.T) {
	h := &PrivateHandler{}
	ctx := context.Background()
	calls := []struct {
		name string
		call func() error
	}{
		{"PostClassMerge", func() error {
			_, err := h.PostClassMerge(ctx, privateapi.PostClassMergeRequestObject{})
			return err
		}},
		{"PostClass", func() error {
			_, err := h.PostClass(ctx, privateapi.PostClassRequestObject{})
			return err
		}},
		{"PatchClass", func() error {
			_, err := h.PatchClass(ctx, privateapi.PatchClassRequestObject{})
			return err
		}},
		{"PostRosterStudent", func() error {
			_, err := h.PostRosterStudent(ctx, privateapi.PostRosterStudentRequestObject{})
			return err
		}},
		{"PutRosterStudent", func() error {
			_, err := h.PutRosterStudent(ctx, privateapi.PutRosterStudentRequestObject{})
			return err
		}},
		{"PostRosterClear", func() error {
			_, err := h.PostRosterClear(ctx, privateapi.PostRosterClearRequestObject{})
			return err
		}},
		{"PostRosterImport", func() error {
			_, err := h.PostRosterImport(ctx, privateapi.PostRosterImportRequestObject{})
			return err
		}},
	}
	for _, tc := range calls {
		payload := problem.FromError(tc.call())
		if payload.Status != 400 || payload.Code != problem.InvalidArgument || payload.Detail != "请求体缺失。" {
			t.Fatalf("%s missing body = %d/%s/%q, want 400/INVALID_ARGUMENT",
				tc.name, payload.Status, payload.Code, payload.Detail)
		}
	}
}
