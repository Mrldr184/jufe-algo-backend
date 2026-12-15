package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"jufe-algo/internal/culture/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// Actor is the authenticated caller: id, role and display-name snapshot.
type Actor struct {
	UserID string
	Role   authz.Role
	Name   string
}

// Service owns every CUL use case. One instance is built by module.New.
type Service struct {
	articles     ArticleRepo
	interactions InteractionRepo
	assets       AssetRepo
	honors       HonorRepo
	iam          IAMReader
	audit        audit.Writer
	clock        Clock
	ids          IDGenerator
	tx           TxRunner
	uploadDir    string
	logger       *slog.Logger
}

// Deps is the explicit collaborator set for NewService (no package state).
type Deps struct {
	Articles     ArticleRepo
	Interactions InteractionRepo
	Assets       AssetRepo
	Honors       HonorRepo
	IAM          IAMReader
	Audit        audit.Writer
	Clock        Clock
	IDs          IDGenerator
	Tx           TxRunner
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

// ResolveActor loads the session user's role and display name in one lookup.
func (s *Service) ResolveActor(ctx context.Context, userID string) (Actor, error) {
	if strings.TrimSpace(userID) == "" {
		return Actor{}, problem.ErrUnauthenticated("请先登录。")
	}
	if s.iam == nil {
		return Actor{}, problem.ErrUnavailable("用户读取端口未接线。")
	}
	summaries, err := s.iam.GetUsersByIDs(ctx, []string{userID})
	if err != nil {
		return Actor{}, fmt.Errorf("culture: resolve actor: %w", err)
	}
	if len(summaries) == 0 {
		return Actor{}, problem.ErrUnauthenticated("账号不存在或已被删除。")
	}
	summary := summaries[0]
	name := strings.TrimSpace(summary.Name)
	if name == "" {
		name = summary.Username
	}
	return Actor{UserID: summary.ID, Role: authz.Role(summary.Role), Name: name}, nil
}

// isStaff reports the staff surface (assistant/teacher/admin).
func (s *Service) isStaff(actor Actor) bool {
	switch actor.Role {
	case authz.RoleAssistant, authz.RoleAdmin, authz.RoleTeacher:
		return true
	default:
		return false
	}
}

// can consults the single authz policy table (《权限与可见性》).
func (s *Service) can(actor Actor, action authz.Action) bool {
	return authz.Can(authz.Principal{UserID: actor.UserID, Role: actor.Role}, action, authz.Attrs{})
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
func (s *Service) writeAudits(ctx context.Context, actor Actor, entries []pendingAudit) {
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
func (s *Service) detailFor(ctx context.Context, actor Actor, article domain.Article) (ArticleDetail, error) {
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
