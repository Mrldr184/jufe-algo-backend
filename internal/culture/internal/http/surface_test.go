package http_test

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	culturehttp "jufe-algo/internal/culture/internal/http"
)

// cultureSurface pins the exact generated signatures for every CUL operation.
// The full StrictServerInterface also contains other domains' methods, which the
// composition root supplies via embedded handlers, so asserting the interface
// itself here would be wrong.
var _ interface {
	GetCultureArticles(context.Context, privateapi.GetCultureArticlesRequestObject) (privateapi.GetCultureArticlesResponseObject, error)
	PostCultureArticle(context.Context, privateapi.PostCultureArticleRequestObject) (privateapi.PostCultureArticleResponseObject, error)
	DeleteCultureArticle(context.Context, privateapi.DeleteCultureArticleRequestObject) (privateapi.DeleteCultureArticleResponseObject, error)
	GetCultureArticle(context.Context, privateapi.GetCultureArticleRequestObject) (privateapi.GetCultureArticleResponseObject, error)
	PatchCultureArticle(context.Context, privateapi.PatchCultureArticleRequestObject) (privateapi.PatchCultureArticleResponseObject, error)
	DeleteCultureArticleFavorite(context.Context, privateapi.DeleteCultureArticleFavoriteRequestObject) (privateapi.DeleteCultureArticleFavoriteResponseObject, error)
	PutCultureArticleFavorite(context.Context, privateapi.PutCultureArticleFavoriteRequestObject) (privateapi.PutCultureArticleFavoriteResponseObject, error)
	DeleteCultureArticleLike(context.Context, privateapi.DeleteCultureArticleLikeRequestObject) (privateapi.DeleteCultureArticleLikeResponseObject, error)
	PutCultureArticleLike(context.Context, privateapi.PutCultureArticleLikeRequestObject) (privateapi.PutCultureArticleLikeResponseObject, error)
	GetCultureAssets(context.Context, privateapi.GetCultureAssetsRequestObject) (privateapi.GetCultureAssetsResponseObject, error)
	PostCultureAsset(context.Context, privateapi.PostCultureAssetRequestObject) (privateapi.PostCultureAssetResponseObject, error)
	GetCultureAsset(context.Context, privateapi.GetCultureAssetRequestObject) (privateapi.GetCultureAssetResponseObject, error)
	GetCultureHonors(context.Context, privateapi.GetCultureHonorsRequestObject) (privateapi.GetCultureHonorsResponseObject, error)
	PostCultureHonor(context.Context, privateapi.PostCultureHonorRequestObject) (privateapi.PostCultureHonorResponseObject, error)
	DeleteCultureHonor(context.Context, privateapi.DeleteCultureHonorRequestObject) (privateapi.DeleteCultureHonorResponseObject, error)
	GetCultureHonor(context.Context, privateapi.GetCultureHonorRequestObject) (privateapi.GetCultureHonorResponseObject, error)
	PatchCultureHonor(context.Context, privateapi.PatchCultureHonorRequestObject) (privateapi.PatchCultureHonorResponseObject, error)
} = (*culturehttp.PrivateHandler)(nil)
