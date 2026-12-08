package domain

import (
	"strings"
	"testing"
	"time"
)

func validInput() CreateInput {
	count := 5
	return CreateInput{
		Title:   "第五周训练",
		StartAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		DueAt:   time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
		Items: []ItemInput{
			{Type: "PROBLEM", Platform: "CodeForces", ProblemKey: "1679b", ProblemName: "B"},
			{Type: "COUNT", TargetCount: &count},
			{Type: "MANUAL", ManualTitle: "参加训练赛"},
		},
		Targets: []TargetInput{
			{Type: "USER", ID: "6f1f9c2e-0000-4000-8000-000000000001"},
		},
	}
}

func TestValidateAcceptsThreeItemTypes(t *testing.T) {
	draft, err := Validate(validInput())
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if len(draft.Items) != 3 || len(draft.Targets) != 1 {
		t.Fatalf("unexpected draft %+v", draft)
	}
	problem := draft.Items[0]
	if problem.Platform != "CODEFORCES" || problem.ProblemKey != "1679-B" {
		t.Fatalf("problem not canonicalized: %+v", problem)
	}
	if draft.Items[1].TargetCount != 5 {
		t.Fatalf("count target lost: %+v", draft.Items[1])
	}
	if !draft.HasManualItem() {
		t.Fatal("HasManualItem must be true")
	}
}

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*CreateInput)
	}{
		{"empty title", func(in *CreateInput) { in.Title = "   " }},
		{"long title", func(in *CreateInput) { in.Title = strings.Repeat("题", 201) }},
		{"due not after start", func(in *CreateInput) { in.DueAt = in.StartAt }},
		{"span over 366 days", func(in *CreateInput) { in.DueAt = in.StartAt.Add(367 * 24 * time.Hour) }},
		{"leetcode problem", func(in *CreateInput) { in.Items[0].Platform = "LeetCode" }},
		{"problem without key", func(in *CreateInput) { in.Items[0].ProblemKey = " " }},
		{"problem with target count", func(in *CreateInput) { value := 3; in.Items[0].TargetCount = &value }},
		{"count without target", func(in *CreateInput) { in.Items[1].TargetCount = nil }},
		{"count over limit", func(in *CreateInput) { value := 10001; in.Items[1].TargetCount = &value }},
		{"count with platform", func(in *CreateInput) { in.Items[1].Platform = "CodeForces" }},
		{"manual without title", func(in *CreateInput) { in.Items[2].ManualTitle = "" }},
		{"manual desc too long", func(in *CreateInput) { in.Items[2].ManualDesc = strings.Repeat("说", 2001) }},
		{"no items", func(in *CreateInput) { in.Items = nil }},
		{"too many targets", func(in *CreateInput) {
			in.Targets = make([]TargetInput, 51)
			for i := range in.Targets {
				in.Targets[i] = TargetInput{Type: "USER", ID: "6f1f9c2e-0000-4000-8000-000000000001"}
			}
		}},
		{"bad target type", func(in *CreateInput) { in.Targets[0].Type = "GROUP" }},
		{"bad target id", func(in *CreateInput) { in.Targets[0].ID = "not-a-uuid" }},
		{"duplicate problem", func(in *CreateInput) {
			duplicate := in.Items[0]
			duplicate.ProblemKey = "1679-b"
			in.Items = append(in.Items, duplicate)
		}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			input := validInput()
			testCase.mutate(&input)
			if _, err := Validate(input); err == nil {
				t.Fatalf("expected an error for %s", testCase.name)
			}
		})
	}
}

func TestValidateEdgeCases(t *testing.T) {
	// exactly 366 days is allowed
	input := validInput()
	input.DueAt = input.StartAt.Add(366 * 24 * time.Hour)
	if _, err := Validate(input); err != nil {
		t.Fatalf("366-day span must be allowed: %v", err)
	}
	// duplicate targets are de-duplicated silently (legacy 口径)
	input = validInput()
	input.Targets = append(input.Targets, input.Targets[0])
	draft, err := Validate(input)
	if err != nil {
		t.Fatalf("duplicate target: %v", err)
	}
	if len(draft.Targets) != 1 {
		t.Fatalf("duplicate targets not removed: %+v", draft.Targets)
	}
}
