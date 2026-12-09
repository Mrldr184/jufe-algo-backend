package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
)

// ───────────────────────── fakes ─────────────────────────

type memClasses struct {
	mu    sync.Mutex
	items map[string]domain.Class
}

func newMemClasses() *memClasses { return &memClasses{items: map[string]domain.Class{}} }

func (m *memClasses) Create(_ context.Context, class domain.Class) (domain.Class, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	class.Status = domain.ClassStatusActive
	m.items[class.ID] = class
	return class, nil
}

func (m *memClasses) Get(_ context.Context, id string) (domain.Class, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	class, ok := m.items[id]
	if !ok {
		return domain.Class{}, domain.NotFound("班级不存在")
	}
	return class, nil
}

func (m *memClasses) GetByTypeAndName(_ context.Context, classType, name string) (domain.Class, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, class := range m.items {
		if class.Type == classType && equalFold(class.Name, name) {
			return class, true, nil
		}
	}
	return domain.Class{}, false, nil
}

func (m *memClasses) List(_ context.Context, classType, status string) ([]domain.Class, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []domain.Class{}
	for _, class := range m.items {
		if classType != "" && class.Type != classType {
			continue
		}
		if status != "" && class.Status != status {
			continue
		}
		out = append(out, class)
	}
	return out, nil
}

func (m *memClasses) Update(_ context.Context, id, name, college, major string) (domain.Class, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	class, ok := m.items[id]
	if !ok {
		return domain.Class{}, domain.NotFound("班级不存在")
	}
	class.Name, class.College, class.Major = name, college, major
	m.items[id] = class
	return class, nil
}

func (m *memClasses) SetStatus(_ context.Context, id, status string) (domain.Class, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	class, ok := m.items[id]
	if !ok {
		return domain.Class{}, domain.NotFound("班级不存在")
	}
	class.Status = status
	m.items[id] = class
	return class, nil
}

func (m *memClasses) CountMembers(_ context.Context, classID, classType string) (int, error) {
	return m.memberCount(classID, classType), nil
}

func (m *memClasses) memberCount(classID, classType string) int {
	return 0 // overridden by tests that need members
}

func (m *memClasses) MoveMembers(_ context.Context, sourceID, targetID, classType string) (int64, error) {
	return 0, nil
}

type memMembers struct {
	mu   sync.Mutex
	rows map[string]Membership
}

func newMemMembers() *memMembers { return &memMembers{rows: map[string]Membership{}} }

func (m *memMembers) Get(_ context.Context, userID string) (Membership, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.rows[userID]
	return row, ok, nil
}

func (m *memMembers) UpsertAdmin(_ context.Context, userID, classID, batchID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	row := m.rows[userID]
	row.UserID, row.AdminClassID, row.SourceBatchID = userID, classID, batchID
	m.rows[userID] = row
	return nil
}

func (m *memMembers) UpsertElective(_ context.Context, userID, classID, batchID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	row := m.rows[userID]
	row.UserID, row.ElectiveClassID, row.SourceBatchID = userID, classID, batchID
	m.rows[userID] = row
	return nil
}

func (m *memMembers) MoveAdmin(context.Context, string, string) (int64, error)    { return 0, nil }
func (m *memMembers) MoveElective(context.Context, string, string) (int64, error) { return 0, nil }
func (m *memMembers) Delete(context.Context, string) error                        { return nil }
func (m *memMembers) ListByClass(context.Context, string, string) ([]string, error) {
	return nil, nil
}
func (m *memMembers) ListAll(context.Context) ([]Membership, error) { return nil, nil }

type memBatches struct {
	batches map[string]RosterBatch
	entries map[string][]RosterEntry
}

func newMemBatches() *memBatches {
	return &memBatches{batches: map[string]RosterBatch{}, entries: map[string][]RosterEntry{}}
}

func (m *memBatches) CreateBatch(_ context.Context, batch RosterBatch) (RosterBatch, error) {
	m.batches[batch.ID] = batch
	return batch, nil
}

func (m *memBatches) GetBatch(_ context.Context, id string) (RosterBatch, error) {
	batch, ok := m.batches[id]
	if !ok {
		return RosterBatch{}, domain.NotFound("名单批次不存在")
	}
	return batch, nil
}

func (m *memBatches) LockBatch(ctx context.Context, id string) (RosterBatch, error) {
	return m.GetBatch(ctx, id)
}

func (m *memBatches) FindBatchBySHA(context.Context, string, string) (RosterBatch, bool, error) {
	return RosterBatch{}, false, nil
}

func (m *memBatches) UpdatePreview(context.Context, string, domain.DiffSummary, []byte) error {
	return nil
}

func (m *memBatches) CommitBatch(_ context.Context, id string, _ domain.DiffSummary, _ []byte) (RosterBatch, error) {
	batch, ok := m.batches[id]
	if !ok || batch.Status != "PREVIEWED" {
		return RosterBatch{}, domain.FailedPrecondition("名单批次已提交")
	}
	batch.Status = "COMMITTED"
	m.batches[id] = batch
	return batch, nil
}

func (m *memBatches) MarkFailed(context.Context, string) error { return nil }
func (m *memBatches) CreateEntry(_ context.Context, entry RosterEntry) error {
	m.entries[entry.BatchID] = append(m.entries[entry.BatchID], entry)
	return nil
}
func (m *memBatches) MarkEntriesCommitted(context.Context, string) (int64, error) { return 1, nil }
func (m *memBatches) ListEntries(_ context.Context, batchID string) ([]RosterEntry, error) {
	return m.entries[batchID], nil
}
func (m *memBatches) LatestCommitted(context.Context, []string) ([]CommittedEntry, error) {
	return nil, nil
}
func (m *memBatches) ListBatches(context.Context, BatchFilter) ([]RosterBatch, error) {
	return nil, nil
}

func (m *memBatches) LatestCommittedForStudent(_ context.Context, studentID string) ([]CommittedEntry, error) {
	return []CommittedEntry{{
		StudentID: studentID, Name: "张三", ClassName: "软件工程251",
		Kind: domain.RosterKindAdmin, BatchID: uuid.NewString(),
	}}, nil
}

type memIAM struct{ users map[string]string }

func (m *memIAM) GetUsersByStudentIDs(context.Context, []string) (map[string]string, error) {
	return m.users, nil
}

type fakeRegistrar struct {
	created []iamapp.StudentRegistration
	err     error
}

func (f *fakeRegistrar) CreateStudent(_ context.Context, input iamapp.StudentRegistration) (iamapp.User, error) {
	if f.err != nil {
		return iamapp.User{}, f.err
	}
	f.created = append(f.created, input)
	return iamapp.User{
		ID: uuid.NewString(), Username: input.Username, Name: input.Name,
		Role: "STUDENT", Status: "ACTIVE",
	}, nil
}

type immediateTx struct{ txErr error }

func (f immediateTx) WithTx(ctx context.Context, fn func(context.Context) error) error {
	if f.txErr != nil {
		return f.txErr
	}
	return fn(ctx)
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

func newTestClock() *clock.Fixed { return clock.NewFixed(time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)) }

// testAdminActor mirrors the private HTTP surface, which performs management
// writes as the authenticated session principal (never an empty placeholder).
func testAdminActor() Actor {
	return Actor{ID: "0192f0c4-7a3b-7c4d-8e9f-000000000001", Name: "管理员", Role: "ADMIN"}
}

// ───────────────────────── class service ─────────────────────────

func TestClassServiceCreateRestoreArchive(t *testing.T) {
	t.Parallel()
	classes := newMemClasses()
	svc := NewClassService(classes, immediateTx{}, newTestClock(), nil, testLogger())

	created, err := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "admin", Name: " 软件工程251 "})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.Type != domain.ClassTypeAdmin || created.Name != "软件工程251" {
		t.Fatalf("created = %+v", created)
	}
	if _, err := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "软件工程251"}); err == nil {
		t.Fatal("duplicate active class accepted")
	}

	// Archive an empty class, then create same name again -> restored (same id).
	if _, err := svc.Archive(context.Background(), testAdminActor(), created.ID); err != nil {
		t.Fatalf("Archive: %v", err)
	}
	restored, err := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "软件工程251"})
	if err != nil {
		t.Fatalf("restore Create: %v", err)
	}
	if restored.ID != created.ID || restored.Status != domain.ClassStatusActive {
		t.Fatalf("restored = %+v", restored)
	}
}

func TestClassServiceArchiveBlockedByMembers(t *testing.T) {
	t.Parallel()
	classes := newMemClasses()
	svc := NewClassService(classes, immediateTx{}, newTestClock(), nil, testLogger())
	created, err := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "软工252"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Force a member count by pretending the class has members.
	classes.items[created.ID] = domain.Class{ID: created.ID, Type: created.Type, Name: created.Name, Status: domain.ClassStatusActive}
	blocker := memberBlockingClasses{ClassRepo: classes, count: 2}
	svc = NewClassService(blocker, immediateTx{}, newTestClock(), nil, testLogger())
	if _, err := svc.Archive(context.Background(), testAdminActor(), created.ID); err == nil {
		t.Fatal("archive with members accepted")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeFailedPrecondition {
		t.Fatalf("code = %q/%v", code, ok)
	}
}

type memberBlockingClasses struct {
	ClassRepo
	count int
}

func (m memberBlockingClasses) CountMembers(context.Context, string, string) (int, error) {
	return m.count, nil
}

func TestClassServiceMerge(t *testing.T) {
	t.Parallel()
	classes := newMemClasses()
	svc := NewClassService(classes, immediateTx{}, newTestClock(), nil, testLogger())
	src, _ := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "源班"})
	dst, _ := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "目标班"})
	if _, err := svc.Merge(context.Background(), testAdminActor(), MergeInput{SourceID: src.ID, TargetID: dst.ID}); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	archived, err := svc.Get(context.Background(), src.ID)
	if err != nil || archived.Status != domain.ClassStatusArchived {
		t.Fatalf("source after merge = %+v, %v", archived, err)
	}
	if _, err := svc.Merge(context.Background(), testAdminActor(), MergeInput{SourceID: src.ID, TargetID: dst.ID}); err == nil {
		t.Fatal("repeat merge accepted")
	}
}

func TestRosterPreviewAndCommit(t *testing.T) {
	t.Parallel()
	batches := newMemBatches()
	classes := newMemClasses()
	members := newMemMembers()
	iam := &memIAM{users: map[string]string{"2202506853": uuid.NewString()}}
	svc := NewRosterService(batches, classes, members, iam, immediateTx{}, newTestClock(), nil, testLogger())

	csv := "学号,姓名,学院,专业,班级\n0256853,张三,信息学院,软件工程,软件工程251\n"
	preview, err := svc.Preview(context.Background(), testAdminActor(), PreviewInput{Kind: "ADMIN", FileName: "r.csv", Data: []byte(csv)})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if preview.Diff.Total != 1 || preview.Diff.Added != 1 {
		t.Fatalf("diff = %+v", preview.Diff)
	}
	result, err := svc.Commit(context.Background(), testAdminActor(), preview.Batch.ID)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if result.Batch.Status != "COMMITTED" {
		t.Fatalf("batch = %+v", result.Batch)
	}
	class, found, err := classes.GetByTypeAndName(context.Background(), domain.ClassTypeAdmin, "软件工程251")
	if err != nil || !found {
		t.Fatalf("class not created: %v", err)
	}
	row, ok, _ := members.Get(context.Background(), iam.users["2202506853"])
	if !ok || row.AdminClassID != class.ID {
		t.Fatalf("membership = %+v ok=%v", row, ok)
	}
	if _, err := svc.Commit(context.Background(), testAdminActor(), preview.Batch.ID); err == nil {
		t.Fatal("second commit accepted (CAS should reject)")
	}
}

func TestClaimService(t *testing.T) {
	t.Parallel()
	batches := newMemBatches()
	classes := newMemClasses()
	members := newMemMembers()
	reg := &fakeRegistrar{}
	svc := NewClaimService(batches, classes, members, &memIAM{}, reg, immediateTx{}, newTestClock(), nil, testLogger())

	// Seed the class named by the fake latest committed entry.
	if _, err := NewClassService(classes, immediateTx{}, newTestClock(), nil, testLogger()).
		Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "软件工程251"}); err != nil {
		t.Fatalf("seed class: %v", err)
	}
	result, err := svc.Claim(context.Background(), ClaimInput{StudentID: "2202506853", Name: "张三", Username: "zhangsan", Password: "password123"})
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if result.AdminClass != "软件工程251" || len(reg.created) != 1 {
		t.Fatalf("claim = %+v / registrar = %+v", result, reg.created)
	}
	// F-2: role/status are IAM's projection, passed through (201 summary needs role).
	if result.Role != "STUDENT" || result.Status != "ACTIVE" || result.Username != "zhangsan" {
		t.Fatalf("projection not passed through: %+v", result)
	}
	if _, err := svc.Claim(context.Background(), ClaimInput{StudentID: "2202506853", Name: "李四", Username: "lisi", Password: "password123"}); err == nil {
		t.Fatal("name mismatch accepted")
	}
}

// TestClassServiceListDefaultsToActive covers R30-7: the contract says the
// default (status omitted) list returns ACTIVE classes only; an explicit
// ARCHIVED filter still works.
func TestClassServiceListDefaultsToActive(t *testing.T) {
	t.Parallel()
	classes := newMemClasses()
	svc := NewClassService(classes, immediateTx{}, newTestClock(), nil, testLogger())

	active, err := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "在办班"})
	if err != nil {
		t.Fatalf("Create active: %v", err)
	}
	archived, err := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "已归档班"})
	if err != nil {
		t.Fatalf("Create archived: %v", err)
	}
	classes.items[archived.ID] = domain.Class{
		ID: archived.ID, Type: archived.Type, Name: archived.Name, Status: domain.ClassStatusArchived,
	}

	defaultList, err := svc.List(context.Background(), ListQuery{})
	if err != nil {
		t.Fatalf("List default: %v", err)
	}
	if len(defaultList) != 1 || defaultList[0].ID != active.ID {
		t.Fatalf("default list = %+v, want only ACTIVE class %s", defaultList, active.ID)
	}

	archivedList, err := svc.List(context.Background(), ListQuery{Status: domain.ClassStatusArchived})
	if err != nil {
		t.Fatalf("List ARCHIVED: %v", err)
	}
	if len(archivedList) != 1 || archivedList[0].ID != archived.ID {
		t.Fatalf("ARCHIVED list = %+v, want only %s", archivedList, archived.ID)
	}
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
func TestClaimMissingClassMapsToUnprocessable(t *testing.T) {
	t.Parallel()
	batches := newMemBatches()
	classes := newMemClasses() // deliberately no class: roster points at missing data
	members := newMemMembers()
	svc := NewClaimService(batches, classes, members, &memIAM{}, &fakeRegistrar{},
		immediateTx{}, newTestClock(), nil, testLogger())

	_, err := svc.Claim(context.Background(), ClaimInput{
		StudentID: "2202506853", Name: "张三", Username: "zhangsan", Password: "password123",
	})
	if err == nil {
		t.Fatal("claim with missing roster class accepted")
	}
	if code, ok := domain.CodeOf(err); !ok || code != domain.CodeUnprocessable {
		t.Fatalf("domain code = %q/%v, want UNPROCESSABLE", code, ok)
	}
	// F-4 (project owner ruling): maps to 422 UNPROCESSABLE, never 500.
	mapped := AsProblem(err)
	var problemErr *problem.Error
	if !errors.As(mapped, &problemErr) {
		t.Fatalf("AsProblem returned %T (%v), want *problem.Error", mapped, mapped)
	}
	if problemErr.Code != problem.Unprocessable || problem.StatusFor(problemErr.Code) != 422 {
		t.Fatalf("problem = %+v status=%d, want UNPROCESSABLE/422", problemErr, problem.StatusFor(problemErr.Code))
	}
}
