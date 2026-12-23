package app

import (
	"strconv"
	"testing"

	"jufe-algo/internal/ojcatalog"
)

// TestReportPlatformTablesFollowCatalog locks the report tables to ojcatalog: row
// order and labels come from the catalogue, not from local lists or label switches.
func TestReportPlatformTablesFollowCatalog(t *testing.T) {
	codes := ojcatalog.Codes()
	bindings := make([]OJIReportBinding, 0, len(codes))
	platforms := make([]OJDReportPlatform, 0, len(ojcatalog.HistoryCodes()))
	for index := len(codes) - 1; index >= 0; index-- {
		bindings = append(bindings, OJIReportBinding{Platform: codes[index], BoundMembers: int64(index + 1)})
	}
	for index, code := range ojcatalog.HistoryCodes() {
		platforms = append(platforms, OJDReportPlatform{
			Platform: code, ActiveUsers: int64(index + 1), Submits: int64(index + 10),
			ACSubmits: int64(index + 5), SolvedPairs: int64(index + 1),
		})
	}
	rc := &reportContext{facts: reportFacts{
		IAM:      IAMReportData{EligibleMembers: 10},
		OJIState: OJIReportState{Bindings: bindings},
		OJD:      OJDReportActivity{Platforms: platforms, Submits: 60, ACSubmits: 30, SolvedPairs: 15},
	}}

	bindingSection := buildOJIBindings(rc)
	if bindingSection.Rows == nil || len(*bindingSection.Rows) != len(codes) {
		t.Fatalf("oj_bindings rows = %v, want %d", bindingSection.Rows, len(codes))
	}
	for index, code := range codes {
		cells := (*bindingSection.Rows)[index].Cells
		if got := *cells[0]; got != ojcatalog.LabelFor(code) {
			t.Errorf("oj_bindings row %d label = %q, want %q", index, got, ojcatalog.LabelFor(code))
		}
		if got := *cells[1]; got != strconv.Itoa(index+1) {
			t.Errorf("oj_bindings row %d count = %q, want %d", index, got, index+1)
		}
	}

	activitySection := buildPlatformActivity(rc)
	history := ojcatalog.HistoryCodes()
	if activitySection.Rows == nil || len(*activitySection.Rows) != len(history) {
		t.Fatalf("platform_activity rows = %v, want %d", activitySection.Rows, len(history))
	}
	for index, code := range history {
		cells := (*activitySection.Rows)[index].Cells
		if got := *cells[0]; got != ojcatalog.LabelFor(code) {
			t.Errorf("platform_activity row %d label = %q, want %q", index, got, ojcatalog.LabelFor(code))
		}
	}
	for _, code := range ojcatalog.AggregateOnlyCodes() {
		for _, row := range *activitySection.Rows {
			if *row.Cells[0] == ojcatalog.LabelFor(code) {
				t.Errorf("aggregate-only platform %s leaked into platform_activity", code)
			}
		}
	}
}
