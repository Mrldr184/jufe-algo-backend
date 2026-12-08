package domain_test

// 同步作业状态机纯规则测试（W3-A2）。不碰数据库、不碰 River。

import (
	"testing"

	"jufe-algo/internal/oji/internal/domain"
)

func TestCanTransitionMatrix(t *testing.T) {
	t.Parallel()
	statuses := []string{
		domain.JobQueued, domain.JobRunning, domain.JobSucceeded, domain.JobFailed, domain.JobExpired,
	}
	allowed := map[string][]string{
		domain.JobQueued:    {domain.JobRunning, domain.JobExpired},
		domain.JobRunning:   {domain.JobSucceeded, domain.JobFailed, domain.JobExpired},
		domain.JobSucceeded: nil,
		domain.JobFailed:    nil,
		domain.JobExpired:   nil,
	}
	for _, from := range statuses {
		for _, to := range statuses {
			want := false
			for _, candidate := range allowed[from] {
				if candidate == to {
					want = true
				}
			}
			if got := domain.CanTransition(from, to); got != want {
				t.Errorf("CanTransition(%s, %s) = %v, want %v", from, to, got, want)
			}
		}
	}
}

func TestCanTransitionRejectsUnknown(t *testing.T) {
	t.Parallel()
	if domain.CanTransition("NOPE", domain.JobRunning) {
		t.Fatal("unknown source status must not transition")
	}
	if domain.CanTransition(domain.JobQueued, "NOPE") {
		t.Fatal("unknown target status must not transition")
	}
}

func TestIsActive(t *testing.T) {
	t.Parallel()
	for _, status := range []string{domain.JobQueued, domain.JobRunning} {
		if !domain.IsActive(status) {
			t.Fatalf("%s must be active", status)
		}
	}
	for _, status := range []string{domain.JobSucceeded, domain.JobFailed, domain.JobExpired, ""} {
		if domain.IsActive(status) {
			t.Fatalf("%s must not be active", status)
		}
	}
}

func TestValidateJobKind(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"CRON", "MANUAL", "BIND", "REBUILD", "cron", " manual "} {
		if err := domain.ValidateJobKind(kind); err != nil {
			t.Errorf("ValidateJobKind(%q) = %v, want nil", kind, err)
		}
	}
	for _, kind := range []string{"", "SYNC", "CRONX"} {
		if err := domain.ValidateJobKind(kind); err == nil {
			t.Errorf("ValidateJobKind(%q) must fail", kind)
		}
	}
}

func TestValidateJobPlatform(t *testing.T) {
	t.Parallel()
	if err := domain.ValidateJobPlatform(nil); err != nil {
		t.Fatalf("nil platform (= all) must be accepted: %v", err)
	}
	platform := "codeforces"
	if err := domain.ValidateJobPlatform(&platform); err != nil {
		t.Fatalf("known platform (lower-case) must be accepted: %v", err)
	}
	unknown := "LUOGU2"
	if err := domain.ValidateJobPlatform(&unknown); err == nil {
		t.Fatal("unknown platform must be rejected")
	}
}

func TestNormalizeHelpers(t *testing.T) {
	t.Parallel()
	if got := domain.NormalizeJobKind(" manual "); got != "MANUAL" {
		t.Fatalf("NormalizeJobKind = %q", got)
	}
	platform := " atcoder "
	if got := domain.NormalizePlatformPtr(&platform); got == nil || *got != "ATCODER" {
		t.Fatalf("NormalizePlatformPtr = %v", got)
	}
	if domain.NormalizePlatformPtr(nil) != nil {
		t.Fatal("nil platform must stay nil")
	}
}
