package app

import (
	"log/slog"

	"jufe-algo/internal/platform/authz"
)

// Deps are the collaborators module.go injects into the CNT use cases.
type Deps struct {
	Bulletins     BulletinRepo
	Conversations ConversationRepo
	Messages      MessageRepo
	Broadcasts    BroadcastRepo

	Identities  IdentityReader
	ActiveUsers ActiveUsersSource
	Enqueuer    BroadcastEnqueuer

	Tx    TxRunner
	Clock Clock
	IDs   IDs
	Audit AuditWriter

	Logger *slog.Logger
}

// Service implements every CNT use case plus the cross-domain Purger port.
type Service struct {
	bulletins     BulletinRepo
	conversations ConversationRepo
	messages      MessageRepo
	broadcasts    BroadcastRepo

	identities  IdentityReader
	activeUsers ActiveUsersSource
	enqueuer    BroadcastEnqueuer

	tx    TxRunner
	clock Clock
	ids   IDs
	audit AuditWriter

	logger *slog.Logger
}

// NewService wires the CNT use cases from explicit collaborators.
func NewService(deps Deps) *Service {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		bulletins: deps.Bulletins, conversations: deps.Conversations,
		messages: deps.Messages, broadcasts: deps.Broadcasts,
		identities: deps.Identities, activeUsers: deps.ActiveUsers, enqueuer: deps.Enqueuer,
		tx: deps.Tx, clock: deps.Clock, ids: deps.IDs, audit: deps.Audit, logger: logger,
	}
}

// authorize applies the 《权限与可见性》 policy table; handlers never inspect roles.
func (s *Service) authorize(actor Actor, action authz.Action) error {
	return authz.Authorize(actor.Principal(), action, authz.Attrs{})
}
