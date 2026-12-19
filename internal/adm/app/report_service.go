package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"jufe-algo/internal/platform/clock"
	taskapp "jufe-algo/internal/task/app"
)

// TxRunner is the transaction seam shared by all read sources.
type TxRunner interface {
	WithTx(ctx context.Context, fn func(context.Context) error) error
}

// PeriodReportService orchestrates the admin period report read use case.
type PeriodReportService struct {
	clock   clock.Clock
	tx      TxRunner
	sources PeriodReportSources
	log     *slog.Logger
}

// NewPeriodReportService builds the report use case; every source port is required.
func NewPeriodReportService(clk clock.Clock, tx TxRunner, sources PeriodReportSources, log *slog.Logger) *PeriodReportService {
	if clk == nil || tx == nil || sources.IAM == nil || sources.ORG == nil || sources.Team == nil || sources.Task == nil ||
		sources.OJD == nil || sources.OJI == nil || sources.Culture == nil || sources.Content == nil || sources.Export == nil || sources.Ops == nil {
		panic("adm: period report sources and collaborators are required")
	}
	if log == nil {
		log = slog.Default()
	}
	return &PeriodReportService{clock: clk, tx: tx, sources: sources, log: log}
}

// Generate resolves one clock reading, reads all domains in one tx and builds the report.
func (s *PeriodReportService) Generate(ctx context.Context, input PeriodReportInput) (PeriodReport, error) {
	now := s.clock.Now()
	window, err := ResolvePeriodWindow(PeriodKind(input.Period), input.Anchor, now)
	if err != nil {
		return PeriodReport{}, err
	}
	facts, err := s.loadFacts(ctx, window, now, input.Actor)
	if err != nil {
		return PeriodReport{}, err
	}
	return buildPeriodReport(window, now, facts), nil
}

func (s *PeriodReportService) loadFacts(ctx context.Context, window PeriodWindow, now time.Time, actor taskapp.Actor) (reportFacts, error) {
	var f reportFacts
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.loadCore(ctx, window, actor, &f); err != nil {
			return err
		}
		if err := s.loadOJD(ctx, window, &f); err != nil {
			return err
		}
		if err := s.loadExternal(ctx, window, now, &f); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return reportFacts{}, fmt.Errorf("load period report facts: %w", err)
	}
	return f, nil
}

// reportFacts holds both current and comparison-window facts for pure builders.
type reportFacts struct {
	IAM, PrevIAM             IAMReportData
	Org                      ORGReportData
	Team, PrevTeam           TeamActivityData
	Tasks                    TaskReportData
	OJD, PrevOJD             OJDReportActivity
	Rank, PrevRank           OJDReportRanking
	Classes                  []OJDReportClass
	Teams                    []OJDReportTeam
	Contests                 []OJDReportContest
	Achievements, PrevAch    OJDReportAchievements
	OJIState                 OJIReportState
	OJI, PrevOJI             OJIReportWindow
	Culture, PrevCulture     CultureReportData
	Bulletins, PrevBulletins int64
	Export, PrevExport       ExportReportData
	Ops                      OpsReportData
}

func (s *PeriodReportService) loadCore(ctx context.Context, w PeriodWindow, actor taskapp.Actor, f *reportFacts) error {
	curFrom, curTo := w.Start, w.WindowEnd
	prevFrom, prevTo := w.Comparison.StartsAt, w.Comparison.WindowEnd
	var err error
	if f.IAM, err = s.sources.IAM.ReportStructure(ctx, curFrom, curTo); err != nil {
		return err
	}
	if f.PrevIAM, err = s.sources.IAM.ReportStructure(ctx, prevFrom, prevTo); err != nil {
		return err
	}
	if f.Org, err = s.sources.ORG.ReportOrganization(ctx, curFrom, curTo); err != nil {
		return err
	}
	if f.Team, err = s.sources.Team.ReportTeamActivity(ctx, curFrom, curTo); err != nil {
		return err
	}
	if f.PrevTeam, err = s.sources.Team.ReportTeamActivity(ctx, prevFrom, prevTo); err != nil {
		return err
	}
	if f.Tasks, err = s.sources.Task.ReportTasks(ctx, actor, curFrom, curTo); err != nil {
		return err
	}
	return nil
}

func (s *PeriodReportService) loadOJD(ctx context.Context, w PeriodWindow, f *reportFacts) error {
	curFrom, curTo := w.Start, w.WindowEnd
	prevFrom, prevTo := w.Comparison.StartsAt, w.Comparison.WindowEnd
	var err error
	if f.OJD, err = s.sources.OJD.ReportActivity(ctx, curFrom, curTo); err != nil {
		return err
	}
	if f.PrevOJD, err = s.sources.OJD.ReportActivity(ctx, prevFrom, prevTo); err != nil {
		return err
	}
	if f.Rank, err = s.sources.OJD.ReportRanking(ctx, curFrom, curTo); err != nil {
		return err
	}
	if f.PrevRank, err = s.sources.OJD.ReportRanking(ctx, prevFrom, prevTo); err != nil {
		return err
	}
	if f.Classes, err = s.sources.OJD.ReportClasses(ctx, curFrom, curTo); err != nil {
		return err
	}
	if f.Teams, err = s.sources.OJD.ReportTeams(ctx, curFrom, curTo); err != nil {
		return err
	}
	if f.Contests, err = s.sources.OJD.ReportContests(ctx, curFrom, curTo); err != nil {
		return err
	}
	if f.Achievements, err = s.sources.OJD.ReportAchievements(ctx, curFrom, curTo); err != nil {
		return err
	}
	if f.PrevAch, err = s.sources.OJD.ReportAchievements(ctx, prevFrom, prevTo); err != nil {
		return err
	}
	return nil
}

func (s *PeriodReportService) loadExternal(ctx context.Context, w PeriodWindow, now time.Time, f *reportFacts) error {
	curFrom, curTo := w.Start, w.WindowEnd
	prevFrom, prevTo := w.Comparison.StartsAt, w.Comparison.WindowEnd
	var err error
	eligible, err := s.sources.IAM.EligibleUserIDs(ctx)
	if err != nil {
		return err
	}
	if f.OJIState, err = s.sources.OJI.ReportOJIState(ctx, eligible, now); err != nil {
		return err
	}
	if f.OJI, err = s.sources.OJI.ReportOJIWindow(ctx, eligible, curFrom, curTo); err != nil {
		return err
	}
	if f.PrevOJI, err = s.sources.OJI.ReportOJIWindow(ctx, eligible, prevFrom, prevTo); err != nil {
		return err
	}
	if f.Culture, err = s.sources.Culture.ReportCulture(ctx, curFrom, curTo, now); err != nil {
		return err
	}
	if f.PrevCulture, err = s.sources.Culture.ReportCulture(ctx, prevFrom, prevTo, now); err != nil {
		return err
	}
	if f.Bulletins, err = s.sources.Content.ReportBulletins(ctx, curFrom, curTo); err != nil {
		return err
	}
	if f.PrevBulletins, err = s.sources.Content.ReportBulletins(ctx, prevFrom, prevTo); err != nil {
		return err
	}
	if f.Export, err = s.sources.Export.ReportExport(ctx, curFrom, curTo); err != nil {
		return err
	}
	if f.PrevExport, err = s.sources.Export.ReportExport(ctx, prevFrom, prevTo); err != nil {
		return err
	}
	if f.Ops, err = s.sources.Ops.ReportOperations(ctx, curFrom, curTo); err != nil {
		return err
	}
	return nil
}
