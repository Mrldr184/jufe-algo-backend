package app

import (
	"context"
	"errors"
	"testing"
	"time"
)

type reportStoreStub struct {
	counts      ReportOrganization
	ids         []string
	countCalled int
}

func (s *reportStoreStub) OrganizationCounts(context.Context, time.Time, time.Time) (ReportOrganization, error) {
	s.countCalled++
	return s.counts, nil
}
func (s *reportStoreStub) StudentIDs(context.Context) ([]string, error) { return s.ids, nil }

type reportIAMStub struct {
	users map[string]string
	calls int
	arg   []string
}

func (s *reportIAMStub) GetUsersByStudentIDs(_ context.Context, ids []string) (map[string]string, error) {
	s.calls++
	s.arg = append([]string(nil), ids...)
	return s.users, nil
}

func TestReportOrganizationClaimsUseBatchedIAMReader(t *testing.T) {
	store := &reportStoreStub{counts: ReportOrganization{ClassesActive: 2, RosterStudents: 5, RosterImports: 1}, ids: []string{"s1", "s2", "s3", "s4"}}
	iam := &reportIAMStub{users: map[string]string{"s1": "u1", "s3": "u3"}}
	got, err := NewReportService(store, iam).ReportOrganization(context.Background(), time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if iam.calls != 1 || len(iam.arg) != 4 || got.RosterClaimed != 2 || got.RosterUnclaimed != 3 || store.countCalled != 1 {
		t.Fatalf("got=%+v iamCalls=%d arg=%v", got, iam.calls, iam.arg)
	}
}

type failingReportIAM struct{}

func (failingReportIAM) GetUsersByStudentIDs(context.Context, []string) (map[string]string, error) {
	return nil, errors.New("iam failed")
}

func TestReportOrganizationPropagatesClaimLookupError(t *testing.T) {
	store := &reportStoreStub{ids: []string{"s1"}}
	if _, err := NewReportService(store, failingReportIAM{}).ReportOrganization(context.Background(), time.Time{}, time.Time{}); err == nil {
		t.Fatal("want claim lookup error")
	}
}
