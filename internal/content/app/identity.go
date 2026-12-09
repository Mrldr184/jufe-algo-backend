package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"jufe-algo/internal/content/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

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

// Identify resolves the session user into an Actor. A malformed, missing or
// deleted session user is 401 (the session middleware normally catches deleted
// accounts first; this is the handler-layer safety net).
func (s *Service) Identify(ctx context.Context, userID string) (Actor, error) {
	id, err := uuid.Parse(userID)
	if err != nil {
		return Actor{}, problem.ErrUnauthenticated("请先登录。")
	}
	summaries, err := s.identities.GetUsersByIDs(ctx, []string{userID})
	if err != nil {
		return Actor{}, fmt.Errorf("content: identify session user: %w", err)
	}
	if len(summaries) != 1 || summaries[0].ID != userID {
		return Actor{}, problem.ErrUnauthenticated("登录状态已失效。")
	}
	name := summaries[0].Name
	if name == "" {
		name = summaries[0].Username
	}
	return Actor{ID: id, Name: name, Role: authz.Role(summaries[0].Role)}, nil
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
