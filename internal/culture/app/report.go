package app

import (
	"context"
	"time"
)

// ReportCultureData is CULTURE's read-only projection for the admin period report.
type ReportCultureData struct {
	ArticlesPublished, ArticlesCreated, LikesAdded, FavoritesAdded int64
	CategoryCounts                                                 map[string]int64
	TopArticles                                                    []ReportArticle
	HonorsCount                                                    int64
	Honors                                                         []ReportHonor
}

type ReportArticle struct {
	Title, Category         string
	Views, Likes, Favorites int64
}

type ReportHonor struct{ ContestName, AwardLevel, AwardedOn string }

type ReportStore interface {
	CultureCounts(ctx context.Context, from, to time.Time) (ReportCultureData, error)
	CultureCategories(ctx context.Context, from, to time.Time) (map[string]int64, error)
	CultureTopArticles(ctx context.Context, from, to time.Time) ([]ReportArticle, error)
	CultureHonors(ctx context.Context, lowerDate, upperDate string) ([]ReportHonor, error)
}

type ReportService struct{ store ReportStore }

func NewReportService(store ReportStore) *ReportService { return &ReportService{store: store} }

var reportZone = time.FixedZone("Asia/Shanghai", 8*60*60)

func (s *ReportService) ReportCulture(ctx context.Context, from, to, asOf time.Time) (ReportCultureData, error) {
	out, err := s.store.CultureCounts(ctx, from, to)
	if err != nil {
		return ReportCultureData{}, err
	}
	out.CategoryCounts, err = s.store.CultureCategories(ctx, from, to)
	if err != nil {
		return ReportCultureData{}, err
	}
	out.TopArticles, err = s.store.CultureTopArticles(ctx, from, to)
	if err != nil {
		return ReportCultureData{}, err
	}
	lower := from.In(reportZone).Format("2006-01-02")
	upper := to.Add(-time.Nanosecond).In(reportZone).Format("2006-01-02")
	if asOfDate := asOf.In(reportZone).Format("2006-01-02"); asOfDate < upper {
		upper = asOfDate
	}
	if lower <= upper {
		out.Honors, err = s.store.CultureHonors(ctx, lower, upper)
		if err != nil {
			return ReportCultureData{}, err
		}
	}
	out.HonorsCount = int64(len(out.Honors))
	return out, nil
}
