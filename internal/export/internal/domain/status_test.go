package domain_test

import (
	"testing"
	"time"

	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/platform/problem"
)

func TestTransitions(t *testing.T) {
	legal := [][2]domain.Status{
		{domain.StatusQueued, domain.StatusRunning},
		{domain.StatusRunning, domain.StatusSucceeded},
		{domain.StatusRunning, domain.StatusFailed},
	}
	for _, edge := range legal {
		if !domain.CanTransition(edge[0], edge[1]) {
			t.Fatalf("%s -> %s must be legal", edge[0], edge[1])
		}
	}
	illegal := [][2]domain.Status{
		{domain.StatusQueued, domain.StatusSucceeded},
		{domain.StatusQueued, domain.StatusFailed},
		{domain.StatusSucceeded, domain.StatusRunning},
		{domain.StatusFailed, domain.StatusSucceeded},
		{domain.StatusQueued, domain.StatusQueued},
	}
	for _, edge := range illegal {
		if domain.CanTransition(edge[0], edge[1]) {
			t.Fatalf("%s -> %s must be rejected", edge[0], edge[1])
		}
	}
	if !domain.StatusQueued.InFlight() || !domain.StatusRunning.InFlight() {
		t.Fatal("QUEUED/RUNNING must be in-flight")
	}
	if domain.StatusSucceeded.InFlight() || !domain.StatusSucceeded.Terminal() {
		t.Fatal("SUCCEEDED must be terminal, not in-flight")
	}
}

func TestExpiryAndDownloadable(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	finished := now.Add(-time.Hour)
	expires := domain.ExpiresAt(finished)
	if !expires.Equal(finished.Add(24 * time.Hour)) {
		t.Fatalf("expiry = %v", expires)
	}

	cases := []struct {
		name         string
		status       domain.Status
		expiresAt    *time.Time
		downloadable bool
	}{
		{"succeeded fresh", domain.StatusSucceeded, &expires, true},
		{"succeeded expired", domain.StatusSucceeded, ptrTime(now.Add(-time.Second)), false},
		{"succeeded no expiry", domain.StatusSucceeded, nil, false},
		{"failed", domain.StatusFailed, &expires, false},
		{"running", domain.StatusRunning, nil, false},
	}
	for _, tc := range cases {
		if got := domain.Downloadable(tc.status, tc.expiresAt, now); got != tc.downloadable {
			t.Fatalf("%s downloadable = %v, want %v", tc.name, got, tc.downloadable)
		}
	}
}

func TestDownloadPrecondition(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	past := now.Add(-time.Hour)

	cases := []struct {
		name      string
		status    domain.Status
		expiresAt *time.Time
		status2   int // 0 = ok
	}{
		{"queued", domain.StatusQueued, nil, 409},
		{"running", domain.StatusRunning, nil, 409},
		{"failed", domain.StatusFailed, &future, 409},
		{"succeeded expired", domain.StatusSucceeded, &past, 410},
		{"succeeded missing expiry", domain.StatusSucceeded, nil, 410},
		{"succeeded ready", domain.StatusSucceeded, &future, 0},
	}
	for _, tc := range cases {
		err := domain.DownloadPrecondition(tc.status, tc.expiresAt, now)
		if tc.status2 == 0 {
			if err != nil {
				t.Fatalf("%s: unexpected error %v", tc.name, err)
			}
			continue
		}
		if err == nil || problem.AsError(err).Status != tc.status2 {
			t.Fatalf("%s: status = %v, want %d", tc.name, err, tc.status2)
		}
	}
}

func TestRetention(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-domain.JobRetention + time.Hour)
	old := now.Add(-domain.JobRetention - time.Hour)
	if domain.RetentionElapsed(&recent, now) {
		t.Fatal("recent expiry must keep the job row")
	}
	if !domain.RetentionElapsed(&old, now) {
		t.Fatal("expiry older than the retention window must be deletable")
	}
	if domain.RetentionElapsed(nil, now) {
		t.Fatal("nil expiry must never delete a job row")
	}
}
