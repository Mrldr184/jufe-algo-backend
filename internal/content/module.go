// Package content is the CNT domain module: the single assembly entry point.
//
// Structure per 《代码怎么组织》: app (use cases + ports), internal/{domain,repo,http},
// worker (River job logic, River-free by design). cmd/server constructs it
// explicitly; no init() and no package-level state.
package content

import (
	"context"
	"log/slog"

	contentapp "jufe-algo/internal/content/app"
	contenthttp "jufe-algo/internal/content/internal/http"
	"jufe-algo/internal/content/internal/repo"
	contentrepo "jufe-algo/internal/content/internal/repo/db"
	"jufe-algo/internal/content/worker"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
)

// Deps are the collaborators cmd/server (or a wire slice) injects.
type Deps struct {
	// Database is the shared pool + transaction facade (CNT reads/writes content.* only).
	Database *db.DB
	// Clock is the injectable time source (cursor expiry, test seams).
	Clock clock.Clock
	// IDs mints UUIDv7 primary keys.
	IDs contentapp.IDs
	// Audit is the ADM audit writer (nil tolerated; failures only warn).
	Audit audit.Writer
	// Sessions resolves the authenticated user id from the request context.
	Sessions contenthttp.SessionReader
	// IdentityReader loads public user summaries (implemented by IAM's Reader).
	IdentityReader contentapp.IdentityReader
	// ActiveUsers lists ACTIVE users for broadcast fan-out (IAM's Reader).
	ActiveUsers contentapp.ActiveUsersSource
	// BroadcastEnqueuer inserts the fan-out River job in the caller's tx.
	BroadcastEnqueuer contentapp.BroadcastEnqueuer
	// Logger is the structured logger.
	Logger *slog.Logger
}

// PrivateHandler is the CNT private-contract handler (distinct type name so the
// composition root can embed it next to the other domain handlers).
type PrivateHandler = contenthttp.PrivateHandler

// Module exposes CNT's HTTP surface, deletion hook and River job runner.
type Module struct {
	// Private implements the bulletin/conversation/broadcast operations. The three
	// broadcast operations are deprecated (message center retired on the product side)
	// but still routed, so the contract keeps them during the transition.
	Private *PrivateHandler
	// Purger is the DB-only account-deletion hook IAM composes into its tx.
	Purger contentapp.Purger
	// FanOut is the broadcast fan-out runner (cmd/server adapts it to River).
	FanOut *worker.BroadcastFanOut
	// Service is the use-case facade (kept for focused tests/wiring).
	Service *contentapp.Service
	// Report is CONTENT's read-only period-report source port.
	Report *contentapp.ReportService
}

// New builds the module: repos -> use cases -> handler + worker.
func New(deps Deps) *Module {
	src := func(ctx context.Context) contentrepo.DBTX { return deps.Database.Querier(ctx) }
	bulletins := repo.NewBulletinRepo(src)
	conversations := repo.NewConversationRepo(src)
	messages := repo.NewMessageRepo(src)
	broadcasts := repo.NewBroadcastRepo(src)

	service := contentapp.NewService(contentapp.Deps{
		Bulletins: bulletins, Conversations: conversations,
		Messages: messages, Broadcasts: broadcasts,
		Identities: deps.IdentityReader, ActiveUsers: deps.ActiveUsers, Enqueuer: deps.BroadcastEnqueuer,
		Tx: deps.Database, Clock: deps.Clock, IDs: deps.IDs, Audit: deps.Audit,
		Logger: deps.Logger,
	})
	return &Module{
		Private: contenthttp.NewPrivateHandler(deps.Sessions, service, deps.Clock),
		Purger:  service,
		FanOut:  worker.NewBroadcastFanOut(service, deps.Logger),
		Service: service,
		Report:  contentapp.NewReportService(repo.NewReportRepo(deps.Database)),
	}
}
