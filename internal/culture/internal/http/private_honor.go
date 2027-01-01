package http

import (
	"context"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	cultureapp "jufe-algo/internal/culture/app"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
)

// GetCultureHonors implements GET /api/culture/honors.
func (h *PrivateHandler) GetCultureHonors(ctx context.Context, request privateapi.GetCultureHonorsRequestObject) (privateapi.GetCultureHonorsResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	_ = actor // every signed-in user may read the honor wall
	limit, err := httpkit.DefaultLimits().ResolveOptionalDetail(request.Params.Limit, "limit 必须在 1..100。")
	if err != nil {
		return nil, err
	}
	var beforeAwardedOn *time.Time
	var beforeID string
	cursorParam := httpkit.StrOr(request.Params.Cursor)
	if cursorParam != "" {
		cursor, decodeErr := decodeHonorCursor(cursorParam)
		if decodeErr != nil {
			return nil, decodeErr
		}
		beforeAwardedOn = cursor.AwardedOn
		beforeID = cursor.ID
	}
	page, err := h.service.ListHonors(ctx, limit, beforeAwardedOn, beforeID)
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	items := make([]privateapi.CultureHonor, 0, len(page.Items))
	for _, view := range page.Items {
		items = append(items, toHonor(view))
	}
	self := honorListURL(limit, cursorParam)
	result := privateapi.CultureHonorsPage{
		Items: items, Self: self, First: honorListURL(limit, ""),
	}
	if next := nextHonorCursor(page.Items, page.HasMore); next != "" {
		link := honorListURL(limit, next)
		result.Next = &link
	}
	return privateapi.GetCultureHonors200JSONResponse(result), nil
}

// nextHonorCursor encodes the last honor of a page for the "next" link.
func nextHonorCursor(items []cultureapp.HonorView, hasMore bool) string {
	if !hasMore || len(items) == 0 {
		return ""
	}
	last := items[len(items)-1].Honor
	var awardedOn *time.Time
	if last.AwardedOn != nil {
		normalized := dateOnly(*last.AwardedOn)
		awardedOn = &normalized
	}
	return encodeCursor(honorCursor{AwardedOn: awardedOn, ID: last.ID})
}

// GetCultureHonor implements GET /api/culture/honors/{id}.
func (h *PrivateHandler) GetCultureHonor(ctx context.Context, request privateapi.GetCultureHonorRequestObject) (privateapi.GetCultureHonorResponseObject, error) {
	if _, err := authz.FromContext(ctx); err != nil {
		return nil, err
	}
	view, err := h.service.GetHonor(ctx, request.Id.String())
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	return privateapi.GetCultureHonor200JSONResponse(toHonor(view)), nil
}

// PostCultureHonor implements POST /api/culture/honors (honor_write only).
func (h *PrivateHandler) PostCultureHonor(ctx context.Context, request privateapi.PostCultureHonorRequestObject) (privateapi.PostCultureHonorResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	body := request.Body
	input := cultureapp.CreateHonorInput{
		ContestName: body.ContestName, AwardLevel: body.AwardLevel,
		MemberUserIDs:      toMemberIDStrings(body.MemberUserIds),
		AwardedOn:          toTimePtr(body.AwardedOn),
		CertificateAssetID: uuidStringPtr(body.CertificateAssetId),
		ArticleID:          uuidStringPtr(body.ArticleId), Link: body.Link,
	}
	view, err := h.service.CreateHonor(ctx, actor, input)
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	location := "/api/culture/honors/" + view.Honor.ID
	return privateapi.PostCultureHonor201JSONResponse{
		Body:    toHonor(view),
		Headers: privateapi.PostCultureHonor201ResponseHeaders{Location: &location},
	}, nil
}

// PatchCultureHonor implements PATCH /api/culture/honors/{id} (honor_write only).
func (h *PrivateHandler) PatchCultureHonor(ctx context.Context, request privateapi.PatchCultureHonorRequestObject) (privateapi.PatchCultureHonorResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	body := request.Body
	input := cultureapp.UpdateHonorInput{
		ContestName: body.ContestName, AwardLevel: body.AwardLevel,
		AwardedOn: toTimePtr(body.AwardedOn), CertificateAssetID: uuidStringPtr(body.CertificateAssetId),
		ArticleID: uuidStringPtr(body.ArticleId), Link: body.Link,
	}
	if body.MemberUserIds != nil {
		members := toMemberIDStrings(*body.MemberUserIds)
		input.MemberUserIDs = &members
	}
	view, err := h.service.UpdateHonor(ctx, actor, request.Id.String(), input)
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	return privateapi.PatchCultureHonor200JSONResponse(toHonor(view)), nil
}

// DeleteCultureHonor implements DELETE /api/culture/honors/{id} (honor_write only).
func (h *PrivateHandler) DeleteCultureHonor(ctx context.Context, request privateapi.DeleteCultureHonorRequestObject) (privateapi.DeleteCultureHonorResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.service.DeleteHonor(ctx, actor, request.Id.String()); err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	return privateapi.DeleteCultureHonor204Response{}, nil
}

// toMemberIDStrings renders generated UUID slices as domain id strings.
func toMemberIDStrings(ids []openapi_types.UUID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, id.String())
	}
	return out
}
