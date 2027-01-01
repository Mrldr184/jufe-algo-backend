package app

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"

	"jufe-algo/internal/culture/internal/domain"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/tx"
)

// Service owns every CUL use case. One instance is built by module.New.
type Service struct {
	articles     ArticleRepo
	interactions InteractionRepo
	assets       AssetRepo
	honors       HonorRepo
	iam          iamapp.UserDirectory
	audit        audit.Writer
	clock        clock.Clock
	ids          ids.Source
	tx           tx.Runner
	uploadDir    string
	logger       *slog.Logger
}

// Deps is the explicit collaborator set for NewService (no package state).
type Deps struct {
	Articles     ArticleRepo
	Interactions InteractionRepo
	Assets       AssetRepo
	Honors       HonorRepo
	IAM          iamapp.UserDirectory
	Audit        audit.Writer
	Clock        clock.Clock
	IDs          ids.Source
	Tx           tx.Runner
	UploadDir    string
	Logger       *slog.Logger
}

// NewService builds the use-case layer.
func NewService(deps Deps) *Service {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		articles: deps.Articles, interactions: deps.Interactions, assets: deps.Assets,
		honors: deps.Honors, iam: deps.IAM, audit: deps.Audit, clock: deps.Clock,
		ids: deps.IDs, tx: deps.Tx, uploadDir: deps.UploadDir, logger: logger,
	}
}

// isStaff reports the staff surface (assistant/teacher/admin).
func (s *Service) isStaff(actor authz.Principal) bool {
	switch actor.Role {
	case authz.RoleAssistant, authz.RoleAdmin, authz.RoleTeacher:
		return true
	default:
		return false
	}
}

// can consults the single authz policy table (《权限与可见性》).
func (s *Service) can(actor authz.Principal, action authz.Action) bool {
	return authz.Can(actor, action, authz.Attrs{})
}

// pendingAudit is one audit row queued until the business transaction commits.
type pendingAudit struct {
	Action     string
	TargetType string
	TargetID   string
	Detail     map[string]any
}

// writeAudits emits best-effort audit rows after the tx (ADR-009). Detail holds
// ids/field names only, never article bodies.
func (s *Service) writeAudits(ctx context.Context, actor authz.Principal, entries []pendingAudit) {
	for _, entry := range entries {
		detail := json.RawMessage("{}")
		if len(entry.Detail) > 0 {
			if encoded, err := json.Marshal(entry.Detail); err == nil {
				detail = encoded
			}
		}
		var actorID *uuid.UUID
		if parsed, err := uuid.Parse(actor.UserID); err == nil {
			actorID = &parsed
		}
		targetType := entry.TargetType
		if targetType == "" {
			targetType = "culture_article"
		}
		audit.BestEffort(ctx, s.logger, s.audit, audit.Entry{
			ActorID: actorID, ActorName: actor.Name, ActorRole: string(actor.Role),
			Action: entry.Action, TargetType: targetType, TargetID: entry.TargetID,
			Detail: detail, RequestID: problem.TraceID(ctx),
		})
	}
}

// detailFor attaches the caller's like/favorite state to an article.
func (s *Service) detailFor(ctx context.Context, actor authz.Principal, article domain.Article) (ArticleDetail, error) {
	liked, err := s.interactions.LikeExists(ctx, article.ID, actor.UserID)
	if err != nil {
		return ArticleDetail{}, err
	}
	favorited, err := s.interactions.FavoriteExists(ctx, article.ID, actor.UserID)
	if err != nil {
		return ArticleDetail{}, err
	}
	return ArticleDetail{Article: article, Liked: liked, Favorited: favorited}, nil
}
