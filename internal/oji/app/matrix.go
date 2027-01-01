package app

// Contest matrix use case (《数据从哪里来》, 《代码怎么组织》).
//
// OJI owns the endpoint and all external data: the problem list and the official
// ranks are fetched from CodeForces/AtCoder/NowCoder (cached in process by the
// sources), merged with the site aggregates OJD exposes through
// ContestAggregateReader, and returned as the read-only contest matrix.
//
// Degradation is explicit: an external source failure never fails the request.
// The response keeps the site problem columns/rows and sets
// official_rank_available=false with every official_rank=null (never 0). Nothing
// in this file writes a database.

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"jufe-algo/internal/ojcatalog"
	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/platform/clock"
)

// Canonical platform spellings (OJD stores the uppercase enum).
const (
	PlatformCodeforces = ojcatalog.CodeForces
	PlatformAtCoder    = ojcatalog.AtCoder
	PlatformNowCoder   = ojcatalog.NowCoder
)

// Official-rank concurrency budget (《数据从哪里来》): AtCoder only exposes per-user
// history, so a cold contest needs one request per bound handle. The limits are
// deliberately small (2-core server, public external resource).
const (
	rankConcurrency    = 4
	rankRequestTimeout = 8 * time.Second
	rankTotalTimeout   = 10 * time.Second
)

// NormalizePlatform canonicalizes a platform value for map lookups.
func NormalizePlatform(raw string) string { return strings.ToUpper(strings.TrimSpace(raw)) }

// ContestMatrixProblem is one problem column of the response.
type ContestMatrixProblem struct {
	Key     string
	Name    string
	ACCount int64
}

// ContestMatrixRow is one ranked site row plus the optional official rank.
type ContestMatrixRow struct {
	UserID       string
	Username     string
	Name         string
	ClassName    *string
	ACCount      int64
	Rank         int
	OfficialRank *int
}

// ContestMatrix is the assembled response. It is never persisted.
type ContestMatrix struct {
	ContestID             string
	Platform              string
	Problems              []ContestMatrixProblem
	Rows                  []ContestMatrixRow
	OfficialRankAvailable bool
	GeneratedAt           time.Time
}

// MatrixService assembles the contest matrix from OJD's site aggregates and the
// external sources OJI owns.
type MatrixService struct {
	contests ContestAggregateReader
	accounts PlatformAccountReader
	sources  map[string]MatrixSource
	ranks    map[string]RankSource
	clock    clock.Clock
	logger   *slog.Logger
}

// NewMatrixService wires the use case. sources/ranks are keyed by canonical
// platform; production defaults are built in module.New. A nil logger is allowed
// (tests) and degrades to discarding log records.
func NewMatrixService(contests ContestAggregateReader, accounts PlatformAccountReader,
	sources map[string]MatrixSource, ranks map[string]RankSource, clock clock.Clock, logger *slog.Logger) *MatrixService {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if sources == nil {
		sources = map[string]MatrixSource{}
	}
	if ranks == nil {
		ranks = map[string]RankSource{}
	}
	return &MatrixService{contests: contests, accounts: accounts, sources: sources,
		ranks: ranks, clock: clock, logger: logger}
}

// Get returns the contest matrix for one contest. Callers must be authenticated
// (the handler resolves the session first); the use case re-checks so a missing
// seam cannot silently bypass the guard.
func (s *MatrixService) Get(ctx context.Context, actor authz.Principal, contestID string) (ContestMatrix, error) {
	if actor.UserID == "" {
		return ContestMatrix{}, problem.ErrUnauthenticated("请先登录。")
	}
	agg, err := s.contests.GetContestAggregates(ctx, contestID)
	if err != nil {
		return ContestMatrix{}, err
	}
	snapshot := s.loadSnapshot(ctx, agg)
	handles, err := s.loadHandles(ctx, agg, snapshot)
	if err != nil {
		return ContestMatrix{}, err
	}
	ranks, available := s.loadRanks(ctx, agg, snapshot, handles)
	return mergeMatrix(agg, snapshot, ranks, available, s.clock.Now()), nil
}

// loadSnapshot fetches the external contest snapshot, degrading to an empty one
// on any source failure (the failure is logged; handles are never logged).
func (s *MatrixService) loadSnapshot(ctx context.Context, agg ojdataapp.ContestAggregates) MatrixSnapshot {
	platform := NormalizePlatform(agg.Platform)
	source, ok := s.sources[platform]
	if !ok {
		return MatrixSnapshot{}
	}
	snapshot, err := source.Fetch(ctx, contestOf(agg))
	if err != nil {
		s.logger.Warn("contest matrix: external source unavailable, using site-only data",
			"platform", platform, "contest_id", agg.ContestID, "error", err)
		return MatrixSnapshot{}
	}
	return snapshot
}

// loadHandles resolves the platform handles of the site rows. It only runs when
// the platform can actually produce an official rank (AtCoder rank source, or
// CodeForces standings fetched successfully), so unsupported platforms cost no
// extra query.
func (s *MatrixService) loadHandles(ctx context.Context, agg ojdataapp.ContestAggregates,
	snapshot MatrixSnapshot) (map[string]string, error) {
	if len(agg.Rows) == 0 {
		return nil, nil
	}
	platform := NormalizePlatform(agg.Platform)
	_, hasRank := s.ranks[platform]
	codeforcesReady := platform == PlatformCodeforces && snapshot.OfficialAvailable
	if !hasRank && !codeforcesReady {
		return nil, nil
	}
	ids := make([]string, 0, len(agg.Rows))
	for _, row := range agg.Rows {
		ids = append(ids, row.UserID)
	}
	return s.accounts.HandlesByUserIDs(ctx, platform, ids)
}

// loadRanks returns userID -> official rank plus the availability flag. The flag
// is true only when some official source succeeded for a contest that has both
// site rows and at least one bound handle.
func (s *MatrixService) loadRanks(ctx context.Context, agg ojdataapp.ContestAggregates,
	snapshot MatrixSnapshot, handles map[string]string) (map[string]int, bool) {
	platform := NormalizePlatform(agg.Platform)
	if len(agg.Rows) == 0 || len(handles) == 0 {
		return map[string]int{}, false
	}
	if platform == PlatformCodeforces {
		return codeforcesRanks(snapshot, handles), snapshot.OfficialAvailable
	}
	source, ok := s.ranks[platform]
	if !ok {
		return map[string]int{}, false
	}
	return s.concurrentRanks(ctx, source, contestOf(agg), handles)
}

// codeforcesRanks looks the bound handles up in the full standings snapshot.
func codeforcesRanks(snapshot MatrixSnapshot, handles map[string]string) map[string]int {
	ranks := make(map[string]int, len(handles))
	for userID, handle := range handles {
		rank, ok := snapshot.OfficialRanks[strings.ToLower(strings.TrimSpace(handle))]
		if ok && rank > 0 {
			ranks[userID] = rank
		}
	}
	return ranks
}

// concurrentRanks pulls per-user ranks with a bounded worker pool. A failing
// handle only loses its own row: workers always return nil so one failure does
// not cancel the group, and completed results survive the overall timeout.
func (s *MatrixService) concurrentRanks(ctx context.Context, source RankSource,
	contest MatrixContest, handles map[string]string) (map[string]int, bool) {
	timeoutCtx, cancel := context.WithTimeout(ctx, rankTotalTimeout)
	defer cancel()
	group, groupCtx := errgroup.WithContext(timeoutCtx)
	group.SetLimit(rankConcurrency)
	var mu sync.Mutex
	ranks := make(map[string]int, len(handles))
	successes := 0
	for userID, handle := range handles {
		userID, handle := userID, handle
		group.Go(func() error {
			requestCtx, requestCancel := context.WithTimeout(groupCtx, rankRequestTimeout)
			defer requestCancel()
			rank, found, err := source.FetchRank(requestCtx, contest, handle)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				successes++
				if found && rank > 0 {
					ranks[userID] = rank
				}
			}
			return nil
		})
	}
	_ = group.Wait()
	return ranks, successes > 0
}

// contestOf projects the site contest onto the external-source identity.
func contestOf(agg ojdataapp.ContestAggregates) MatrixContest {
	return MatrixContest{Platform: NormalizePlatform(agg.Platform),
		ExternalContestID: agg.ExternalContestID, Name: agg.Name,
		StartAt: agg.StartAt, EndAt: agg.EndAt}
}

// mergeMatrix is the pure assembly step: external columns first (official
// order), then site-only columns; rows keep the OJD order (rank is the SITE
// rank, never the official rank); missing ranks stay nil, never 0.
func mergeMatrix(agg ojdataapp.ContestAggregates, snapshot MatrixSnapshot,
	ranks map[string]int, available bool, now time.Time) ContestMatrix {
	matrix := ContestMatrix{
		ContestID: agg.ContestID, Platform: NormalizePlatform(agg.Platform),
		Problems:              mergeProblems(agg.Problems, snapshot.Problems),
		Rows:                  make([]ContestMatrixRow, 0, len(agg.Rows)),
		OfficialRankAvailable: available, GeneratedAt: now,
	}
	for i, row := range agg.Rows {
		item := ContestMatrixRow{UserID: row.UserID, Username: row.Username, Name: row.Name,
			ClassName: row.ClassName, ACCount: row.ACCount, Rank: i + 1}
		if rank, ok := ranks[row.UserID]; ok && rank > 0 {
			value := rank
			item.OfficialRank = &value
		}
		matrix.Rows = append(matrix.Rows, item)
	}
	return matrix
}

// mergeProblems orders the columns by the official problem list and appends the
// site-only ones (external fetch failure or upsolve-only keys) at the end.
func mergeProblems(ojProblems []ojdataapp.MatrixProblem, external []MatrixProblem) []ContestMatrixProblem {
	byKey := make(map[string]ojdataapp.MatrixProblem, len(ojProblems))
	for _, p := range ojProblems {
		byKey[p.ProblemKey] = p
	}
	used := make(map[string]struct{}, len(ojProblems)+len(external))
	out := make([]ContestMatrixProblem, 0, len(ojProblems)+len(external))
	for _, p := range external {
		key := strings.TrimSpace(p.Key)
		if key == "" {
			continue
		}
		if _, duplicate := used[key]; duplicate {
			continue
		}
		used[key] = struct{}{}
		item := ContestMatrixProblem{Key: key, Name: strings.TrimSpace(p.Name)}
		if site, ok := byKey[key]; ok {
			item.ACCount = site.ACCount
			if item.Name == "" {
				item.Name = site.ProblemName
			}
		}
		out = append(out, item)
	}
	for _, p := range ojProblems {
		if _, ok := used[p.ProblemKey]; ok {
			continue
		}
		used[p.ProblemKey] = struct{}{}
		out = append(out, ContestMatrixProblem{Key: p.ProblemKey, Name: p.ProblemName, ACCount: p.ACCount})
	}
	return out
}
