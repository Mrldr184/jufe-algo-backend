// Package http adapts CUL use cases to the generated private contract. Handlers
// stay thin: decode -> use case -> generated types. No SQL, no DTO copies (the
// generated types are the DTOs).
package http

import (
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	cultureapp "jufe-algo/internal/culture/app"
	"jufe-algo/internal/culture/internal/domain"
	"jufe-algo/internal/platform/httpkit"
)

// toArticleListItem maps the list projection (content_md intentionally absent).
func toArticleListItem(article domain.Article) privateapi.CultureArticleListItem {
	tags := article.Tags
	if tags == nil {
		tags = []string{}
	}
	return privateapi.CultureArticleListItem{
		Id: httpkit.MustUUID(article.ID), Category: privateapi.CultureArticleCategory(article.Category),
		Status: privateapi.CultureArticleStatus(article.Status), Title: article.Title,
		Summary: article.Summary, CoverAssetId: toUUIDPtr(article.CoverAssetID),
		AuthorId: httpkit.MustUUID(article.AuthorID), AuthorName: article.AuthorName,
		Pinned: article.Pinned, PublishedAt: article.PublishedAt,
		RejectReason: article.RejectReason, ViewCount: article.ViewCount,
		LikeCount: article.LikeCount, FavoriteCount: article.FavoriteCount,
		Tags: tags, CreatedAt: article.CreatedAt, UpdatedAt: article.UpdatedAt,
	}
}

// toArticleDetail maps the detail projection including the caller's interaction state.
func toArticleDetail(detail cultureapp.ArticleDetail) privateapi.CultureArticleDetail {
	article := detail.Article
	tags := article.Tags
	if tags == nil {
		tags = []string{}
	}
	return privateapi.CultureArticleDetail{
		Id: httpkit.MustUUID(article.ID), Category: privateapi.CultureArticleCategory(article.Category),
		Status: privateapi.CultureArticleStatus(article.Status), Title: article.Title,
		Summary: article.Summary, ContentMd: article.ContentMD,
		CoverAssetId: toUUIDPtr(article.CoverAssetID),
		AuthorId:     httpkit.MustUUID(article.AuthorID), AuthorName: article.AuthorName,
		Pinned: article.Pinned, PublishedAt: article.PublishedAt,
		RejectReason: article.RejectReason, ViewCount: article.ViewCount,
		LikeCount: article.LikeCount, FavoriteCount: article.FavoriteCount,
		Tags: tags, CreatedAt: article.CreatedAt, UpdatedAt: article.UpdatedAt,
		Liked: detail.Liked, Favorited: detail.Favorited,
	}
}

// toAsset maps the metadata projection (never the stored name/path).
func toAsset(asset cultureapp.Asset) privateapi.CultureAsset {
	return privateapi.CultureAsset{
		Id: httpkit.MustUUID(asset.ID), UploaderId: httpkit.MustUUID(asset.UploaderID),
		Mime: privateapi.CultureAssetMime(asset.MIME), OriginalName: asset.OriginalName,
		SizeBytes: asset.SizeBytes, CreatedAt: asset.CreatedAt,
	}
}

// toHonor maps one honor entry plus its resolved member display rows.
func toHonor(view cultureapp.HonorView) privateapi.CultureHonor {
	honor := view.Honor
	memberIDs := make([]openapi_types.UUID, 0, len(honor.MemberUserIDs))
	for _, id := range honor.MemberUserIDs {
		memberIDs = append(memberIDs, httpkit.MustUUID(id))
	}
	members := make([]privateapi.CultureHonorMember, 0, len(view.Members))
	for _, member := range view.Members {
		members = append(members, privateapi.CultureHonorMember{
			UserId: httpkit.MustUUID(member.UserID), Name: member.Name,
		})
	}
	return privateapi.CultureHonor{
		Id: httpkit.MustUUID(honor.ID), ContestName: honor.ContestName, AwardLevel: honor.AwardLevel,
		MemberUserIds: memberIDs, Members: members, AwardedOn: toDatePtr(honor.AwardedOn),
		CertificateAssetId: toUUIDPtr(honor.CertificateAssetID),
		ArticleId:          toUUIDPtr(honor.ArticleID), Link: honor.Link,
		CreatedBy: httpkit.MustUUID(honor.CreatedBy), CreatedAt: honor.CreatedAt, UpdatedAt: honor.UpdatedAt,
	}
}

// toUUIDPtr renders a nullable string id as the generated UUID pointer.
func toUUIDPtr(value *string) *openapi_types.UUID {
	if value == nil {
		return nil
	}
	parsed, err := uuid.Parse(*value)
	if err != nil {
		return nil
	}
	return &parsed
}

// uuidStringPtr renders a generated UUID pointer as a nullable string.
func uuidStringPtr(value *openapi_types.UUID) *string {
	if value == nil {
		return nil
	}
	rendered := value.String()
	return &rendered
}

// toDatePtr converts a nullable time to the contract date type.
func toDatePtr(value *time.Time) *openapi_types.Date {
	if value == nil {
		return nil
	}
	date := openapi_types.Date{Time: *value}
	return &date
}

// toTimePtr converts a nullable contract date to a time.
func toTimePtr(value *openapi_types.Date) *time.Time {
	if value == nil {
		return nil
	}
	stamp := value.Time
	return &stamp
}

// stringPtr returns a pointer to a literal (response headers).
func stringPtr(value string) *string { return &value }
