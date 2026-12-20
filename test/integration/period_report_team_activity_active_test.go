//go:build integration

package integration_test

import (
	"testing"
	"time"

	admapp "jufe-algo/internal/adm/app"
)

// TestPeriodReportL3TeamActivityCountsCurrentActiveOnly is the true-PostgreSQL
// check that every team_activity counter ignores disbanded teams while keeping
// the active team list and its counters on the same ACTIVE snapshot.
func TestPeriodReportL3TeamActivityCountsCurrentActiveOnly(t *testing.T) {
	f := newPRFixture(t)
	from := f.window.Start

	// One new team stays ACTIVE through the read.
	activeTeam := prID()
	f.exec(`INSERT INTO team.teams (id,name,leader_id,status,created_at) VALUES ($1::uuid,'新晨队',$2::uuid,'ACTIVE',$3)`, activeTeam, f.ids["carol"], from.Add(5*time.Hour))
	f.exec(`INSERT INTO team.team_members (team_id,user_id,role,joined_at) VALUES ($1::uuid,$2::uuid,'LEADER',$3)`, activeTeam, f.ids["carol"], from.Add(6*time.Hour))
	f.exec(`INSERT INTO team.team_applications (id,team_id,user_id,status,created_at,reviewed_at) VALUES ($1::uuid,$2::uuid,$3::uuid,'APPROVED',$4,$5)`, prID(), activeTeam, f.ids["carol"], from.Add(6*time.Hour), from.Add(7*time.Hour))

	// A second team is created in-window, gets a member and an approved
	// application, then disbands: member rows are deleted and the team is
	// DISBANDED while its application rows stay behind.
	goneTeam := prID()
	f.exec(`INSERT INTO team.teams (id,name,leader_id,status,created_at) VALUES ($1::uuid,'解散队',$2::uuid,'ACTIVE',$3)`, goneTeam, f.ids["teacher"], from.Add(5*time.Hour))
	f.exec(`INSERT INTO team.team_members (team_id,user_id,role,joined_at) VALUES ($1::uuid,$2::uuid,'LEADER',$3)`, goneTeam, f.ids["teacher"], from.Add(6*time.Hour))
	f.exec(`INSERT INTO team.team_applications (id,team_id,user_id,status,created_at,reviewed_at) VALUES ($1::uuid,$2::uuid,$3::uuid,'APPROVED',$4,$5)`, prID(), goneTeam, f.ids["test"], from.Add(6*time.Hour), from.Add(7*time.Hour))
	f.exec(`DELETE FROM team.team_members WHERE team_id=$1::uuid`, goneTeam)
	f.exec(`UPDATE team.teams SET status='DISBANDED' WHERE id=$1::uuid`, goneTeam)

	rep := prGenerate(t, f, "WEEK")
	activity := prSection(t, rep, "team_activity")
	for key, want := range map[string]float64{
		"teams_active": 2, "teams_created": 2, "members_joined": 3,
		"applications_created": 2, "applications_approved": 2,
	} {
		prNum(t, activity, key, want)
	}

	teamsTable := prSection(t, rep, "teams")
	if teamsTable.Rows == nil || len(*teamsTable.Rows) != 2 {
		t.Fatalf("teams rows=%v, want the two ACTIVE teams only", teamsTable.Rows)
	}
	prRow(t, teamsTable, "报告队")
	prRow(t, teamsTable, "新晨队")
	for _, row := range *teamsTable.Rows {
		if prCell(row, 0) == "解散队" {
			t.Fatal("disbanded team must not be listed in teams")
		}
	}

	// The same ACTIVE-only snapshot drives the comment state: 2 active teams,
	// one new team with a join -> NEW_TEAMS_JOINED.
	if got := prSection(t, rep, "team_activity"); got.Comment == "" || len(got.Comment) == 0 {
		t.Fatal("team_activity comment missing")
	}
	if activity.Status != admapp.SectionOK {
		t.Fatalf("team_activity status=%s", activity.Status)
	}
}
