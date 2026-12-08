package http

// W3 class-statistics availability regression (GOLDEN-REPORT D8).
//
// The class daily series is complete for every platform except LeetCode, so the
// response must advertise ac_detail_available=true plus an explicit LEETCODE
// exclusion; claiming false makes clients hide the series they actually received.

import (
	"testing"

	"jufe-algo/internal/ojdata/app"
)

func TestBuildClassStatisticsAvailability(t *testing.T) {
	response, err := buildClassStatistics(app.ClassStatisticsData{
		Brief: app.ClassBrief{
			ID: "0192f0c4-7a3b-7c4d-8e9f-0000000000c1", Name: "软件工程2401",
			Type: "ADMIN", Status: "ACTIVE",
		},
		Summary: app.ClassSummary{Members: 2, TotalAC: 40, WeekAC: 5, AvgAC: 20},
	})
	if err != nil {
		t.Fatalf("buildClassStatistics: %v", err)
	}
	if response.Availability == nil {
		t.Fatal("availability = nil, want a capability declaration")
	}
	if !response.Availability.AcDetailAvailable {
		t.Error("availability.ac_detail_available = false, want true (daily series has complete non-LeetCode AC)")
	}
	if !response.Availability.SubmitHistoryAvailable {
		t.Error("availability.submit_history_available = false, want true")
	}
	if len(response.Availability.ExcludedPlatforms) != 1 ||
		response.Availability.ExcludedPlatforms[0] != "LEETCODE" {
		t.Errorf("excluded_platforms = %v, want [LEETCODE]", response.Availability.ExcludedPlatforms)
	}
}
