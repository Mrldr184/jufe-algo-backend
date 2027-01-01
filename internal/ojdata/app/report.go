package app

import (
	"context"
	"sort"
	"time"

	"jufe-algo/internal/ojdata/internal/achievement"
)

// OJD report projections are owned by OJD; ADM composes them without SQL access.
type ReportActivity struct {
	Submits, ACSubmits, ActiveMembers, ACMembers  int64
	SolvedPairs, DistinctACProblems, FirstACPairs int64
	ActiveDaysSum                                 int64
	Daily                                         []ReportDay
	DayCounts                                     map[int]int64
	HourBuckets                                   [4]int64
	Weekdays                                      [7]int64
	Verdicts                                      map[string]int64
	Languages                                     []ReportLanguage
	Platforms                                     []ReportPlatform
	HotProblems                                   []ReportHotProblem
	Leetcode                                      ReportLeetcode
}

type ReportDay struct {
	Date                                         string
	Submits, ACSubmits, ActiveUsers, SolvedPairs int64
}

type ReportLanguage struct {
	Label string
	Value int64
}

type ReportPlatform struct {
	Platform                                     string
	ActiveUsers, Submits, ACSubmits, SolvedPairs int64
}

type ReportHotProblem struct {
	Platform, ProblemKey, ProblemName string
	Submitters, ACMembers, Submits    int64
}

type ReportLeetcode struct {
	SnapshotUsers, BaselineUsers, SolvedTotal int64
	SolvedIncrease                            *int64
	IncreasedUsers                            int64
}

type ReportRanking struct{ Members []ReportMember }

type ReportMember struct {
	UserID, Name, StudentID                     string
	AdminClass                                  string
	Submits, ACSubmits, SolvedPairs, ActiveDays int64
	LastSubmit                                  *time.Time
	// Rank is assigned by OJD (the ranking owner); zero means unranked.
	Rank int64
}

type ReportClass struct {
	Name, Type                                              string
	Members, ActiveMembers, Submits, ACSubmits, SolvedPairs int64
}

type ReportTeam struct {
	Name                                                    string
	Members, ActiveMembers, Submits, ACSubmits, SolvedPairs int64
}

type ReportContest struct {
	Name, Platform               string
	StartAt                      time.Time
	Participants, ACTotal, ACMax int64
}

type ReportAchievements struct {
	Unlocks, UnlockedMembers int64
	Counts                   map[string]int64
}

// ReportStore is OJD's tx-aware read port; it reads only ojdata plus the ADR-019 allowlist.
type ReportStore interface {
	ReportActivity(ctx context.Context, from, to time.Time) (ReportActivity, error)
	ReportRanking(ctx context.Context, from, to time.Time) (ReportRanking, error)
	ReportClasses(ctx context.Context, from, to time.Time) ([]ReportClass, error)
	ReportTeams(ctx context.Context, from, to time.Time) ([]ReportTeam, error)
	ReportContests(ctx context.Context, from, to time.Time) ([]ReportContest, error)
	ReportAchievements(ctx context.Context, from, to time.Time) (ReportAchievements, error)
}

// ReportService exposes OJD's report read surface to the ADM orchestrator.
type ReportService struct{ store ReportStore }

func NewReportService(store ReportStore) *ReportService { return &ReportService{store: store} }

func (s *ReportService) ReportActivity(ctx context.Context, from, to time.Time) (ReportActivity, error) {
	return s.store.ReportActivity(ctx, from, to)
}
func (s *ReportService) ReportRanking(ctx context.Context, from, to time.Time) (ReportRanking, error) {
	ranked, err := s.store.ReportRanking(ctx, from, to)
	if err != nil {
		return ReportRanking{}, err
	}
	return RankReportMembers(ranked.Members), nil
}
func (s *ReportService) ReportClasses(ctx context.Context, from, to time.Time) ([]ReportClass, error) {
	return s.store.ReportClasses(ctx, from, to)
}
func (s *ReportService) ReportTeams(ctx context.Context, from, to time.Time) ([]ReportTeam, error) {
	return s.store.ReportTeams(ctx, from, to)
}
func (s *ReportService) ReportContests(ctx context.Context, from, to time.Time) ([]ReportContest, error) {
	return s.store.ReportContests(ctx, from, to)
}
func (s *ReportService) ReportAchievements(ctx context.Context, from, to time.Time) (ReportAchievements, error) {
	return s.store.ReportAchievements(ctx, from, to)
}

// PeriodReportBadge is the public metadata view of an achievement definition.
type PeriodReportBadge struct {
	Key    string
	Name   string
	Hidden bool
}

// PeriodReportBadgeCatalog exposes the existing achievement registry to the
// read-only admin report composer without duplicating badge keys or labels.
func PeriodReportBadgeCatalog() []PeriodReportBadge {
	defs := achievement.All()
	out := make([]PeriodReportBadge, 0, len(defs))
	for _, d := range defs {
		out = append(out, PeriodReportBadge{Key: d.Key, Name: d.Name, Hidden: d.Hidden})
	}
	return out
}

// RankReportMembers is the period ranking's single tie-break owner:
// solved_pairs desc, ac_submits desc, submits desc, user_id asc; only
// solved_pairs>0 receives a dense 1-based rank.
func RankReportMembers(members []ReportMember) ReportRanking {
	out := append([]ReportMember(nil), members...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.SolvedPairs != b.SolvedPairs {
			return a.SolvedPairs > b.SolvedPairs
		}
		if a.ACSubmits != b.ACSubmits {
			return a.ACSubmits > b.ACSubmits
		}
		if a.Submits != b.Submits {
			return a.Submits > b.Submits
		}
		return a.UserID < b.UserID
	})
	var rank int64
	for i := range out {
		out[i].Rank = 0
		if out[i].SolvedPairs > 0 {
			rank++
			out[i].Rank = rank
		}
	}
	return ReportRanking{Members: out}
}
