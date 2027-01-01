// Package http is IAM's thin HTTP adapter: decode -> use case -> generated types.
//
// It implements the generated public StrictServerInterface session operations
// (api/gen/go/public). No SQL, no business rules here (《代码怎么组织》 #6).
package http

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/httpkit"
)

// SessionHandler implements the session operations of the public contract.
type SessionHandler struct {
	service *app.Service
}

// NewSessionHandler builds the handler around the IAM login service.
func NewSessionHandler(service *app.Service) *SessionHandler {
	return &SessionHandler{service: service}
}

// UserID exposes the current session user id to sibling public handlers.
func (h *SessionHandler) UserID(ctx context.Context) string { return h.service.UserID(ctx) }

// PostAuthSession verifies credentials and starts the session (《用户与登录》 #1).
func (h *SessionHandler) PostAuthSession(ctx context.Context, request publicapi.PostAuthSessionRequestObject) (publicapi.PostAuthSessionResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	// remember is optional and defaults to false: a browser-session cookie with the
	// 30 minute idle window, exactly ADR-001 (ADR-030 adds the opt-in variant).
	remember := request.Body.Remember != nil && *request.Body.Remember
	result, err := h.service.Login(ctx, app.Credentials{
		Username: request.Body.Username, Password: request.Body.Password,
	}, remember)
	if err != nil {
		return nil, err
	}
	return publicapi.PostAuthSession200JSONResponse{
		Body:    sessionBody(result.User, result.CSRFToken),
		Headers: publicapi.PostAuthSession200ResponseHeaders{CacheControl: noStore()},
	}, nil
}

// GetAuthSession returns the current session or 401 (《用户与登录》 #2).
func (h *SessionHandler) GetAuthSession(ctx context.Context, _ publicapi.GetAuthSessionRequestObject) (publicapi.GetAuthSessionResponseObject, error) {
	current, err := h.service.Current(ctx)
	if err != nil {
		return nil, err
	}
	return publicapi.GetAuthSession200JSONResponse{
		Body:    sessionBody(current.User, current.CSRFToken),
		Headers: publicapi.GetAuthSession200ResponseHeaders{CacheControl: noStore()},
	}, nil
}

// DeleteAuthSession destroys the session; idempotent (《用户与登录》 #3).
func (h *SessionHandler) DeleteAuthSession(ctx context.Context, _ publicapi.DeleteAuthSessionRequestObject) (publicapi.DeleteAuthSessionResponseObject, error) {
	if err := h.service.Logout(ctx); err != nil {
		return nil, err
	}
	return publicapi.DeleteAuthSession204Response{}, nil
}

// sessionBody maps the domain user onto the generated Session schema.
func sessionBody(user app.User, csrfToken string) publicapi.Session {
	id := uuid.MustParse(user.ID)
	avatar := user.AvatarURL
	return publicapi.Session{
		CsrfToken:          csrfToken,
		MustChangePassword: user.MustChangePassword(),
		User: publicapi.UserSummary{
			Id:        openapi_types.UUID(id),
			Username:  user.Username,
			Name:      user.Name,
			Role:      publicapi.UserRole(user.Role),
			StudentId: user.StudentID,
			AvatarUrl: &avatar,
		},
	}
}

// noStore marks session responses as uncacheable (contract documents it).
func noStore() *string {
	value := "no-store"
	return &value
}

// ensure net/http stays a direct dependency of this adapter (status helpers).
var _ = http.StatusOK
