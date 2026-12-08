package app_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/iam/app"
)

// fakeStudentLookup records the batched lookup ORG relies on.
type fakeStudentLookup struct {
	calls int
	last  []string
	data  map[string]string
	err   error

	byIDCalls int
	summaries []app.UserSummary

	activeCalls int
	active      []uuid.UUID

	versionCalls int
	version      int
}

func (f *fakeStudentLookup) SessionVersion(ctx context.Context, userID string) (int, error) {
	f.versionCalls++
	if f.err != nil {
		return 0, f.err
	}
	return f.version, nil
}

func (f *fakeStudentLookup) UsersByIDs(ctx context.Context, ids []uuid.UUID) ([]app.UserSummary, error) {
	f.byIDCalls++
	if f.err != nil {
		return nil, f.err
	}
	return f.summaries, nil
}

func (f *fakeStudentLookup) UsersExportIdentities(ctx context.Context, ids []uuid.UUID) ([]app.ExportIdentity, error) {
	if f.err != nil {
		return nil, f.err
	}
	return nil, nil
}

func (f *fakeStudentLookup) ActiveUserIDs(ctx context.Context) ([]uuid.UUID, error) {
	f.activeCalls++
	if f.err != nil {
		return nil, f.err
	}
	return f.active, nil
}

func (f *fakeStudentLookup) UsersByStudentIDs(ctx context.Context, ids []string) (map[string]string, error) {
	f.calls++
	f.last = ids
	if f.err != nil {
		return nil, f.err
	}
	return f.data, nil
}

// TestReaderMapsExistingStudents is the contract ORG's roster commit depends on.
func TestReaderMapsExistingStudents(t *testing.T) {
	lookup := &fakeStudentLookup{data: map[string]string{"2023123456": "user-1"}}
	reader := app.NewReader(lookup)

	result, err := reader.GetUsersByStudentIDs(context.Background(), []string{"2023123456", "2023123457"})
	if err != nil {
		t.Fatalf("reader: %v", err)
	}
	if result["2023123456"] != "user-1" {
		t.Fatalf("mapping = %v", result)
	}
	if _, exists := result["2023123457"]; exists {
		t.Fatal("unknown student must be absent, not mapped to an empty id")
	}
	if lookup.calls != 1 {
		t.Fatalf("lookup calls = %d, want 1 (batched)", lookup.calls)
	}
}

// TestReaderEmptyInputSkipsDatabase keeps the common "no existing students" case cheap.
func TestReaderEmptyInputSkipsDatabase(t *testing.T) {
	lookup := &fakeStudentLookup{err: errors.New("must not be called")}
	reader := app.NewReader(lookup)

	result, err := reader.GetUsersByStudentIDs(context.Background(), nil)
	if err != nil {
		t.Fatalf("reader: %v", err)
	}
	if len(result) != 0 {
		t.Fatalf("result = %v, want empty map", result)
	}
	if lookup.calls != 0 {
		t.Fatalf("lookup calls = %d, want 0", lookup.calls)
	}
}

// TestReaderWrapsRepoErrors keeps infra failures distinguishable from data shape.
func TestReaderWrapsRepoErrors(t *testing.T) {
	lookup := &fakeStudentLookup{err: errors.New("db down")}
	reader := app.NewReader(lookup)

	if _, err := reader.GetUsersByStudentIDs(context.Background(), []string{"2023123456"}); err == nil {
		t.Fatal("expected error")
	}
}

// TestReaderUsersByIDs pins the public projection contract for class members:
// the summary carries no student number and no email (08 §0.1).
func TestReaderUsersByIDs(t *testing.T) {
	ids := []uuid.UUID{uuid.New()}
	lookup := &fakeStudentLookup{summaries: []app.UserSummary{{ID: ids[0].String(), Username: "s1", Name: "张三", Role: "STUDENT", Status: "ACTIVE"}}}
	reader := app.NewReader(lookup)

	result, err := reader.GetUsersByIDs(context.Background(), []string{ids[0].String()})
	if err != nil {
		t.Fatalf("reader: %v", err)
	}
	if len(result) != 1 || result[0].Username != "s1" {
		t.Fatalf("result = %v", result)
	}
	if lookup.byIDCalls != 1 {
		t.Fatalf("lookup calls = %d, want 1", lookup.byIDCalls)
	}
}

// TestReaderUsersByIDsEmptyInputSkipsDatabase mirrors the student-id case.
func TestReaderUsersByIDsEmptyInputSkipsDatabase(t *testing.T) {
	lookup := &fakeStudentLookup{err: errors.New("must not be called")}
	reader := app.NewReader(lookup)
	if _, err := reader.GetUsersByIDs(context.Background(), nil); err != nil {
		t.Fatalf("reader: %v", err)
	}
	if lookup.byIDCalls != 0 {
		t.Fatalf("lookup calls = %d, want 0", lookup.byIDCalls)
	}
}

// TestReaderActiveUserIDsIsDelegated pins the CNT broadcast fan-out port: the
// worker asks IAM for ACTIVE users at execution time.
func TestReaderActiveUserIDsIsDelegated(t *testing.T) {
	ids := []uuid.UUID{uuid.New(), uuid.New()}
	lookup := &fakeStudentLookup{active: ids}
	reader := app.NewReader(lookup)

	result, err := reader.GetActiveUserIDs(context.Background())
	if err != nil {
		t.Fatalf("active user ids: %v", err)
	}
	if len(result) != 2 || result[0] != ids[0] {
		t.Fatalf("result = %v, want %v", result, ids)
	}
	if lookup.activeCalls != 1 {
		t.Fatalf("lookup calls = %d, want 1", lookup.activeCalls)
	}
}

// TestReaderSessionVersionIsDelegated pins the port the session middleware depends on:
// a password change bumps users.session_version in the database, and the middleware must
// read the authoritative value through this method (08 §2.1-4).
func TestReaderSessionVersionIsDelegated(t *testing.T) {
	lookup := &fakeStudentLookup{version: 7}
	reader := app.NewReader(lookup)

	version, err := reader.SessionVersion(context.Background(), "user-1")
	if err != nil {
		t.Fatalf("session version: %v", err)
	}
	if version != 7 {
		t.Fatalf("version = %d, want 7", version)
	}
	if lookup.versionCalls != 1 {
		t.Fatalf("lookup calls = %d, want 1", lookup.versionCalls)
	}
}
