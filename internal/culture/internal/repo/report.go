package repo

import (
	"context"
	"fmt"
	"time"

	"jufe-algo/internal/culture/app"
	culturedb "jufe-algo/internal/culture/internal/repo/db"
	"jufe-algo/internal/platform/db"
)

type ReportRepo struct{ database *db.DB }

func NewReportRepo(database *db.DB) *ReportRepo { return &ReportRepo{database: database} }

func (r *ReportRepo) CultureCounts(ctx context.Context, from, to time.Time) (app.ReportCultureData, error) {
	row, err := culturedb.New(r.database.Querier(ctx)).ReportCultureCounts(ctx, culturedb.ReportCultureCountsParams{FromAt: from, ToAt: to})
	if err != nil {
		return app.ReportCultureData{}, fmt.Errorf("culture report counts: %w", err)
	}
	return app.ReportCultureData{ArticlesPublished: row.ArticlesPublished, ArticlesCreated: row.ArticlesCreated,
		LikesAdded: row.LikesAdded, FavoritesAdded: row.FavoritesAdded}, nil
}

func (r *ReportRepo) CultureCategories(ctx context.Context, from, to time.Time) (map[string]int64, error) {
	rows, err := culturedb.New(r.database.Querier(ctx)).ReportCultureCategories(ctx, culturedb.ReportCultureCategoriesParams{FromAt: from, ToAt: to})
	if err != nil {
		return nil, fmt.Errorf("culture report categories: %w", err)
	}
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		out[row.Category] = row.Value
	}
	return out, nil
}

func (r *ReportRepo) CultureTopArticles(ctx context.Context, from, to time.Time) ([]app.ReportArticle, error) {
	rows, err := culturedb.New(r.database.Querier(ctx)).ReportCultureTopArticles(ctx, culturedb.ReportCultureTopArticlesParams{FromAt: from, ToAt: to})
	if err != nil {
		return nil, fmt.Errorf("culture report top articles: %w", err)
	}
	out := make([]app.ReportArticle, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.ReportArticle{Title: row.Title, Category: row.Category, Views: row.Views, Likes: row.Likes, Favorites: row.Favorites})
	}
	return out, nil
}

func (r *ReportRepo) CultureHonors(ctx context.Context, lowerDate, upperDate string) ([]app.ReportHonor, error) {
	rows, err := culturedb.New(r.database.Querier(ctx)).ReportCultureHonors(ctx, culturedb.ReportCultureHonorsParams{LowerDate: lowerDate, UpperDate: upperDate})
	if err != nil {
		return nil, fmt.Errorf("culture report honors: %w", err)
	}
	out := make([]app.ReportHonor, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.ReportHonor{ContestName: row.ContestName, AwardLevel: row.AwardLevel, AwardedOn: row.AwardedOn})
	}
	return out, nil
}
