package domain

import (
	"slices"
	"testing"

	"jufe-algo/internal/ojcatalog"
)

// TestProblemTaskPlatformsFollowCatalogCapability drives Validate from the catalogue:
// every platform with per-problem history (both SERVER and PLUGIN channels) can back a
// problem-type task; aggregate-only platforms cannot. Changing a catalogue capability
// changes this expectation without editing the task domain.
func TestProblemTaskPlatformsFollowCatalogCapability(t *testing.T) {
	var accepted []string
	for _, spec := range ojcatalog.All() {
		acceptedInput := validInput()
		acceptedInput.Items = []ItemInput{{
			Type: "PROBLEM", Platform: string(spec.Legacy), ProblemKey: "1", ProblemName: "示例题",
		}}
		_, err := Validate(acceptedInput)
		want := ojcatalog.SupportsTaskProblem(spec.Legacy)
		if want != !spec.AggregateOnly {
			t.Fatalf("%s capability = %v, want aggregate-only complement", spec.Code, want)
		}
		if (err == nil) != want {
			t.Errorf("%s problem item: err=%v, want accepted=%v", spec.Code, err, want)
		}
		if err == nil {
			accepted = append(accepted, spec.Code)
		}
	}
	wantCodes := []string{"CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ"}
	if !slices.Equal(accepted, wantCodes) {
		t.Fatalf("problem-type task platforms = %v, want %v", accepted, wantCodes)
	}
	if _, err := Validate(validInput()); err != nil {
		t.Fatalf("baseline valid task rejected: %v", err)
	}
}
