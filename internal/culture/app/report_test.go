package app

import (
	"context"
	"testing"
	"time"
)

type reportStoreStub struct {
	data       ReportCultureData
	categories map[string]int64
	top        []ReportArticle
	honors     []ReportHonor
	lower      string
	upper      string
	honorHit   int
}

func (s *reportStoreStub) CultureCounts(context.Context, time.Time, time.Time) (ReportCultureData, error) {
	return s.data, nil
}
func (s *reportStoreStub) CultureCategories(context.Context, time.Time, time.Time) (map[string]int64, error) {
	return s.categories, nil
}
func (s *reportStoreStub) CultureTopArticles(context.Context, time.Time, time.Time) ([]ReportArticle, error) {
	return s.top, nil
}
func (s *reportStoreStub) CultureHonors(_ context.Context, lower, upper string) ([]ReportHonor, error) {
	s.honorHit++
	s.lower, s.upper = lower, upper
	return s.honors, nil
}

func TestReportCultureHonorsClampToAsOfShanghaiDates(t *testing.T) {
	stub := &reportStoreStub{data: ReportCultureData{ArticlesPublished: 2}, categories: map[string]int64{"NOTE": 1}, honors: []ReportHonor{{ContestName: "c"}}}
	from := time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	asOf := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	got, err := NewReportService(stub).ReportCulture(context.Background(), from, to, asOf)
	if err != nil || got.ArticlesPublished != 2 || got.CategoryCounts["NOTE"] != 1 || got.HonorsCount != 1 || stub.honorHit != 1 {
		t.Fatalf("got=%+v err=%v honorHit=%d", got, err, stub.honorHit)
	}
	if stub.lower != "2026-12-01" || stub.upper != "2026-12-15" {
		t.Fatalf("honor range=%q..%q", stub.lower, stub.upper)
	}
}

func TestReportCultureHonorWindowUsesLastShanghaiDay(t *testing.T) {
	stub := &reportStoreStub{}
	from := time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	if _, err := NewReportService(stub).ReportCulture(context.Background(), from, to, to.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if stub.lower != "2026-12-01" || stub.upper != "2026-12-31" {
		t.Fatalf("honor range=%q..%q", stub.lower, stub.upper)
	}
}
