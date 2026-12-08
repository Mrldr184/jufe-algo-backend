package app

// Matrix ports (08 §2.16-3): the OJI use case assembles the contest matrix from
// OJD's site aggregates (ContestAggregateReader) and the external OJ sources it
// owns. Everything here is read-only: no port can persist a matrix row.
//
// The cross-domain DTOs are OJD's own aliases (ContestAggregates/MatrixProblem/
// MatrixRow); OJI must not fork them, or the two domains drift apart.

import (
	"context"
	"time"

	ojdataapp "jufe-algo/internal/ojdata/app"
)

// ContestAggregateReader is the OJD read port (implemented by OJD's
// ContestAggregateService). A missing contest must surface as a 404 problem, not
// as a 500.
type ContestAggregateReader interface {
	GetContestAggregates(ctx context.Context, contestID string) (ojdataapp.ContestAggregates, error)
}

// PlatformAccountReader maps user ids to their bound handle on one platform
// (implemented by OJI's account repository). Only users already present in the
// site matrix are asked for, so the query stays bounded by the contest size.
type PlatformAccountReader interface {
	HandlesByUserIDs(ctx context.Context, platform string, userIDs []string) (map[string]string, error)
}

// MatrixContest is the platform-facing contest identity an external source needs.
type MatrixContest struct {
	Platform          string
	ExternalContestID string
	Name              string
	StartAt           time.Time
	EndAt             *time.Time
}

// MatrixProblem is one externally fetched problem column.
type MatrixProblem struct {
	Key  string
	Name string
}

// MatrixSnapshot is one external contest snapshot. OfficialRanks is only filled
// by platforms that return the full official standings in one request (CodeForces);
// it is keyed by the lowercased platform handle.
type MatrixSnapshot struct {
	Problems          []MatrixProblem
	OfficialRanks     map[string]int
	OfficialAvailable bool
}

// MatrixSource fetches the external problem list (and, when the platform exposes
// one, the official standings) of one contest. TTL returns the cache lifetime to
// use for the snapshot at now; the source owns the caching.
type MatrixSource interface {
	Platform() string
	Fetch(ctx context.Context, contest MatrixContest) (MatrixSnapshot, error)
	TTL(now time.Time, contest MatrixContest) time.Duration
}

// RankSource resolves one user's official rank. AtCoder only exposes per-user
// history, so the rank cannot come from a single contest snapshot. found=false
// with err=nil means the request succeeded but the user has no entry in that
// contest (the row keeps official_rank=null).
type RankSource interface {
	FetchRank(ctx context.Context, contest MatrixContest, handle string) (rank int, found bool, err error)
}
