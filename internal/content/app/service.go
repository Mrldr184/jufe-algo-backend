package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"jufe-algo/internal/content/internal/domain"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/tx"
)

// Deps are the collaborators module.go injects into the CNT use cases.
type Deps struct {
	Bulletins     BulletinRepo
	Conversations ConversationRepo
	Messages      MessageRepo
	Broadcasts    BroadcastRepo

	Identities  iamapp.UserDirectory
	ActiveUsers ActiveUsersSource
	Enqueuer    BroadcastEnqueuer

	Tx    tx.Runner
	Clock clock.Clock
	IDs   ids.Source
	Audit AuditWriter

	Logger *slog.Logger
}

// Service implements every CNT use case plus the cross-domain Purger port.
type Service struct {
	bulletins     BulletinRepo
	conversations ConversationRepo
	messages      MessageRepo
	broadcasts    BroadcastRepo

	identities  iamapp.UserDirectory
	activeUsers ActiveUsersSource
	enqueuer    BroadcastEnqueuer

	tx    tx.Runner
	clock clock.Clock
	ids   ids.Source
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
func (s *Service) authorize(actor authz.Principal, action authz.Action) error {
	return authz.Authorize(actor, action, authz.Attrs{})
}

// ValidateActor rejects a malformed caller id with the same 401 as the use
// cases, so read handlers fail before parameter validation or any query.
func ValidateActor(actor authz.Principal) error {
	_, err := actor.UserUUID()
	return err
}

// writeAudit emits one best-effort audit row (ADR-009: never fails business work).
func writeAudit(ctx context.Context, logger *slog.Logger, writer AuditWriter, actor authz.Principal,
	action, targetType, targetID string, detail any) {
	entry := audit.Entry{
		ActorName: actor.Name, ActorRole: string(actor.Role),
		Action: action, TargetType: targetType, TargetID: targetID,
		RequestID: problem.TraceID(ctx),
	}
	if id, err := uuid.Parse(actor.UserID); err == nil {
		entry.ActorID = &id
	}
	if detail != nil {
		if raw, err := json.Marshal(detail); err == nil {
			entry.Detail = raw
		}
	}
	audit.BestEffort(ctx, logger, writer, entry)
}

// titleDetail is the only free-form audit payload CNT writes: the title length,
// never the body (《文化与公告》 audit redaction).
func titleDetail(title string) map[string]any {
	return map[string]any{"title_length": utf8.RuneCountInString(title)}
}

// AsProblem translates CNT rule failures into problem+json errors exactly once
// at the boundary. Errors that are not domain failures (authz, infra) pass
// through untouched.
func AsProblem(err error) error {
	var ruleErr *domain.Error
	if !errors.As(err, &ruleErr) {
		return err
	}
	switch ruleErr.Code {
	case domain.CodeInvalidArgument:
		return problem.ErrInvalid(ruleErr.Message)
	case domain.CodeUnprocessable:
		return problem.ErrUnprocessable(ruleErr.Message)
	case domain.CodeNotFound:
		return problem.ErrNotFound(ruleErr.Message)
	default:
		return err
	}
}

// userNameMap loads display names in one IAM batch query per page (no N+1).
func (s *Service) userNameMap(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	names := make(map[uuid.UUID]string, len(ids))
	if len(ids) == 0 {
		return names, nil
	}
	raw := make([]string, 0, len(ids))
	for _, id := range ids {
		raw = append(raw, id.String())
	}
	summaries, err := s.identities.GetUsersByIDs(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("content: load user summaries: %w", err)
	}
	for _, summary := range summaries {
		id, parseErr := uuid.Parse(summary.ID)
		if parseErr != nil {
			continue
		}
		names[id] = summary.Name
	}
	return names, nil
}

// validatePeer rejects missing, deleted or DISABLED peers with 404 (never leak
// account state, openapi PostConversation).
func (s *Service) validatePeer(ctx context.Context, peerID uuid.UUID) (UserSummary, error) {
	summaries, err := s.identities.GetUsersByIDs(ctx, []string{peerID.String()})
	if err != nil {
		return UserSummary{}, fmt.Errorf("content: load peer: %w", err)
	}
	if len(summaries) != 1 || summaries[0].ID != peerID.String() {
		return UserSummary{}, domain.NotFound("用户不存在。")
	}
	peer := summaries[0]
	if peer.Status == "DISABLED" {
		return UserSummary{}, domain.NotFound("用户不存在。")
	}
	return peer, nil
}

type ReportStore interface {
	BulletinsCreated(ctx context.Context, from, to time.Time) (int64, error)
}

type ReportService struct{ store ReportStore }

func NewReportService(store ReportStore) *ReportService { return &ReportService{store: store} }

func (s *ReportService) ReportBulletins(ctx context.Context, from, to time.Time) (int64, error) {
	return s.store.BulletinsCreated(ctx, from, to)
}
