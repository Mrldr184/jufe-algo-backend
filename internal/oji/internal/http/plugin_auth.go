package http

// OJI plugin authorization endpoints (W3d slice A; 《数据从哪里来》).
//
// This is a THIN adapter: no SQL, no hashing and no state machine here — the app
// service owns all of that. The only credential material that crosses this layer is
// the three plaintext exits the contract allows, each exactly once:
//
//   - claim_code  -> POST /api/plugin-authorizations (201 body)
//   - plugin_code -> POST /api/plugin/claims (200 body)
//   - token       -> POST /api/plugin/tokens (200 body)
//
// List and revoke responses are credential-free by construction: the app type carries
// hashes only, and the generated PluginAuthorization schema has no credential fields.

import (
	"context"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
)

// PluginAuthUseCase is the narrow plugin surface this adapter needs.
type PluginAuthUseCase interface {
	CreateGrant(ctx context.Context, actor authz.Principal,
		platform, challenge, clientKind, clientVersion, riskVersion string) (app.PluginGrant, error)
	List(ctx context.Context, actor authz.Principal) ([]app.PluginAuthorization, error)
	Revoke(ctx context.Context, actor authz.Principal, id string) error
	Claim(ctx context.Context, claimCode string) (app.ClaimResult, error)
	Exchange(ctx context.Context, in app.TokenRequest) (app.TokenResult, error)
}

// PluginAuthHandler implements the plugin slice: 3 private + 2 public operations.
//
// Only the private three may call principal: the public operations (claim, token)
// run on the public surface, where no principal is resolved and none is needed.
type PluginAuthHandler struct {
	auth  PluginAuthUseCase
	clock app.Clock
}

// NewPluginAuthHandler builds the handler from narrow ports.
func NewPluginAuthHandler(auth PluginAuthUseCase, clk app.Clock) *PluginAuthHandler {
	if clk == nil {
		clk = clock.System{}
	}
	return &PluginAuthHandler{auth: auth, clock: clk}
}

// principal returns the caller the platform router resolved for this request (same
// seam as the binding handler).
func (h *PluginAuthHandler) principal(ctx context.Context) (authz.Principal, error) {
	return authz.FromContext(ctx)
}

// PostPluginAuthorization issues a PENDING authorization (201 + Location).
//
// claim_code is shown in this response and nowhere else; the list endpoint never
// returns it, and the service stores only its SHA-256.
func (h *PluginAuthHandler) PostPluginAuthorization(ctx context.Context,
	request privateapi.PostPluginAuthorizationRequestObject) (privateapi.PostPluginAuthorizationResponseObject, error) {
	actor, err := h.principal(ctx)
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, errMissingBody
	}
	grant, err := h.auth.CreateGrant(ctx, actor,
		string(request.Body.Platform), request.Body.CodeChallenge,
		derefString(request.Body.ClientKind), derefString(request.Body.ClientVersion),
		derefString(request.Body.RiskVersion))
	if err != nil {
		return nil, err
	}
	claimCode := grant.ClaimCode
	location := "/api/plugin-authorizations/" + grant.Authorization.ID
	return privateapi.PostPluginAuthorization201JSONResponse{
		Body: privateapi.PluginAuthorizationGrant{
			Id:                 openapi_types.UUID(mustUUID(grant.Authorization.ID)),
			Platform:           privateapi.PluginPlatform(grant.Authorization.Platform),
			AuthorizationUrl:   grant.AuthorizationURL,
			ClaimCode:          &claimCode,
			ClaimCodeExpiresAt: timeValue(grant.Authorization.CodeExpiresAt),
		},
		Headers: privateapi.PostPluginAuthorization201ResponseHeaders{Location: &location},
	}, nil
}

// GetPluginAuthorizations lists the caller's authorizations (no credentials).
func (h *PluginAuthHandler) GetPluginAuthorizations(ctx context.Context,
	_ privateapi.GetPluginAuthorizationsRequestObject) (privateapi.GetPluginAuthorizationsResponseObject, error) {
	actor, err := h.principal(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := h.auth.List(ctx, actor)
	if err != nil {
		return nil, err
	}
	items := make([]privateapi.PluginAuthorization, 0, len(rows))
	now := h.clock.Now()
	for _, row := range rows {
		items = append(items, pluginAuthorizationJSON(row, now))
	}
	return privateapi.GetPluginAuthorizations200JSONResponse(
		privateapi.PluginAuthorizationsResponse{Items: items}), nil
}

// DeletePluginAuthorization revokes one authorization (idempotent 204 on replay).
func (h *PluginAuthHandler) DeletePluginAuthorization(ctx context.Context,
	request privateapi.DeletePluginAuthorizationRequestObject) (privateapi.DeletePluginAuthorizationResponseObject, error) {
	actor, err := h.principal(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.auth.Revoke(ctx, actor, uuid.UUID(request.Id).String()); err != nil {
		return nil, err
	}
	return privateapi.DeletePluginAuthorization204Response{}, nil
}

// PostPluginClaim exchanges the one-time claim_code for the one-time plugin code.
//
// No session is required (the plugin window is authenticated by possession of the
// claim code), so the handler must not call principal().
func (h *PluginAuthHandler) PostPluginClaim(ctx context.Context,
	request publicapi.PostPluginClaimRequestObject) (publicapi.PostPluginClaimResponseObject, error) {
	if request.Body == nil {
		return nil, errMissingBody
	}
	result, err := h.auth.Claim(ctx, request.Body.ClaimCode)
	if err != nil {
		return nil, err
	}
	code := result.Code
	method := publicapi.S256
	return publicapi.PostPluginClaim200JSONResponse(publicapi.PluginClaimResponse{
		PluginCode:      &code,
		ExpiresAt:       result.ExpiresAt,
		ChallengeMethod: &method,
	}), nil
}

// PostPluginToken verifies PKCE and issues the device token (no session required).
func (h *PluginAuthHandler) PostPluginToken(ctx context.Context,
	request publicapi.PostPluginTokenRequestObject) (publicapi.PostPluginTokenResponseObject, error) {
	if request.Body == nil {
		return nil, errMissingBody
	}
	result, err := h.auth.Exchange(ctx, app.TokenRequest{
		Code:          request.Body.Code,
		CodeVerifier:  request.Body.CodeVerifier,
		ClientKind:    request.Body.ClientKind,
		ClientVersion: request.Body.ClientVersion,
		RiskVersion:   request.Body.RiskVersion,
	})
	if err != nil {
		return nil, err
	}
	token := result.Token
	return publicapi.PostPluginToken200JSONResponse(publicapi.PluginTokenResponse{
		Token:       &token,
		ExpiresAt:   result.ExpiresAt,
		Scope:       result.Scope,
		RiskVersion: result.RiskVersion,
	}), nil
}

// pluginAuthorizationJSON maps one stored row onto the contract shape. effective_status
// is derived from the server clock with the same rule the overview and sync use.
func pluginAuthorizationJSON(row app.PluginAuthorization, now time.Time) privateapi.PluginAuthorization {
	createdAt := row.CreatedAt
	return privateapi.PluginAuthorization{
		Id:              openapi_types.UUID(mustUUID(row.ID)),
		Platform:        privateapi.PluginPlatform(row.Platform),
		Status:          privateapi.PluginAuthorizationStatus(row.Status),
		EffectiveStatus: privateapi.PluginAuthorizationEffectiveStatus(domain.EffectiveAuthorizationStatus(row, now)),
		Scope:           row.Scope,
		ClientKind:      row.ClientKind,
		ClientVersion:   row.ClientVersion,
		RiskVersion:     row.RiskVersion,
		ExpiresAt:       row.ExpiresAt,
		LastUsedAt:      row.LastUsedAt,
		RevokedAt:       row.RevokedAt,
		CreatedAt:       &createdAt,
	}
}

// derefString normalizes an optional request field to the service's string form.
func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// timeValue flattens the optional expiry the service always sets for a fresh grant.
func timeValue(value *time.Time) time.Time {
	if value == nil {
		return time.Time{}
	}
	return *value
}
