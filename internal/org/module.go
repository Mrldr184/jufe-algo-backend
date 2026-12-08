// Package org is the ORG domain module: the single assembly entry point.
//
// Structure per 03 §1.1: app (use cases + ports), internal/{domain,repo,http}.
// cmd/server constructs it explicitly; no init() and no package-level state.
package org

import (
	"context"
	"log/slog"

	"jufe-algo/internal/iam/app"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/org/internal/repo"
	orgrepo "jufe-algo/internal/org/internal/repo/db"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
)

// Deps are the collaborators cmd/server injects.
type Deps struct {
	// Database is the shared pool + transaction facade (ORG reads/writes org.* only).
	Database *db.DB
	// Clock is the injectable time source.
	Clock clock.Clock
	// Audit is the ADM audit writer (nil tolerated in tests).
	Audit audit.Writer
	// Logger is the structured logger.
	Logger *slog.Logger
	// IAMReader resolves student ids to user ids (implemented by IAM's Reader).
	IAMReader orgapp.IAMReader
	// Registrar creates student accounts inside ORG's transaction (IAM's app.Registrar).
	Registrar app.Registrar
}

// Module exposes ORG's use cases and cross-domain Reader.
type Module struct {
	Classes *orgapp.ClassService
	Roster  *orgapp.RosterService
	Claims  *orgapp.ClaimService
	Reader  *orgapp.Reader
}

// New builds the module: repo -> use case.
func New(deps Deps) *Module {
	src := func(ctx context.Context) orgrepo.DBTX { return deps.Database.Querier(ctx) }
	classes := repo.NewClassRepo(src)
	members := repo.NewMembershipRepo(src)
	batches := repo.NewRosterRepo(src)

	return &Module{
		Classes: orgapp.NewClassService(classes, deps.Database, deps.Clock, deps.Audit, deps.Logger),
		Roster:  orgapp.NewRosterService(batches, classes, members, deps.IAMReader, deps.Database, deps.Clock, deps.Audit, deps.Logger),
		Claims:  orgapp.NewClaimService(batches, classes, members, deps.IAMReader, deps.Registrar, deps.Database, deps.Clock, deps.Audit, deps.Logger),
		Reader:  orgapp.NewReader(classes, members),
	}
}
