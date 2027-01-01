package httpkit_test

import (
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

func TestRequireBody(t *testing.T) {
	type payload struct{ Name string }
	var absent *payload
	err := httpkit.RequireBody(absent)
	if err == nil {
		t.Fatal("nil body must be rejected")
	}
	boundary := problem.AsError(err)
	if boundary == nil || boundary.Status != 400 || boundary.Code != problem.InvalidArgument ||
		boundary.Detail != "请求体缺失。" {
		t.Fatalf("nil body error = %+v, want 400/INVALID_ARGUMENT/请求体缺失。", boundary)
	}
	if err := httpkit.RequireBody(&payload{Name: "ok"}); err != nil {
		t.Fatalf("present body rejected: %v", err)
	}

	custom := problem.AsError(httpkit.RequireBodyDetail(absent, "请求体不能为空。"))
	if custom == nil || custom.Status != 400 || custom.Code != problem.InvalidArgument ||
		custom.Detail != "请求体不能为空。" {
		t.Fatalf("custom detail error = %+v, want 400/INVALID_ARGUMENT/请求体不能为空。", custom)
	}
	if err := httpkit.RequireBodyDetail(&payload{}, "请求体不能为空。"); err != nil {
		t.Fatalf("present body rejected by detail variant: %v", err)
	}
}

func TestMustUUID(t *testing.T) {
	want := uuid.MustParse("0192f0c4-7a3b-7c4d-8e9f-000000000001")
	if got := httpkit.MustUUID(want.String()); got != want {
		t.Fatalf("MustUUID(valid) = %s, want %s", got, want)
	}
	for _, raw := range []string{"", "not-a-uuid", "0192f0c4-7a3b-7c4d-8e9f-00000000000"} {
		if got := httpkit.MustUUID(raw); got != uuid.Nil {
			t.Fatalf("MustUUID(%q) = %s, want uuid.Nil", raw, got)
		}
	}
}

func TestValueDerefHelpers(t *testing.T) {
	empty, value := "", "hello"
	if got := httpkit.StrOr(nil); got != "" {
		t.Fatalf("StrOr(nil) = %q", got)
	}
	if got := httpkit.StrOr(&empty); got != "" {
		t.Fatalf("StrOr(empty) = %q", got)
	}
	if got := httpkit.StrOr(&value); got != "hello" {
		t.Fatalf("StrOr(value) = %q", got)
	}

	spaced := "  张三  "
	if got := httpkit.TrimmedStrOr(nil); got != "" {
		t.Fatalf("TrimmedStrOr(nil) = %q", got)
	}
	if got := httpkit.TrimmedStrOr(&spaced); got != "张三" {
		t.Fatalf("TrimmedStrOr(spaced) = %q", got)
	}

	zero, negative, positive := 0, -3, 42
	if got := httpkit.IntOr(nil); got != 0 {
		t.Fatalf("IntOr(nil) = %d", got)
	}
	if got := httpkit.IntOr(&zero); got != 0 {
		t.Fatalf("IntOr(0) = %d", got)
	}
	if got := httpkit.IntOr(&negative); got != -3 {
		t.Fatalf("IntOr(-3) = %d", got)
	}
	if got := httpkit.IntOr(&positive); got != 42 {
		t.Fatalf("IntOr(42) = %d", got)
	}

	truth, falsity := true, false
	if httpkit.BoolOr(nil) {
		t.Fatal("BoolOr(nil) must be false")
	}
	if httpkit.BoolOr(&falsity) {
		t.Fatal("BoolOr(false) must be false")
	}
	if !httpkit.BoolOr(&truth) {
		t.Fatal("BoolOr(true) must be true")
	}
}

func TestOptionalString(t *testing.T) {
	if got := httpkit.OptionalString(""); got != nil {
		t.Fatalf("OptionalString(empty) = %q, want nil", *got)
	}
	got := httpkit.OptionalString("x")
	if got == nil || *got != "x" {
		t.Fatalf("OptionalString(x) = %v, want pointer to x", got)
	}
}
