// Package team is the TEAM domain module: the single assembly entry point.
//
// Structure per 《代码怎么组织》: app (use cases + ports), internal/{domain,repo,http}.
// cmd/server constructs it explicitly; no init() and no package-level state.
package team

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
	teamapp "jufe-algo/internal/team/app"
	teamhttp "jufe-algo/internal/team/internal/http"
	"jufe-algo/internal/team/internal/repo"
	teamrepo "jufe-algo/internal/team/internal/repo/db"
)

// Deps are the collaborators cmd/server injects.
type Deps struct {
	// Database is the shared pool + transaction facade (TEAM reads/writes team.* only).
	Database *db.DB
	// Clock is the injectable time source.
	Clock clock.Clock
	// IDs mints UUIDv7 identifiers for teams and applications.
	IDs *ids.Generator
	// Audit is the ADM audit writer (nil tolerated in tests).
	Audit audit.Writer
	// Logger is the structured logger.
	Logger *slog.Logger
	// Users loads IAM user summaries (member/application projections).
	Users iamapp.UserDirectory
}

// PrivateTeamHandler is the TEAM private-contract handler.
//
// The distinct name lets the composition root embed it next to the other
// domains' private handlers without a field-name clash.
type PrivateTeamHandler = teamhttp.PrivateHandler

// Module exposes TEAM's HTTP surface, cross-domain Reader and account Purger.
type Module struct {
	Private *PrivateTeamHandler
	Reader  *teamapp.Reader
	Purger  *teamapp.Purger
	// Report is TEAM's read-only period-report source port.
	Report *teamapp.ReportService
}

// New builds the module: repo -> use cases -> HTTP adapter.
func New(deps Deps) *Module {
	clk := deps.Clock
	if clk == nil {
		clk = clock.System{}
	}
	src := func(ctx context.Context) teamrepo.DBTX { return deps.Database.Querier(ctx) }
	teams := repo.NewTeamRepo(src)
	members := repo.NewMemberRepo(src)
	applications := repo.NewApplicationRepo(src)

	service := teamapp.NewService(teamapp.Deps{
		Teams: teams, Members: members, Applications: applications, Users: deps.Users,
		Tx: deps.Database, Clock: clk, IDs: idSource{generator: deps.IDs},
		Audit: deps.Audit, Logger: deps.Logger,
	})
	reader := teamapp.NewReader(teams, members)
	purger := teamapp.NewPurger(teams, members, applications, deps.Database, clk)
	handler := teamhttp.NewPrivateHandler(service)

	return &Module{Private: handler, Reader: reader, Purger: purger, Report: teamapp.NewReportService(repo.NewReportRepo(deps.Database))}
}

// idSource adapts platform/ids to the app's ids.Source port and turns an
// unconfigured generator into an explicit error instead of a nil-interface panic.
type idSource struct{ generator *ids.Generator }

func (s idSource) New() (uuid.UUID, error) {
	if s.generator == nil {
		return uuid.Nil, fmt.Errorf("team: id generator is not configured")
	}
	return s.generator.New()
}
