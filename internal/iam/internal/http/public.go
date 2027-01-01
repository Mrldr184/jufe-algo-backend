package http

// Public (anonymous) IAM endpoints: teacher invite registration, self password
// change, and the ORG-owned student claim registration seam.
//
// Implements the generated public StrictServerInterface on top of the IAM use
// cases; the HTTP layer stays thin (decode -> use case -> generated types).

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// ClaimRegistrar is the ORG-owned claim-registration use case (《用户与登录》). ORG
// implements it (users + memberships in one tx); cmd/server injects it here.
type ClaimRegistrar interface {
	RegisterClaim(ctx context.Context, input app.StudentRegistration) (app.User, error)
}

// PublicHandler implements every public StrictServerInterface operation.
type PublicHandler struct {
	session *SessionHandler
	reg     *app.RegistrationService
	profile *app.ProfileService
	claim   ClaimRegistrar
}

// NewPublicHandler builds the public handler. claim may be nil until ORG lands
// (the endpoint then answers 503 UNAVAILABLE instead of silently disappearing).
func NewPublicHandler(session *SessionHandler, reg *app.RegistrationService,
	profile *app.ProfileService, claim ClaimRegistrar) *PublicHandler {
	return &PublicHandler{session: session, reg: reg, profile: profile, claim: claim}
}

// iamPublicOps is the IAM-owned slice of the public contract.
//
// IAM no longer asserts the FULL generated interface: the public surface also includes
// plugin operations implemented by another domain, and the composition root merges the
// two handler sets. Asserting the narrow slice keeps the compile-time check where it
// belongs (IAM implements these five) without forcing IAM to stub operations it does not
// own.
type iamPublicOps interface {
	PostAuthSession(ctx context.Context, request publicapi.PostAuthSessionRequestObject) (publicapi.PostAuthSessionResponseObject, error)
	GetAuthSession(ctx context.Context, request publicapi.GetAuthSessionRequestObject) (publicapi.GetAuthSessionResponseObject, error)
	DeleteAuthSession(ctx context.Context, request publicapi.DeleteAuthSessionRequestObject) (publicapi.DeleteAuthSessionResponseObject, error)
	PostAuthClaimRegistration(ctx context.Context, request publicapi.PostAuthClaimRegistrationRequestObject) (publicapi.PostAuthClaimRegistrationResponseObject, error)
	PostAuthTeacherRegistration(ctx context.Context, request publicapi.PostAuthTeacherRegistrationRequestObject) (publicapi.PostAuthTeacherRegistrationResponseObject, error)
	PatchAuthPassword(ctx context.Context, request publicapi.PatchAuthPasswordRequestObject) (publicapi.PatchAuthPasswordResponseObject, error)
}

var _ iamPublicOps = (*PublicHandler)(nil)

// PostAuthTeacherRegistration creates a TEACHER account from an invite code.
func (h *PublicHandler) PostAuthTeacherRegistration(ctx context.Context,
	request publicapi.PostAuthTeacherRegistrationRequestObject) (publicapi.PostAuthTeacherRegistrationResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	user, err := h.reg.RegisterTeacher(ctx, app.TeacherRegistration{
		InviteCode: request.Body.InviteCode,
		Username:   request.Body.Username,
		Name:       request.Body.Name,
		Password:   request.Body.Password,
	})
	if err != nil {
		return nil, err
	}
	return publicapi.PostAuthTeacherRegistration201JSONResponse(userSummary(user)), nil
}

// PatchAuthPassword changes the caller's own password (public surface: the
// session cookie authenticates the request; CSRF is enforced by middleware).
func (h *PublicHandler) PatchAuthPassword(ctx context.Context,
	request publicapi.PatchAuthPasswordRequestObject) (publicapi.PatchAuthPasswordResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	userID := h.session.UserID(ctx)
	if userID == "" {
		return nil, problem.ErrUnauthenticated("请先登录。")
	}
	if err := h.profile.ChangePassword(ctx, userID, request.Body.CurrentPassword, request.Body.NewPassword); err != nil {
		return nil, err
	}
	return publicapi.PatchAuthPassword204Response{}, nil
}

// PostAuthClaimRegistration delegates to the ORG claim use case (《用户与登录》).
func (h *PublicHandler) PostAuthClaimRegistration(ctx context.Context,
	request publicapi.PostAuthClaimRegistrationRequestObject) (publicapi.PostAuthClaimRegistrationResponseObject, error) {
	if h.claim == nil {
		return nil, problem.ErrUnavailable("学生认领注册尚未接线（ORG 域交付后启用）。")
	}
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	user, err := h.claim.RegisterClaim(ctx, app.StudentRegistration{
		Username:  request.Body.Username,
		Name:      request.Body.Name,
		Password:  request.Body.Password,
		StudentID: request.Body.StudentId,
	})
	if err != nil {
		return nil, err
	}
	return publicapi.PostAuthClaimRegistration201JSONResponse(userSummary(user)), nil
}

// session operations delegate to the session handler.

// PostAuthSession implements POST /api/auth/session.
func (h *PublicHandler) PostAuthSession(ctx context.Context, request publicapi.PostAuthSessionRequestObject) (publicapi.PostAuthSessionResponseObject, error) {
	return h.session.PostAuthSession(ctx, request)
}

// GetAuthSession implements GET /api/auth/session.
func (h *PublicHandler) GetAuthSession(ctx context.Context, request publicapi.GetAuthSessionRequestObject) (publicapi.GetAuthSessionResponseObject, error) {
	return h.session.GetAuthSession(ctx, request)
}

// DeleteAuthSession implements DELETE /api/auth/session.
func (h *PublicHandler) DeleteAuthSession(ctx context.Context, request publicapi.DeleteAuthSessionRequestObject) (publicapi.DeleteAuthSessionResponseObject, error) {
	return h.session.DeleteAuthSession(ctx, request)
}

// userSummary maps the domain user onto the generated UserSummary schema.
func userSummary(user app.User) publicapi.UserSummary {
	id, err := uuid.Parse(user.ID)
	if err != nil {
		err = fmt.Errorf("invalid user id in db: %w", err)
		panic(err) // unreachable: ids are UUIDv7 by construction
	}
	avatar := user.AvatarURL
	return publicapi.UserSummary{
		Id:        openapi_types.UUID(id),
		Username:  user.Username,
		Name:      user.Name,
		Role:      publicapi.UserRole(user.Role),
		StudentId: user.StudentID,
		AvatarUrl: &avatar,
	}
}
