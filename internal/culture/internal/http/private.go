package http

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	cultureapp "jufe-algo/internal/culture/app"
	"jufe-algo/internal/culture/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// SessionReader is the narrow session seam (implemented by platform/session.Manager).
type SessionReader interface {
	UserID(ctx context.Context) string
}

// PrivateHandler implements the CUL operations of the generated private contract.
// The composition root embeds it next to the other per-domain handlers, so this
// type deliberately implements only culture methods.
type PrivateHandler struct {
	service  *cultureapp.Service
	sessions SessionReader
}

// NewPrivateHandler wires the CUL private handler.
func NewPrivateHandler(service *cultureapp.Service, sessions SessionReader) *PrivateHandler {
	return &PrivateHandler{service: service, sessions: sessions}
}

// actor resolves the session principal (401 when anonymous/deleted).
func (h *PrivateHandler) actor(ctx context.Context) (cultureapp.Actor, error) {
	return h.service.ResolveActor(ctx, h.sessions.UserID(ctx))
}

// GetCultureArticles implements GET /api/culture/articles.
func (h *PrivateHandler) GetCultureArticles(ctx context.Context, request privateapi.GetCultureArticlesRequestObject) (privateapi.GetCultureArticlesResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	limit, err := paginationLimit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	favorited, err := favoriteFilter(request.Params.Favorited)
	if err != nil {
		return nil, err
	}
	query := cultureapp.ListArticlesQuery{PageSize: limit, Pinned: request.Params.Pinned, Favorited: favorited}
	if request.Params.Status != nil {
		query.Status = string(*request.Params.Status)
	}
	if request.Params.Category != nil {
		query.Category = string(*request.Params.Category)
	}
	effective := query.Status
	if effective == "" {
		effective = domain.StatusPublished
	}
	cursorParam := stringOrEmpty(request.Params.Cursor)
	if cursorParam != "" {
		cursor, decodeErr := decodeArticleCursor(cursorParam, effective == domain.StatusPublished)
		if decodeErr != nil {
			return nil, decodeErr
		}
		query.BeforeID = cursor.ID
		if effective == domain.StatusPublished {
			query.BeforePinned = cursor.Pinned != nil && *cursor.Pinned
			query.BeforeSortAt = cursor.SortAt
		} else {
			query.BeforeCreatedAt = cursor.CreatedAt
		}
	}
	page, err := h.service.ListArticles(ctx, actor, query)
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	items := make([]privateapi.CultureArticleListItem, 0, len(page.Items))
	for _, article := range page.Items {
		items = append(items, toArticleListItem(article))
	}
	self := articleListURL(limit, query.Status, query.Category, favorited, query.Pinned, cursorParam)
	result := privateapi.CultureArticlesPage{
		Items: items, Self: self,
		First: articleListURL(limit, query.Status, query.Category, favorited, query.Pinned, ""),
		Last:  self,
	}
	if next := nextArticleCursor(page.Items, page.HasMore, effective == domain.StatusPublished); next != "" {
		link := articleListURL(limit, query.Status, query.Category, favorited, query.Pinned, next)
		result.Next = &link
	}
	return privateapi.GetCultureArticles200JSONResponse(result), nil
}

// favoriteFilter validates the favorited query enum. The generated enum type
// Validate()s nothing and the query binder accepts any string, so this is the
// only gate: "me" is the sole accepted value, everything else is 400.
func favoriteFilter(raw *privateapi.GetCultureArticlesParamsFavorited) (string, error) {
	if raw == nil {
		return "", nil
	}
	favorited, err := domain.ValidateListFavorited(string(*raw))
	if err != nil {
		return "", cultureapp.AsProblem(err)
	}
	return favorited, nil
}

// nextArticleCursor encodes the last item of a page for the "next" link.
func nextArticleCursor(items []domain.Article, hasMore, published bool) string {
	if !hasMore || len(items) == 0 {
		return ""
	}
	last := items[len(items)-1]
	if published {
		if last.SortAt == nil {
			return ""
		}
		pinned := last.Pinned
		return encodeCursor(articleCursor{Pinned: &pinned, SortAt: last.SortAt, ID: last.ID})
	}
	created := last.CreatedAt
	return encodeCursor(articleCursor{CreatedAt: &created, ID: last.ID})
}

// GetCultureArticle implements GET /api/culture/articles/{id}.
func (h *PrivateHandler) GetCultureArticle(ctx context.Context, request privateapi.GetCultureArticleRequestObject) (privateapi.GetCultureArticleResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	detail, err := h.service.GetArticle(ctx, actor, request.Id.String())
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	return privateapi.GetCultureArticle200JSONResponse(toArticleDetail(detail)), nil
}

// PostCultureArticle implements POST /api/culture/articles.
func (h *PrivateHandler) PostCultureArticle(ctx context.Context, request privateapi.PostCultureArticleRequestObject) (privateapi.PostCultureArticleResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	body := request.Body
	input := cultureapp.CreateArticleInput{
		Category: string(body.Category), Title: body.Title, Summary: body.Summary,
		ContentMD: body.ContentMd, CoverAssetID: uuidStringPtr(body.CoverAssetId),
	}
	if body.Tags != nil {
		input.Tags = *body.Tags
	}
	detail, err := h.service.CreateArticle(ctx, actor, input)
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	location := "/api/culture/articles/" + detail.Article.ID
	return privateapi.PostCultureArticle201JSONResponse{
		Body:    toArticleDetail(detail),
		Headers: privateapi.PostCultureArticle201ResponseHeaders{Location: &location},
	}, nil
}

// PatchCultureArticle implements PATCH /api/culture/articles/{id}.
func (h *PrivateHandler) PatchCultureArticle(ctx context.Context, request privateapi.PatchCultureArticleRequestObject) (privateapi.PatchCultureArticleResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	detail, err := h.service.UpdateArticle(ctx, actor, request.Id.String(), updateArticleInput(*request.Body))
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	return privateapi.PatchCultureArticle200JSONResponse(toArticleDetail(detail)), nil
}

// updateArticleInput adapts the generated PATCH body to the use-case input.
func updateArticleInput(body privateapi.CultureArticlePatchRequest) cultureapp.UpdateArticleInput {
	input := cultureapp.UpdateArticleInput{
		Title: body.Title, Summary: body.Summary, ContentMD: body.ContentMd,
		Tags: body.Tags, RejectReason: body.RejectReason, Pinned: body.Pinned,
		CoverAssetID: uuidStringPtr(body.CoverAssetId),
	}
	if body.Status != nil {
		status := string(*body.Status)
		input.Status = &status
	}
	return input
}

// DeleteCultureArticle implements DELETE /api/culture/articles/{id} (hard delete).
//
// confirm_title is optional in the contract (no new required parameter during the
// transition) but mandatory in behaviour: a missing value is passed through as ""
// and the use case rejects it with 422, exactly like a mismatched title.
func (h *PrivateHandler) DeleteCultureArticle(ctx context.Context, request privateapi.DeleteCultureArticleRequestObject) (privateapi.DeleteCultureArticleResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.service.DeleteArticle(ctx, actor, request.Id.String(), confirmTitle(request.Params.ConfirmTitle)); err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	return privateapi.DeleteCultureArticle204Response{}, nil
}

// confirmTitle dereferences the optional confirm_title query parameter; an absent
// value becomes "" and therefore always fails the title comparison (422).
func confirmTitle(raw *string) string {
	if raw == nil {
		return ""
	}
	return *raw
}

// PutCultureArticleLike implements PUT /api/culture/articles/{id}/likes (idempotent).
func (h *PrivateHandler) PutCultureArticleLike(ctx context.Context, request privateapi.PutCultureArticleLikeRequestObject) (privateapi.PutCultureArticleLikeResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	state, err := h.service.SetLike(ctx, actor, request.Id.String(), true)
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	return privateapi.PutCultureArticleLike200JSONResponse(privateapi.CultureLikeState{
		Liked: state.Liked, LikeCount: state.LikeCount,
	}), nil
}

// DeleteCultureArticleLike implements DELETE /api/culture/articles/{id}/likes (idempotent).
func (h *PrivateHandler) DeleteCultureArticleLike(ctx context.Context, request privateapi.DeleteCultureArticleLikeRequestObject) (privateapi.DeleteCultureArticleLikeResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	state, err := h.service.SetLike(ctx, actor, request.Id.String(), false)
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	return privateapi.DeleteCultureArticleLike200JSONResponse(privateapi.CultureLikeState{
		Liked: state.Liked, LikeCount: state.LikeCount,
	}), nil
}

// PutCultureArticleFavorite implements PUT /api/culture/articles/{id}/favorites.
func (h *PrivateHandler) PutCultureArticleFavorite(ctx context.Context, request privateapi.PutCultureArticleFavoriteRequestObject) (privateapi.PutCultureArticleFavoriteResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	state, err := h.service.SetFavorite(ctx, actor, request.Id.String(), true)
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	return privateapi.PutCultureArticleFavorite200JSONResponse(privateapi.CultureFavoriteState{
		Favorited: state.Favorited, FavoriteCount: state.FavoriteCount,
	}), nil
}

// DeleteCultureArticleFavorite implements DELETE /api/culture/articles/{id}/favorites.
func (h *PrivateHandler) DeleteCultureArticleFavorite(ctx context.Context, request privateapi.DeleteCultureArticleFavoriteRequestObject) (privateapi.DeleteCultureArticleFavoriteResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	state, err := h.service.SetFavorite(ctx, actor, request.Id.String(), false)
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	return privateapi.DeleteCultureArticleFavorite200JSONResponse(privateapi.CultureFavoriteState{
		Favorited: state.Favorited, FavoriteCount: state.FavoriteCount,
	}), nil
}
