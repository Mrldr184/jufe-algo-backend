package app_test

import (
	"context"
	"testing"

	"jufe-algo/internal/team/app"
	"jufe-algo/internal/team/internal/domain"
)

// readerTeams overrides TeamRepo.Get for Reader tests.
type readerTeams struct {
	app.TeamRepo
	teams map[string]domain.Team
}

func (f *readerTeams) Get(_ context.Context, id string) (domain.Team, error) {
	team, ok := f.teams[id]
	if !ok {
		return domain.Team{}, domain.NotFound("团队不存在。")
	}
	return team, nil
}

func TestReaderTeamBriefIncludesLeaderID(t *testing.T) {
	reader := app.NewReader(&readerTeams{teams: map[string]domain.Team{
		"t1": {ID: "t1", Name: "Acme", LeaderID: "leader-1", Status: domain.TeamStatusActive},
	}}, nil)

	brief, ok, err := reader.TeamBrief(context.Background(), "t1")
	if err != nil || !ok {
		t.Fatalf("TeamBrief: ok=%v err=%v", ok, err)
	}
	if brief.LeaderID != "leader-1" {
		t.Fatalf("LeaderID = %q, want leader-1", brief.LeaderID)
	}
	if brief.ID != "t1" || brief.Name != "Acme" || brief.Status != domain.TeamStatusActive {
		t.Fatalf("unexpected brief: %+v", brief)
	}

	if _, found, err := reader.TeamBrief(context.Background(), "missing"); err != nil || found {
		t.Fatalf("missing team: found=%v err=%v", found, err)
	}
}
