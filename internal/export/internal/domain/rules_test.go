package domain_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/platform/problem"
)

func ptrTime(t time.Time) *time.Time { return &t }

func problemStatus(t *testing.T, err error) int {
	t.Helper()
	boundary := problem.AsError(err)
	if boundary == nil {
		t.Fatalf("error %v is not a boundary problem", err)
	}
	return boundary.Status
}

func TestValidateCreate(t *testing.T) {
	classID := uuid.New()
	cases := []struct {
		name   string
		in     domain.CreateInput
		status int // 0 = accepted
	}{
		{"user ok", domain.CreateInput{TargetType: domain.TargetUser, Format: domain.FormatCSV}, 0},
		{"user with id ok", domain.CreateInput{TargetType: domain.TargetUser, TargetID: &classID, Format: domain.FormatTXT}, 0},
		{"new target type", domain.CreateInput{TargetType: "OTHER", Format: domain.FormatCSV}, 400},
		{"bad format", domain.CreateInput{TargetType: domain.TargetUser, Format: "XLSX"}, 400},
		{"class without id", domain.CreateInput{TargetType: domain.TargetClass, Format: domain.FormatCSV}, 422},
		{"team without id", domain.CreateInput{TargetType: domain.TargetTeam, Format: domain.FormatCSV}, 422},
		{"task with id", domain.CreateInput{TargetType: domain.TargetTask, TargetID: &classID, Format: domain.FormatCSV}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := domain.ValidateCreate(tc.in)
			if tc.status == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if got := problemStatus(t, err); got != tc.status {
				t.Fatalf("status = %d, want %d", got, tc.status)
			}
		})
	}
}

func TestNormalizeOptions(t *testing.T) {
	from := time.Date(2026, 1, 2, 8, 0, 0, 0, time.FixedZone("CST", 8*3600))
	to := from.Add(24 * time.Hour)

	normalized, err := domain.NormalizeOptions(true, &from, &to, []string{"atcoder", "CODEFORCES"})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if !normalized.OnlyAC {
		t.Fatal("only_ac lost")
	}
	if got := normalized.Platforms; len(got) != 2 || got[0] != "ATCODER" || got[1] != "CODEFORCES" {
		t.Fatalf("platforms = %v, want sorted canonical [ATCODER CODEFORCES]", got)
	}
	if normalized.From == nil || normalized.From.Hour() != 0 || normalized.From.Location() != time.UTC {
		t.Fatalf("from_at must be normalized to UTC, got %v", normalized.From)
	}

	cases := []struct {
		name      string
		from, to  *time.Time
		platforms []string
		status    int
	}{
		{"nil platforms means all", nil, nil, nil, 0},
		{"empty platforms is empty scope", nil, nil, []string{}, 422},
		{"unknown platform", nil, nil, []string{"VJUDGE"}, 400},
		{"duplicate platform", nil, nil, []string{"QOJ", "qoj"}, 400},
		{"range inverted", &to, &from, nil, 422},
		{"range equal", &from, &from, nil, 422},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := domain.NormalizeOptions(false, tc.from, tc.to, tc.platforms)
			if tc.status == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if got := problemStatus(t, err); got != tc.status {
				t.Fatalf("status = %d, want %d", got, tc.status)
			}
		})
	}
}

func TestPackageFormatAndFormatMapping(t *testing.T) {
	if got := domain.PackageFormatFor(domain.TargetUser); got != domain.PackageSingleFile {
		t.Fatalf("USER package = %s", got)
	}
	for _, target := range []domain.TargetType{domain.TargetClass, domain.TargetTeam, domain.TargetTask} {
		if got := domain.PackageFormatFor(target); got != domain.PackageZip {
			t.Fatalf("%s package = %s, want ZIP", target, got)
		}
	}
	if domain.FormatCSV.Extension() != "csv" || domain.FormatTXT.Extension() != "txt" {
		t.Fatal("extension mapping drifted")
	}
	if domain.FormatCSV.ContentType() != "text/csv; charset=utf-8" {
		t.Fatalf("csv content type = %q", domain.FormatCSV.ContentType())
	}
	if got := domain.PackageZip.ContentType(domain.FormatTXT); got != "application/zip" {
		t.Fatalf("zip content type = %q", got)
	}
}

func TestMembersAndRowsLimits(t *testing.T) {
	if err := domain.CheckStudents(0); err == nil || problemStatus(t, err) != 422 {
		t.Fatalf("zero members must be 422, got %v", err)
	}
	if err := domain.CheckStudents(domain.MaxStudents); err != nil {
		t.Fatalf("%d members must pass: %v", domain.MaxStudents, err)
	}
	if err := domain.CheckStudents(domain.MaxStudents + 1); err == nil || problemStatus(t, err) != 422 {
		t.Fatalf("over limit must be 422, got %v", err)
	}
	if err := domain.CheckRows(domain.MaxRows); err != nil {
		t.Fatalf("%d rows must pass: %v", domain.MaxRows, err)
	}
	if err := domain.CheckRows(domain.MaxRows + 1); err == nil || problemStatus(t, err) != 422 {
		t.Fatalf("over rows must be 422, got %v", err)
	}
}

func TestEnsureSupportedTarget(t *testing.T) {
	for _, target := range []domain.TargetType{
		domain.TargetUser, domain.TargetClass, domain.TargetTeam, domain.TargetTask,
	} {
		if err := domain.EnsureSupportedTarget(target); err != nil {
			t.Fatalf("%s should be supported: %v", target, err)
		}
	}
	// Unknown values keep the historical worker fallback (UNSUPPORTED_TARGET).
	err := domain.EnsureSupportedTarget("OTHER")
	if err == nil || problemStatus(t, err) != 422 {
		t.Fatalf("unknown target error = %v, want 422 rule error", err)
	}
	if kind := domain.FailureKindOf(err); kind != domain.FailureTargetUnavailable {
		t.Fatalf("unknown target failure kind = %s, want %s", kind, domain.FailureTargetUnavailable)
	}
	if kind := domain.FailureKindOf(domain.ErrTargetGone()); kind != domain.FailureTargetGone {
		t.Fatalf("target gone failure kind = %s, want %s", kind, domain.FailureTargetGone)
	}
}

func TestErrRateLimitCarriesRetryAfter(t *testing.T) {
	err := domain.ErrRateLimit(2 * time.Minute)
	boundary := problem.AsError(err)
	if boundary == nil || boundary.Code != problem.RateLimited || boundary.Status != 429 {
		t.Fatalf("unexpected rate limit error: %#v", err)
	}
	if got := boundary.Metadata["retry_after_seconds"]; got != 120 {
		t.Fatalf("retry_after_seconds = %v, want 120", got)
	}
}
