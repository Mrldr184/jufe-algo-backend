package app_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// fakeStudentLookup records the batched lookup ORG relies on.
type fakeStudentLookup struct {
	calls int
	last  []string
	data  map[string]string
	err   error

	byIDCalls      int
	summaries      []app.UserSummary
	lastByIDLookup []string

	searchCalls int
	searchLast  string
	searchLimit int

	studentIDCalls int
	studentIDLast  []uuid.UUID
	studentIDData  map[string]*string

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
	f.lastByIDLookup = make([]string, len(ids))
	for i, id := range ids {
		f.lastByIDLookup[i] = id.String()
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.summaries, nil
}

func (f *fakeStudentLookup) SearchUsersByNameOrUsername(ctx context.Context, keyword string, limit int) ([]app.UserSummary, error) {
	f.searchCalls++
	f.searchLast, f.searchLimit = keyword, limit
	if f.err != nil {
		return nil, f.err
	}
	return f.summaries, nil
}

func (f *fakeStudentLookup) UsersStudentIDs(ctx context.Context, ids []uuid.UUID) (map[string]*string, error) {
	f.studentIDCalls++
	f.studentIDLast = append([]uuid.UUID(nil), ids...)
	if f.err != nil {
		return nil, f.err
	}
	return f.studentIDData, nil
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
// the summary carries no student number and no email (《权限与可见性》).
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

// TestReaderSearchUsers pins the cross-domain keyword lookup: the keyword is
// trimmed once, the caller's candidate bound is forwarded, and empty input
// never reaches the repository.
func TestReaderSearchUsers(t *testing.T) {
	lookup := &fakeStudentLookup{summaries: []app.UserSummary{{ID: "u1", Username: "zhangsan", Name: "张三"}}}
	reader := app.NewReader(lookup)
	result, err := reader.SearchUsers(context.Background(), "  张三  ", 201)
	if err != nil {
		t.Fatalf("reader: %v", err)
	}
	if len(result) != 1 || result[0].Name != "张三" {
		t.Fatalf("result = %v", result)
	}
	if lookup.searchCalls != 1 || lookup.searchLast != "张三" || lookup.searchLimit != 201 {
		t.Fatalf("search call = %d keyword=%q limit=%d, want 1/张三/201",
			lookup.searchCalls, lookup.searchLast, lookup.searchLimit)
	}
}

func TestReaderSearchUsersEmptyInputSkipsDatabase(t *testing.T) {
	lookup := &fakeStudentLookup{err: errors.New("must not be called")}
	reader := app.NewReader(lookup)
	for _, keyword := range []string{"", "   "} {
		if _, err := reader.SearchUsers(context.Background(), keyword, 201); err != nil {
			t.Fatalf("reader(%q): %v", keyword, err)
		}
	}
	if _, err := reader.SearchUsers(context.Background(), "张三", 0); err != nil {
		t.Fatalf("reader(limit=0): %v", err)
	}
	if lookup.searchCalls != 0 {
		t.Fatalf("search calls = %d, want 0", lookup.searchCalls)
	}
}

func TestReaderSearchUsersWrapsRepoError(t *testing.T) {
	lookup := &fakeStudentLookup{err: errors.New("db down")}
	if _, err := app.NewReader(lookup).SearchUsers(context.Background(), "张三", 201); err == nil {
		t.Fatal("expected repo error to propagate")
	}
}

// TestReaderStudentIDsByUserIDs pins IAM's staff-only batch port: one call over
// the valid ids, nil values stay present (account without a student number), and
// malformed ids never reach the repository.
func TestReaderStudentIDsByUserIDs(t *testing.T) {
	withNumber := uuid.New()
	withoutNumber := uuid.New()
	number := "2023123456"
	lookup := &fakeStudentLookup{studentIDData: map[string]*string{
		withNumber.String():    &number,
		withoutNumber.String(): nil,
	}}
	reader := app.NewReader(lookup)

	result, err := reader.GetStudentIDsByUserIDs(context.Background(),
		[]string{withNumber.String(), "not-a-uuid", withoutNumber.String()})
	if err != nil {
		t.Fatalf("student ids by user ids: %v", err)
	}
	if lookup.studentIDCalls != 1 {
		t.Fatalf("lookup calls = %d, want 1 (batched)", lookup.studentIDCalls)
	}
	if len(lookup.studentIDLast) != 2 {
		t.Fatalf("lookup ids = %v, want the two valid ids", lookup.studentIDLast)
	}
	got := result[withNumber.String()]
	if got == nil || *got != number {
		t.Fatalf("student id = %v, want %q", got, number)
	}
	if value, exists := result[withoutNumber.String()]; !exists || value != nil {
		t.Fatalf("account without student id = %v (exists=%v), want present nil", value, exists)
	}
	if _, exists := result["not-a-uuid"]; exists {
		t.Fatal("malformed id must not be returned")
	}
}

// TestReaderStudentIDsEmptyInputSkipsDatabase keeps malformed/empty requests cheap.
func TestReaderStudentIDsEmptyInputSkipsDatabase(t *testing.T) {
	lookup := &fakeStudentLookup{err: errors.New("must not be called")}
	reader := app.NewReader(lookup)
	for _, input := range [][]string{nil, {}, {"not-a-uuid"}} {
		result, err := reader.GetStudentIDsByUserIDs(context.Background(), input)
		if err != nil {
			t.Fatalf("input %v: %v", input, err)
		}
		if len(result) != 0 {
			t.Fatalf("input %v: result = %v, want empty map", input, result)
		}
	}
	if lookup.studentIDCalls != 0 {
		t.Fatalf("lookup calls = %d, want 0", lookup.studentIDCalls)
	}
}

// TestReaderStudentIDsWrapsRepoErrors keeps infrastructure failures visible.
func TestReaderStudentIDsWrapsRepoErrors(t *testing.T) {
	lookup := &fakeStudentLookup{err: errors.New("db down")}
	reader := app.NewReader(lookup)
	if _, err := reader.GetStudentIDsByUserIDs(context.Background(), []string{uuid.NewString()}); err == nil {
		t.Fatal("expected error")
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
// read the authoritative value through this method (《用户与登录》).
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

// TestReaderPrincipalCarriesRoleAndName pins the platform's PrincipalSource: the
// role and the audit display-name snapshot come from the account row, keyed by the
// session user id (never from the client).
func TestReaderPrincipalCarriesRoleAndName(t *testing.T) {
	userID := uuid.NewString()
	lookup := &fakeStudentLookup{summaries: []app.UserSummary{{ID: userID, Username: "zhangsan", Name: "张三", Role: "ASSISTANT"}}}

	principal, err := app.NewReader(lookup).Principal(context.Background(), userID)
	if err != nil {
		t.Fatalf("principal: %v", err)
	}
	if principal.UserID != userID || principal.Role != authz.RoleAssistant || principal.Name != "张三" {
		t.Fatalf("principal = %+v, want %s/ASSISTANT/张三", principal, userID)
	}
	if lookup.byIDCalls != 1 || len(lookup.lastByIDLookup) != 1 || lookup.lastByIDLookup[0] != userID {
		t.Fatalf("lookup = %d calls for %v, want exactly one batched read of the session user",
			lookup.byIDCalls, lookup.lastByIDLookup)
	}
}

// TestReaderPrincipalFallsBackToUsername keeps audit rows attributable when the
// profile has no display name yet (《数据长什么样》 actor_name).
func TestReaderPrincipalFallsBackToUsername(t *testing.T) {
	userID := uuid.NewString()
	lookup := &fakeStudentLookup{summaries: []app.UserSummary{{ID: userID, Username: "zhangsan", Role: "STUDENT"}}}

	principal, err := app.NewReader(lookup).Principal(context.Background(), userID)
	if err != nil {
		t.Fatalf("principal: %v", err)
	}
	if principal.Name != "zhangsan" {
		t.Fatalf("name = %q, want the username fallback", principal.Name)
	}
}

// TestReaderPrincipalMissingUserIsUnauthenticated: a session whose account row is
// gone is simply not logged in — the contract 401, never a 500 and never a
// role-less principal.
func TestReaderPrincipalMissingUserIsUnauthenticated(t *testing.T) {
	lookup := &fakeStudentLookup{}

	principal, err := app.NewReader(lookup).Principal(context.Background(), uuid.NewString())
	if principal.UserID != "" || principal.Role != "" {
		t.Fatalf("principal = %+v, want the zero value for a missing account", principal)
	}
	boundary := problem.AsError(err)
	if boundary == nil || boundary.Code != problem.Unauthenticated || boundary.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v, want 401 UNAUTHENTICATED", err)
	}
	if boundary.Detail != "请先登录。" {
		t.Fatalf("detail = %q, want the contract's unauthenticated example", boundary.Detail)
	}
}

// TestReaderPrincipalMalformedUserIsUnauthenticated: a non-uuid session user id
// cannot reach the database and is treated like a missing account.
func TestReaderPrincipalMalformedUserIsUnauthenticated(t *testing.T) {
	lookup := &fakeStudentLookup{err: errors.New("must not be called")}

	if _, err := app.NewReader(lookup).Principal(context.Background(), "not-a-uuid"); problem.AsError(err) == nil ||
		problem.AsError(err).Code != problem.Unauthenticated {
		t.Fatalf("err = %v, want UNAUTHENTICATED", err)
	}
	if lookup.byIDCalls != 0 {
		t.Fatalf("lookup calls = %d, want 0 for a malformed id", lookup.byIDCalls)
	}
}
