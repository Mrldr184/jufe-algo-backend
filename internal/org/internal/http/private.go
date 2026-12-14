// Package http adapts ORG use cases to the generated private/public contracts.
//
// Handlers are thin by design (《代码怎么组织》): decode -> use case -> response mapping.
// They never touch SQL and never import repo; domain errors are translated to
// problem+json errors and rendered by the composition root's ErrorEncoder.
//
// Per-resource operations live in class_http.go / roster_http.go; this file holds
// the handler assembly, session-principal resolution and the shared pagination
// helpers (kept small per appendix I's file-size budget).
package http

import (
	"context"
	"sort"

	privateapi "jufe-algo/api/gen/go/private"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// PrivateHandler implements exactly the class/roster operations of the private
// contract (IAM keeps the user/password operations).
//
// The composition root embeds this handler next to IAM's; per-domain handlers
// only implement their own operations, so no full-interface assertion here.
type PrivateHandler struct {
	classes     *orgapp.ClassService
	roster      *orgapp.RosterService
	rosterAdmin *orgapp.RosterAdminService
	reader      *orgapp.Reader
	users       orgapp.UserReader
	sessions    SessionReader
}

// SessionReader exposes the authenticated session user id.
//
// Implemented by platform/session.Manager. The interface stays local so the
// handler is testable with a fake and the ORG domain never imports scs.
type SessionReader interface {
	UserID(ctx context.Context) string
}

// NewPrivateHandler wires the ORG private handler.
func NewPrivateHandler(classes *orgapp.ClassService, roster *orgapp.RosterService,
	rosterAdmin *orgapp.RosterAdminService, reader *orgapp.Reader, users orgapp.UserReader,
	sessions SessionReader) *PrivateHandler {
	return &PrivateHandler{classes: classes, roster: roster, rosterAdmin: rosterAdmin,
		reader: reader, users: users, sessions: sessions}
}

// actor resolves the real operator of a management write from the session.
//
// Audit attribution must name the actual user (《班级与名单》 #4 / ADR-009): the id,
// name snapshot and role come from IAM's reader, the request id from the
// middleware. The session-version middleware normally rejects stale sessions
// first; a session that no longer resolves to a user is treated as anonymous.
func (h *PrivateHandler) actor(ctx context.Context) (orgapp.Actor, error) {
	userID := h.sessions.UserID(ctx)
	if userID == "" {
		return orgapp.Actor{}, problem.ErrUnauthenticated("请先登录。")
	}
	if h.users == nil {
		return orgapp.Actor{}, problem.ErrUnavailable("用户读取端口未接线。")
	}
	summaries, err := h.users.GetUsersByIDs(ctx, []string{userID})
	if err != nil {
		return orgapp.Actor{}, err
	}
	if len(summaries) == 0 {
		return orgapp.Actor{}, problem.ErrUnauthenticated("请先登录。")
	}
	user := summaries[0]
	name := user.Name
	if name == "" {
		name = user.Username
	}
	return orgapp.Actor{ID: user.ID, Name: name, Role: user.Role, RequestID: problem.TraceID(ctx)}, nil
}

// authorize resolves the operator and enforces one authz action BEFORE the
// handler touches a resource. It is the single authorization point for the six
// ORG management writes (《权限与可见性》: classes.write / roster.write are ADMIN-only),
// so an unauthorized caller gets 403 without learning whether the id exists.
func (h *PrivateHandler) authorize(ctx context.Context, action authz.Action) (orgapp.Actor, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return orgapp.Actor{}, err
	}
	if err := authz.Authorize(
		authz.Principal{UserID: actor.ID, Role: authz.Role(actor.Role)},
		action, authz.Attrs{}); err != nil {
		return orgapp.Actor{}, err
	}
	return actor, nil
}

// paginationLimit clamps the contract limit (1..100, default 20).
func paginationLimit(raw *privateapi.Limit) (int, error) {
	if raw == nil {
		return 20, nil
	}
	limit := int(*raw)
	if limit < 1 || limit > 100 {
		return 0, problem.ErrInvalid("limit 必须在 1..100。")
	}
	return limit, nil
}

// cursorStart resolves the member-list cursor to a slice offset.
func cursorStart(sortedIDs []string, cursor *privateapi.Cursor) (int, error) {
	if cursor == nil || *cursor == "" {
		return 0, nil
	}
	_, id, err := decodeCursor(*cursor)
	if err != nil {
		return 0, err
	}
	idx := sort.SearchStrings(sortedIDs, id)
	if idx < len(sortedIDs) && sortedIDs[idx] == id {
		return idx + 1, nil
	}
	return idx, nil
}
