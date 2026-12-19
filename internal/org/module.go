// Package org is the ORG domain module: the single assembly entry point.
//
// Structure per 《代码怎么组织》: app (use cases + ports), internal/{domain,repo,http}.
// cmd/server constructs it explicitly; no init() and no package-level state.
package org

import (
	"context"
	"log/slog"

	iamapp "jufe-algo/internal/iam/app"
	orgapp "jufe-algo/internal/org/app"
	orghttp "jufe-algo/internal/org/internal/http"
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
	// NameSyncer projects ADMIN roster names onto claimed accounts (implemented
	// by IAM's app.NameSyncer; called inside the import transaction).
	NameSyncer orgapp.NameSyncer
	// UserReader loads user summaries by id (implemented by IAM, staff visibility).
	UserReader orgapp.UserReader
	// Registrar creates student accounts inside ORG's transaction (IAM's app.Registrar).
	Registrar iamapp.Registrar
	// Sessions resolves the authenticated session user for management writes and
	// their audit attribution (production: *platform/session.Manager). Required:
	// a missing session seam must fail at startup, never degrade to an anonymous
	// or forged actor at request time (same precedent as httpapi's Versions gate).
	Sessions orghttp.SessionReader
}

// PrivateOrgHandler is the ORG private-contract handler.
//
// The alias exists because cmd/server cannot import internal/org/internal/http
// (Go internal rule), and the name carries the Org suffix so the composition
// root can embed it next to IAM's PrivateHandler without a field-name clash.
type PrivateOrgHandler = orghttp.PrivateHandler

// ClaimRegistrar is ORG's implementation of IAM's claim-registration port
// (structurally identical to iamhttp.ClaimRegistrar; imported by the root).
type ClaimRegistrar interface {
	RegisterClaim(ctx context.Context, input iamapp.StudentRegistration) (iamapp.User, error)
}

// Module exposes ORG's use cases and cross-domain Reader.
type Module struct {
	Classes *orgapp.ClassService
	Roster  *orgapp.RosterService
	// RosterAdmin is the roster browse/correct/delete/clear use case (《班级与名单》).
	RosterAdmin *orgapp.RosterAdminService
	Claims      *orgapp.ClaimService
	Reader      *orgapp.Reader
	// Report is ORG's read-only period-report source port.
	Report *orgapp.ReportService
	// Private is the class/roster private-contract handler.
	Private *PrivateOrgHandler
	// Claim is the claim-registration port the public auth handler consumes.
	Claim ClaimRegistrar
	// Purger removes a user's memberships on account deletion (《用户与登录》).
	Purger *orgapp.Purger
}

// New builds the module: repo -> use case.
func New(deps Deps) *Module {
	// Fail fast instead of serving: without the session seam every management
	// write would have no real principal to authorize or audit (P0-1/P0-2).
	if deps.Sessions == nil {
		panic("org: Deps.Sessions is required (real principal resolution for management writes); " +
			"the composition root must inject *platform/session.Manager")
	}
	src := func(ctx context.Context) orgrepo.DBTX { return deps.Database.Querier(ctx) }
	classes := repo.NewClassRepo(src)
	students := repo.NewStudentRepo(src)
	members := repo.NewMembershipRepo(src)
	imports := repo.NewRosterImportRepo(src)
	placement := orgapp.NewPlacementService(students, members)

	claims := orgapp.NewClaimService(placement, deps.Registrar, deps.Database, deps.Clock, deps.Audit, deps.Logger)
	reader := orgapp.NewReader(classes, members)
	classService := orgapp.NewClassService(classes, placement, deps.Database, deps.Clock, deps.Audit, deps.Logger)
	rosterService := orgapp.NewRosterService(placement, classes, imports, deps.IAMReader, deps.NameSyncer,
		deps.Database, deps.Clock, deps.Audit, deps.Logger)
	rosterAdmin := orgapp.NewRosterAdminService(orgapp.RosterAdminDeps{
		Placement: placement, Students: students, Memberships: members, Classes: classes,
		Imports: imports, IAM: deps.IAMReader, Users: deps.UserReader, Names: deps.NameSyncer,
		Tx: deps.Database, Audit: deps.Audit, Logger: deps.Logger,
	})

	return &Module{
		Classes:     classService,
		Roster:      rosterService,
		RosterAdmin: rosterAdmin,
		Claims:      claims,
		Reader:      reader,
		Report:      orgapp.NewReportService(repo.NewReportRepo(deps.Database), deps.IAMReader),
		Private:     orghttp.NewPrivateHandler(classService, rosterService, rosterAdmin, reader, deps.UserReader, deps.Sessions),
		Claim:       &claimRegistrar{claims: claims},
		Purger:      orgapp.NewPurger(deps.Database, members),
	}
}

// claimRegistrar adapts ClaimService to the IAM claim port.
type claimRegistrar struct {
	claims *orgapp.ClaimService
}

// RegisterClaim implements ClaimRegistrar.
func (c *claimRegistrar) RegisterClaim(ctx context.Context, input iamapp.StudentRegistration) (iamapp.User, error) {
	result, err := c.claims.Claim(ctx, orgapp.ClaimInput{
		StudentID: input.StudentID,
		Name:      input.Name,
		Username:  input.Username,
		Password:  input.Password,
	})
	if err != nil {
		// IAM's public handler only understands problem errors; ORG domain
		// errors (e.g. roster points at a missing class) must be mapped here
		// or they surface as 500 INTERNAL.
		return iamapp.User{}, orgapp.AsProblem(err)
	}
	studentID := result.StudentID
	// Pass IAM's projection through untouched: role/status are IAM's decision,
	// never hardcoded in ORG.
	return iamapp.User{
		ID:        result.UserID,
		Username:  result.Username,
		Name:      result.Name,
		Role:      result.Role,
		Status:    result.Status,
		AvatarURL: result.AvatarURL,
		StudentID: &studentID,
	}, nil
}
