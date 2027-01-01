package repo

// Conversions between sqlc row types and CUL domain projections. Keeping them
// in one file means the repo never leaks pgx/pgtype into the app layer.

import (
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	cultureapp "jufe-algo/internal/culture/app"
	"jufe-algo/internal/culture/internal/domain"
	culturerepo "jufe-algo/internal/culture/internal/repo/db"
)

// parseUUID converts a domain id to the uuid.UUID sqlc expects.
func parseUUID(id string) (uuid.UUID, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("culture: invalid uuid %q: %w", id, err)
	}
	return parsed, nil
}

// optionalUUID converts a nullable domain id to its sqlc form.
func optionalUUID(id *string) (*uuid.UUID, error) {
	if id == nil {
		return nil, nil
	}
	parsed, err := parseUUID(*id)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}

// uuidString renders a non-null uuid column.
func uuidString(id uuid.UUID) string { return id.String() }

// uuidPtrString renders a nullable uuid column (nil when NULL).
func uuidPtrString(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	value := id.String()
	return &value
}

// textPtr renders a nullable pgtype.Text (nil when NULL).
func textPtr(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}

// textValue converts a nullable string to pgtype.Text.
func textValue(value *string) pgtype.Text {
	if value == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *value, Valid: true}
}

// optionalText converts an optional filter string to pgtype.Text.
func optionalText(value string) pgtype.Text {
	return pgtype.Text{String: value, Valid: value != ""}
}

// boolValue converts an optional domain filter to pgtype.Bool.
func boolValue(value *bool) pgtype.Bool {
	if value == nil {
		return pgtype.Bool{}
	}
	return pgtype.Bool{Bool: *value, Valid: true}
}

// toArticle maps a culture.articles row to the domain projection.
func toArticle(row culturerepo.CultureArticle) domain.Article {
	return domain.Article{
		ID: uuidString(row.ID), Category: row.Category, Status: row.Status,
		Title: row.Title, Summary: textPtr(row.Summary), ContentMD: row.ContentMd.String,
		CoverAssetID: uuidPtrString(row.CoverAssetID), AuthorID: uuidString(row.AuthorID),
		AuthorName: row.AuthorName, Pinned: row.Pinned, PublishedAt: row.PublishedAt,
		ReviewerID: uuidPtrString(row.ReviewerID), RejectReason: textPtr(row.RejectReason),
		ViewCount: int(row.ViewCount), LikeCount: int(row.LikeCount),
		FavoriteCount: int(row.FavoriteCount), Tags: row.Tags,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

// toPublishedArticle maps the list row (which carries the sort key).
func toPublishedArticle(row culturerepo.ListPublishedArticlesRow) domain.Article {
	sortAt := row.SortAt
	return domain.Article{
		ID: uuidString(row.ID), Category: row.Category, Status: row.Status,
		Title: row.Title, Summary: textPtr(row.Summary), ContentMD: row.ContentMd.String,
		CoverAssetID: uuidPtrString(row.CoverAssetID), AuthorID: uuidString(row.AuthorID),
		AuthorName: row.AuthorName, Pinned: row.Pinned, PublishedAt: row.PublishedAt,
		ReviewerID: uuidPtrString(row.ReviewerID), RejectReason: textPtr(row.RejectReason),
		ViewCount: int(row.ViewCount), LikeCount: int(row.LikeCount),
		FavoriteCount: int(row.FavoriteCount), Tags: row.Tags,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, SortAt: &sortAt,
	}
}

// toAsset maps a culture.assets row to the domain projection.
func toAsset(row culturerepo.CultureAsset) cultureapp.Asset {
	return cultureapp.Asset{
		ID: uuidString(row.ID), UploaderID: uuidString(row.UploaderID),
		StoredName: row.StoredName, OriginalName: row.OriginalName.String,
		MIME: row.Mime, SizeBytes: int(row.SizeBytes), CreatedAt: row.CreatedAt,
	}
}

// toHonor maps a culture.honors row to the domain projection.
func toHonor(row culturerepo.CultureHonor) domain.Honor {
	members := make([]string, 0, len(row.MemberUserIds))
	for _, id := range row.MemberUserIds {
		members = append(members, id.String())
	}
	return domain.Honor{
		ID: uuidString(row.ID), ContestName: row.ContestName, AwardLevel: row.AwardLevel,
		MemberUserIDs: members, AwardedOn: row.AwardedOn,
		CertificateAssetID: uuidPtrString(row.CertificateAssetID),
		ArticleID:          uuidPtrString(row.ArticleID), Link: textPtr(row.Link),
		CreatedBy: uuidString(row.CreatedBy), CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}
