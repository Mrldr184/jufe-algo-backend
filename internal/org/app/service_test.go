package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/org/internal/parser"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/platform/authz"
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
	if class.CreatedAt.IsZero() {
		class.CreatedAt = time.Now()
	}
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

func (m *memClasses) List(_ context.Context, filter ClassListFilter) ([]domain.Class, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []domain.Class{}
	for _, class := range m.items {
		if filter.Type != "" && class.Type != filter.Type {
			continue
		}
		if filter.Status != "" && class.Status != filter.Status {
			continue
		}
		out = append(out, class)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	if filter.After != nil {
		filtered := out[:0]
		for _, class := range out {
			if class.Name > filter.After.Name || (class.Name == filter.After.Name && class.ID > filter.After.ID) {
				filtered = append(filtered, class)
			}
		}
		out = filtered
	}
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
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

type memStudents struct {
	mu    sync.Mutex
	items map[string]domain.Student
}

func newMemStudents() *memStudents { return &memStudents{items: map[string]domain.Student{}} }

func (m *memStudents) GetForShare(_ context.Context, studentID string) (domain.Student, bool, error) {
	return m.get(studentID)
}

func (m *memStudents) GetForUpdate(_ context.Context, studentID string) (domain.Student, bool, error) {
	return m.get(studentID)
}

func (m *memStudents) get(studentID string) (domain.Student, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	student, ok := m.items[studentID]
	return student, ok, nil
}

func (m *memStudents) Insert(_ context.Context, student domain.Student) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items[student.StudentID] = student
	return nil
}

func (m *memStudents) UpdateAdmin(_ context.Context, student domain.Student) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items[student.StudentID] = student
	return nil
}

func (m *memStudents) UpdateElective(_ context.Context, studentID, classID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	student := m.items[studentID]
	student.ElectiveClassID = classID
	m.items[studentID] = student
	return nil
}

func (m *memStudents) move(classType, sourceID, targetID string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var moved int64
	for id, student := range m.items {
		if classType == domain.ClassTypeElective {
			if student.ElectiveClassID == sourceID {
				student.ElectiveClassID = targetID
				m.items[id] = student
				moved++
			}
			continue
		}
		if student.AdminClassID == sourceID {
			student.AdminClassID = targetID
			m.items[id] = student
			moved++
		}
	}
	return moved
}

func (m *memStudents) MoveAdmin(_ context.Context, sourceID, targetID string) (int64, error) {
	return m.move(domain.ClassTypeAdmin, sourceID, targetID), nil
}

func (m *memStudents) MoveElective(_ context.Context, sourceID, targetID string) (int64, error) {
	return m.move(domain.ClassTypeElective, sourceID, targetID), nil
}

func (m *memStudents) count(classType, classID string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, student := range m.items {
		if classType == domain.ClassTypeElective {
			if student.ElectiveClassID == classID {
				n++
			}
			continue
		}
		if student.AdminClassID == classID {
			n++
		}
	}
	return n
}

func (m *memStudents) CountAdmin(_ context.Context, classID string) (int64, error) {
	return m.count(domain.ClassTypeAdmin, classID), nil
}

func (m *memStudents) CountElective(_ context.Context, classID string) (int64, error) {
	return m.count(domain.ClassTypeElective, classID), nil
}

func (m *memStudents) ListByIDs(_ context.Context, ids []string) ([]domain.Student, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.Student, 0, len(ids))
	for _, id := range ids {
		if student, ok := m.items[id]; ok {
			out = append(out, student)
		}
	}
	return out, nil
}

// ListInScope mirrors the SQL filter/keyset semantics on the in-memory map.
func (m *memStudents) ListInScope(_ context.Context, scope StudentScope) ([]domain.Student, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.items))
	for id := range m.items {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]domain.Student, 0, len(ids))
	for _, id := range ids {
		student := m.items[id]
		if !studentInScope(scope, student) {
			continue
		}
		if scope.BeforeStudentID != "" && student.StudentID <= scope.BeforeStudentID {
			continue
		}
		if scope.Limit > 0 && len(out) == scope.Limit {
			break
		}
		out = append(out, student)
	}
	return out, nil
}

// studentInScope mirrors the kind/class/keyword predicates of the list query.
func studentInScope(scope StudentScope, student domain.Student) bool {
	if scope.Kind == domain.RosterKindAdmin && !student.AdminClass() {
		return false
	}
	if scope.Kind == domain.RosterKindElective && !student.ElectiveClass() {
		return false
	}
	if scope.ClassID != "" && student.AdminClassID != scope.ClassID && student.ElectiveClassID != scope.ClassID {
		return false
	}
	if scope.Keyword != "" && !strings.HasPrefix(student.StudentID, scope.Keyword) &&
		!strings.Contains(student.Name, scope.Keyword) {
		return false
	}
	return true
}

func (m *memStudents) UpdateManual(_ context.Context, student domain.Student) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.items[student.StudentID]
	if !ok {
		return nil
	}
	current.Name, current.College, current.Major = student.Name, student.College, student.Major
	current.AdminClassID, current.ElectiveClassID = student.AdminClassID, student.ElectiveClassID
	m.items[student.StudentID] = current
	return nil
}

func (m *memStudents) DeleteByIDs(_ context.Context, studentIDs []string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var deleted int64
	for _, id := range studentIDs {
		if _, ok := m.items[id]; ok {
			delete(m.items, id)
			deleted++
		}
	}
	return deleted, nil
}

func (m *memStudents) DetachAdminByIDs(_ context.Context, studentIDs []string) (int64, error) {
	return m.detach(studentIDs, domain.ClassTypeAdmin), nil
}

func (m *memStudents) DetachElectiveByIDs(_ context.Context, studentIDs []string) (int64, error) {
	return m.detach(studentIDs, domain.ClassTypeElective), nil
}

func (m *memStudents) detach(studentIDs []string, classType string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var detached int64
	for _, id := range studentIDs {
		student, ok := m.items[id]
		if !ok {
			continue
		}
		if classType == domain.ClassTypeElective {
			student.ElectiveClassID = ""
		} else {
			student.AdminClassID = ""
		}
		m.items[id] = student
		detached++
	}
	return detached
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

func (m *memMembers) Create(_ context.Context, userID, adminClassID, electiveClassID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows[userID] = Membership{UserID: userID, AdminClassID: adminClassID, ElectiveClassID: electiveClassID}
	return nil
}

func (m *memMembers) SetAdmin(_ context.Context, userID, classID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	row := m.rows[userID]
	row.UserID, row.AdminClassID = userID, classID
	m.rows[userID] = row
	return nil
}

func (m *memMembers) SetElective(_ context.Context, userID, classID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	row := m.rows[userID]
	row.UserID, row.ElectiveClassID = userID, classID
	m.rows[userID] = row
	return nil
}

func (m *memMembers) move(classType, sourceID, targetID string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var moved int64
	for id, row := range m.rows {
		if classType == domain.ClassTypeElective {
			if row.ElectiveClassID == sourceID {
				row.ElectiveClassID = targetID
				m.rows[id] = row
				moved++
			}
			continue
		}
		if row.AdminClassID == sourceID {
			row.AdminClassID = targetID
			m.rows[id] = row
			moved++
		}
	}
	return moved
}

func (m *memMembers) MoveAdmin(_ context.Context, sourceID, targetID string) (int64, error) {
	return m.move(domain.ClassTypeAdmin, sourceID, targetID), nil
}

func (m *memMembers) MoveElective(_ context.Context, sourceID, targetID string) (int64, error) {
	return m.move(domain.ClassTypeElective, sourceID, targetID), nil
}

func (m *memMembers) Delete(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, userID)
	return nil
}

func (m *memMembers) ListByClass(_ context.Context, classID, classType string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for id, row := range m.rows {
		if (classType == domain.ClassTypeElective && row.ElectiveClassID == classID) ||
			(classType != domain.ClassTypeElective && row.AdminClassID == classID) {
			out = append(out, id)
		}
	}
	return out, nil
}

func (m *memMembers) ListAll(_ context.Context) ([]Membership, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Membership, 0, len(m.rows))
	for _, row := range m.rows {
		out = append(out, row)
	}
	return out, nil
}

func (m *memMembers) count(classType, classID string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, row := range m.rows {
		if classType == domain.ClassTypeElective {
			if row.ElectiveClassID == classID {
				n++
			}
			continue
		}
		if row.AdminClassID == classID {
			n++
		}
	}
	return n
}

func (m *memMembers) CountAdmin(_ context.Context, classID string) (int64, error) {
	return m.count(domain.ClassTypeAdmin, classID), nil
}

func (m *memMembers) CountElective(_ context.Context, classID string) (int64, error) {
	return m.count(domain.ClassTypeElective, classID), nil
}

func (m *memMembers) ClearAdmin(_ context.Context, classID string) (int64, error) {
	return m.clear(domain.ClassTypeAdmin, classID, nil), nil
}

func (m *memMembers) ClearElective(_ context.Context, classID string) (int64, error) {
	return m.clear(domain.ClassTypeElective, classID, nil), nil
}

func (m *memMembers) ClearAdminByUserIDs(_ context.Context, userIDs []string) (int64, error) {
	return m.clear(domain.ClassTypeAdmin, "", userIDs), nil
}

func (m *memMembers) ClearElectiveByUserIDs(_ context.Context, userIDs []string) (int64, error) {
	return m.clear(domain.ClassTypeElective, "", userIDs), nil
}

// clear mirrors the column clears: classID "" means every row, userIDs nil means
// every account.
func (m *memMembers) clear(classType, classID string, userIDs []string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	only := make(map[string]bool, len(userIDs))
	for _, id := range userIDs {
		only[id] = true
	}
	var cleared int64
	for id, row := range m.rows {
		if len(only) > 0 && !only[id] {
			continue
		}
		if classType == domain.ClassTypeElective {
			if row.ElectiveClassID == "" || (classID != "" && row.ElectiveClassID != classID) {
				continue
			}
			row.ElectiveClassID = ""
		} else {
			if row.AdminClassID == "" || (classID != "" && row.AdminClassID != classID) {
				continue
			}
			row.AdminClassID = ""
		}
		m.rows[id] = row
		cleared++
	}
	return cleared
}

type memImports struct {
	mu         sync.Mutex
	items      []RosterImport
	locked     int
	nextErr    error
	createErr  error
	lastFilter RosterImportFilter
}

func newMemImports() *memImports { return &memImports{} }

func (m *memImports) AcquireLock(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.locked++
	return m.nextErr
}

func (m *memImports) Create(_ context.Context, log RosterImport) (RosterImport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.createErr != nil {
		return RosterImport{}, m.createErr
	}
	if log.CreatedAt.IsZero() {
		log.CreatedAt = time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	}
	m.items = append(m.items, log)
	return log, nil
}

func (m *memImports) List(_ context.Context, filter RosterImportFilter) ([]RosterImport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastFilter = filter
	out := make([]RosterImport, 0, len(m.items))
	for _, log := range m.items {
		if filter.Kind != "" && log.Kind != filter.Kind {
			continue
		}
		if filter.Status != "" && log.Status != filter.Status {
			continue
		}
		out = append(out, log)
	}
	return out, nil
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

func equalFold(a, b string) bool { return strings.EqualFold(a, b) }

func newTestClock() *clock.Fixed { return clock.NewFixed(time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)) }

// testAdminActor mirrors the private HTTP surface, which performs management
// writes as the authenticated session principal (never an empty placeholder).
func testAdminActor() authz.Principal {
	return authz.Principal{UserID: "0192f0c4-7a3b-7c4d-8e9f-000000000001", Name: "管理员", Role: authz.RoleAdmin}
}

// newPlacementFor builds a placement service over the in-memory repos.
func newPlacementFor(students *memStudents, members *memMembers) *PlacementService {
	return NewPlacementService(students, members)
}

// ───────────────────────── class service ─────────────────────────

func TestClassServiceCreateRestoreArchive(t *testing.T) {
	t.Parallel()
	classes := newMemClasses()
	placement := newPlacementFor(newMemStudents(), newMemMembers())
	svc := NewClassService(classes, placement, immediateTx{}, newTestClock(), nil, testLogger())

	created, err := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "admin", Name: " 软件工程251 "})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.Type != domain.ClassTypeAdmin || created.Name != "软件工程251" {
		t.Fatalf("created = %+v", created)
	}
	if _, err := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "软件工程251"}); err == nil {
		t.Fatal("duplicate active class accepted")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeAlreadyExists {
		t.Fatalf("duplicate class code = %q/%v, want ALREADY_EXISTS", code, ok)
	}

	// Archive an empty class (repeat archive is idempotent success), then create
	// the same name again -> restored (same id, ACTIVE).
	if _, err := svc.Archive(context.Background(), testAdminActor(), created.ID); err != nil {
		t.Fatalf("Archive: %v", err)
	}
	if _, err := svc.Archive(context.Background(), testAdminActor(), created.ID); err != nil {
		t.Fatalf("repeat archive must be idempotent success: %v", err)
	}
	restored, err := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "软件工程251"})
	if err != nil {
		t.Fatalf("restore Create: %v", err)
	}
	if restored.ID != created.ID || restored.Status != domain.ClassStatusActive {
		t.Fatalf("restored = %+v", restored)
	}
}

func TestClassServiceArchiveBlockedByRosterStudent(t *testing.T) {
	t.Parallel()
	classes := newMemClasses()
	students := newMemStudents()
	members := newMemMembers()
	placement := newPlacementFor(students, members)
	svc := NewClassService(classes, placement, immediateTx{}, newTestClock(), nil, testLogger())
	created, err := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "软工252"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// 未认领的名单学生也算引用：否则班级归档后这些学生永远无法认领。
	if err := students.Insert(context.Background(), domain.Student{
		StudentID: "2202506853", Name: "张三", AdminClassID: created.ID,
	}); err != nil {
		t.Fatalf("seed student: %v", err)
	}
	_, err = svc.Archive(context.Background(), testAdminActor(), created.ID)
	if err == nil {
		t.Fatal("archive with roster students accepted")
	}
	if code, ok := domain.CodeOf(err); !ok || code != domain.CodeFailedPrecondition {
		t.Fatalf("code = %q/%v", code, ok)
	}
	// 迁移学生后再归档必须成功（合并/转班是唯一出路）。
	delete(students.items, "2202506853")
	if _, err := svc.Archive(context.Background(), testAdminActor(), created.ID); err != nil {
		t.Fatalf("archive after removing the student: %v", err)
	}
}

func TestClassServiceArchiveBlockedByMembership(t *testing.T) {
	t.Parallel()
	classes := newMemClasses()
	students := newMemStudents()
	members := newMemMembers()
	placement := newPlacementFor(students, members)
	svc := NewClassService(classes, placement, immediateTx{}, newTestClock(), nil, testLogger())
	created, err := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "软工253"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := members.SetAdmin(context.Background(), uuid.NewString(), created.ID); err != nil {
		t.Fatalf("seed membership: %v", err)
	}
	if _, err := svc.Archive(context.Background(), testAdminActor(), created.ID); err == nil {
		t.Fatal("archive with claimed members accepted")
	}
}

func TestClassServiceMergeMovesStudentsAndMembers(t *testing.T) {
	t.Parallel()
	classes := newMemClasses()
	students := newMemStudents()
	members := newMemMembers()
	placement := newPlacementFor(students, members)
	svc := NewClassService(classes, placement, immediateTx{}, newTestClock(), nil, testLogger())
	src, _ := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "源班"})
	dst, _ := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "目标班"})
	if err := students.Insert(context.Background(), domain.Student{StudentID: "2202506853", Name: "张三", AdminClassID: src.ID}); err != nil {
		t.Fatalf("seed student: %v", err)
	}
	userID := uuid.NewString()
	if err := members.SetAdmin(context.Background(), userID, src.ID); err != nil {
		t.Fatalf("seed membership: %v", err)
	}
	moved, err := svc.Merge(context.Background(), testAdminActor(), MergeInput{SourceID: src.ID, TargetID: dst.ID})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if moved != 1 {
		t.Fatalf("moved_members = %d, want 1 (only claimed members count)", moved)
	}
	archived, err := svc.Get(context.Background(), src.ID)
	if err != nil || archived.Status != domain.ClassStatusArchived {
		t.Fatalf("source after merge = %+v, %v", archived, err)
	}
	if students.items["2202506853"].AdminClassID != dst.ID {
		t.Fatalf("student admin class = %q, want %q", students.items["2202506853"].AdminClassID, dst.ID)
	}
	if members.rows[userID].AdminClassID != dst.ID {
		t.Fatalf("membership admin class = %q, want %q", members.rows[userID].AdminClassID, dst.ID)
	}
	if _, err := svc.Merge(context.Background(), testAdminActor(), MergeInput{SourceID: src.ID, TargetID: dst.ID}); err == nil {
		t.Fatal("repeat merge accepted")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeFailedPrecondition {
		t.Fatalf("repeat merge code = %q/%v, want FAILED_PRECONDITION", code, ok)
	}
	elective, err := svc.Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ELECTIVE", Name: "算法选班A"})
	if err != nil {
		t.Fatalf("create elective: %v", err)
	}
	if _, err := svc.Merge(context.Background(), testAdminActor(), MergeInput{SourceID: dst.ID, TargetID: elective.ID}); err == nil {
		t.Fatal("cross-type merge accepted")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeFailedPrecondition {
		t.Fatalf("cross-type merge code = %q/%v, want FAILED_PRECONDITION", code, ok)
	}
}

func TestClassServiceListDefaultsToActive(t *testing.T) {
	t.Parallel()
	classes := newMemClasses()
	placement := newPlacementFor(newMemStudents(), newMemMembers())
	svc := NewClassService(classes, placement, immediateTx{}, newTestClock(), nil, testLogger())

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

	defaultPage, err := svc.List(context.Background(), ListQuery{})
	if err != nil {
		t.Fatalf("List default: %v", err)
	}
	defaultList := defaultPage.Items
	if len(defaultList) != 1 || defaultList[0].ID != active.ID {
		t.Fatalf("default list = %+v, want only ACTIVE class %s", defaultList, active.ID)
	}

	archivedPage, err := svc.List(context.Background(), ListQuery{Status: domain.ClassStatusArchived})
	if err != nil {
		t.Fatalf("List ARCHIVED: %v", err)
	}
	archivedList := archivedPage.Items
	if len(archivedList) != 1 || archivedList[0].ID != archived.ID {
		t.Fatalf("ARCHIVED list = %+v, want only %s", archivedList, archived.ID)
	}
}

// TestClassServiceListPaginatesWithoutGapsOrDuplicates pins the keyset page
// semantics: limit+1 lookahead, stable (name,id) order, filters kept on every
// page, and concatenating the pages equals the full filtered list.
func TestClassServiceListPaginatesWithoutGapsOrDuplicates(t *testing.T) {
	t.Parallel()
	classes := newMemClasses()
	placement := newPlacementFor(newMemStudents(), newMemMembers())
	svc := NewClassService(classes, placement, immediateTx{}, newTestClock(), nil, testLogger())
	ctx := context.Background()
	for _, name := range []string{"E班", "C班", "A班", "D班", "B班"} {
		if _, err := svc.Create(ctx, testAdminActor(), CreateClassInput{Type: "ADMIN", Name: name}); err != nil {
			t.Fatalf("Create %s: %v", name, err)
		}
	}
	elective, err := svc.Create(ctx, testAdminActor(), CreateClassInput{Type: "ELECTIVE", Name: "A选课班"})
	if err != nil {
		t.Fatalf("Create elective: %v", err)
	}
	archived, err := svc.Create(ctx, testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "0归档班"})
	if err != nil {
		t.Fatalf("Create archived: %v", err)
	}
	classes.items[archived.ID] = domain.Class{ID: archived.ID, Type: "ADMIN", Name: archived.Name, Status: domain.ClassStatusArchived}

	var got []string
	var after *ClassCursor
	pages := 0
	for {
		page, listErr := svc.List(ctx, ListQuery{Type: "ADMIN", Limit: 2, After: after})
		if listErr != nil {
			t.Fatalf("List page %d: %v", pages+1, listErr)
		}
		pages++
		for _, class := range page.Items {
			got = append(got, class.Name)
		}
		if !page.HasMore {
			break
		}
		if len(page.Items) == 0 {
			t.Fatal("HasMore=true with an empty page")
		}
		last := page.Items[len(page.Items)-1]
		after = &ClassCursor{Name: last.Name, ID: last.ID}
		if pages > 10 {
			t.Fatal("class pagination did not terminate")
		}
	}
	if pages != 3 || strings.Join(got, ",") != "A班,B班,C班,D班,E班" {
		t.Fatalf("pages=%d names=%v, want 3 pages [A班 B班 C班 D班 E班]", pages, got)
	}

	archivedPage, err := svc.List(ctx, ListQuery{Type: "ADMIN", Status: domain.ClassStatusArchived, Limit: 20})
	if err != nil || len(archivedPage.Items) != 1 || archivedPage.Items[0].ID != archived.ID || archivedPage.HasMore {
		t.Fatalf("archived page = %+v (%v), want only archived class", archivedPage, err)
	}
	electivePage, err := svc.List(ctx, ListQuery{Type: "ELECTIVE", Limit: 20})
	if err != nil || len(electivePage.Items) != 1 || electivePage.Items[0].ID != elective.ID {
		t.Fatalf("elective page = %+v (%v), want only elective class", electivePage, err)
	}
	if _, err := svc.List(ctx, ListQuery{Limit: 101}); err == nil {
		t.Fatal("limit=101 must be rejected")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeInvalidArgument {
		t.Fatalf("limit=101 error = %v, want domain INVALID_ARGUMENT", err)
	}
}

// ───────────────────────── roster import ─────────────────────────

const adminCSV = "学号,姓名,学院,专业,班级\n0256853,张三,信息学院,软件工程,软件工程251\n"

func newRosterFixture() (*RosterService, *memClasses, *memStudents, *memMembers, *memImports) {
	classes := newMemClasses()
	students := newMemStudents()
	members := newMemMembers()
	imports := newMemImports()
	placement := newPlacementFor(students, members)
	svc := NewRosterService(placement, classes, imports, &memIAM{users: map[string]string{}}, nil, immediateTx{}, newTestClock(), nil, testLogger())
	return svc, classes, students, members, imports
}

func TestRosterImportWritesStudentsAndLog(t *testing.T) {
	t.Parallel()
	svc, classes, students, _, imports := newRosterFixture()
	actor := testAdminActor()

	result, err := svc.Import(context.Background(), actor, ImportInput{
		Kind: "ADMIN", FileName: "r.csv", Data: []byte(adminCSV),
	})
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if result.Import.Status != domain.RosterImportStatusSucceeded || result.Import.TotalRows != 1 ||
		result.Import.InsertedRows != 1 || result.Import.UpdatedRows != 0 || result.Import.UnchangedRows != 0 {
		t.Fatalf("import log = %+v", result.Import)
	}
	class, found, err := classes.GetByTypeAndName(context.Background(), domain.ClassTypeAdmin, "软件工程251")
	if err != nil || !found {
		t.Fatalf("class not created: %v", err)
	}
	student := students.items["2202506853"]
	if student.AdminClassID != class.ID || student.Name != "张三" || student.College != "信息学院" {
		t.Fatalf("student = %+v", student)
	}
	if len(imports.items) != 1 || imports.locked != 1 {
		t.Fatalf("imports = %d locked=%d, want 1/1", len(imports.items), imports.locked)
	}

	// 重复导入同一文件：幂等，计 reported unchanged，不产生第二条学生。
	again, err := svc.Import(context.Background(), actor, ImportInput{
		Kind: "ADMIN", FileName: "r.csv", Data: []byte(adminCSV),
	})
	if err != nil {
		t.Fatalf("second Import: %v", err)
	}
	if again.Import.TotalRows != 1 || again.Import.InsertedRows != 0 || again.Import.UpdatedRows != 0 || again.Import.UnchangedRows != 1 {
		t.Fatalf("second import log = %+v", again.Import)
	}
	if len(students.items) != 1 {
		t.Fatalf("students = %d after repeat import, want 1", len(students.items))
	}
}

func TestRosterImportKeepsEmptyOptionalFields(t *testing.T) {
	t.Parallel()
	svc, _, students, _, _ := newRosterFixture()
	actor := testAdminActor()
	if _, err := svc.Import(context.Background(), actor, ImportInput{
		Kind: "ADMIN", FileName: "a.csv", Data: []byte(adminCSV),
	}); err != nil {
		t.Fatalf("first import: %v", err)
	}
	// 学院/专业留空：不得把已有值清掉。
	sparse := "学号,姓名,学院,专业,班级\n2202506853,张三,,,软件工程251\n"
	if _, err := svc.Import(context.Background(), actor, ImportInput{
		Kind: "ADMIN", FileName: "b.csv", Data: []byte(sparse),
	}); err != nil {
		t.Fatalf("sparse import: %v", err)
	}
	if students.items["2202506853"].College != "信息学院" || students.items["2202506853"].Major != "软件工程" {
		t.Fatalf("empty optional fields overwrote stored values: %+v", students.items["2202506853"])
	}
}

func TestRosterImportElectiveOnly(t *testing.T) {
	t.Parallel()
	svc, classes, students, _, _ := newRosterFixture()
	actor := testAdminActor()
	if _, err := svc.Import(context.Background(), actor, ImportInput{
		Kind: "ADMIN", FileName: "a.csv", Data: []byte(adminCSV),
	}); err != nil {
		t.Fatalf("admin import: %v", err)
	}
	elective := "学号,姓名,班级\n2202506853,张三,算法选班A\n2202507000,李四,算法选班A\n"
	result, err := svc.Import(context.Background(), actor, ImportInput{
		Kind: "ELECTIVE", FileName: "e.csv", Data: []byte(elective),
	})
	if err != nil {
		t.Fatalf("elective import: %v", err)
	}
	if result.Import.InsertedRows != 1 || result.Import.UpdatedRows != 1 {
		t.Fatalf("elective log = %+v", result.Import)
	}
	class, found, _ := classes.GetByTypeAndName(context.Background(), domain.ClassTypeElective, "算法选班A")
	if !found {
		t.Fatal("elective class not created")
	}
	existing := students.items["2202506853"]
	if existing.AdminClassID == "" || existing.ElectiveClassID != class.ID || existing.College != "信息学院" {
		t.Fatalf("existing student = %+v", existing)
	}
	fresh := students.items["2202507000"]
	if fresh.AdminClassID != "" || fresh.ElectiveClassID != class.ID || fresh.Name != "李四" {
		t.Fatalf("elective-only student = %+v", fresh)
	}
}

// TestRosterImportFailureCases covers the failure boundaries: validation
// failure (500/422/400) leaves exactly one FAILED log when the upload reached
// the use case, while 415 media-type rejection leaves no log; an unwritable
// FAILED log surfaces as 500 instead of hiding the outage behind the 4xx.
func TestRosterImportFailureCases(t *testing.T) {
	t.Parallel()
	dupCSV := []byte("学号,姓名,学院,专业,班级\n2202506853,张三,信息,计科,A\n2202506853,张三,信息,计科,B\n")
	cases := []struct {
		name            string
		source          string
		fileName        string
		data            []byte
		createErr       error
		wantDomainCode  string
		wantProblem     problem.Code
		wantProblemHTTP int
		wantMediaType   bool
		wantLogs        int
		wantLogStatus   string
		wantMessage     []string
	}{
		{
			name: "duplicate ids leave FAILED log with file and row", fileName: "dup.csv", data: dupCSV,
			wantDomainCode: domain.CodeUnprocessable, wantLogs: 1,
			wantLogStatus: domain.RosterImportStatusFailed, wantMessage: []string{"dup.csv", "第 3 行"},
		},
		{
			name: "unsupported extension writes no log", fileName: "roster.txt", data: []byte("x"),
			wantMediaType: true, wantLogs: 0,
		},
		{
			name: "JWC csv writes no log", source: "JWC", fileName: "jwc.csv",
			data:          []byte("学号,姓名,班级\n2202506853,张三,虚拟现实技术261\n"),
			wantMediaType: true, wantLogs: 0,
		},
		{
			name: "zero-byte file leaves FAILED log with zero counts", fileName: "empty.xlsx", data: nil,
			wantDomainCode: domain.CodeInvalidArgument, wantLogs: 1,
			wantLogStatus: domain.RosterImportStatusFailed,
			wantMessage:   []string{"empty.xlsx", "名单文件为空"},
		},
		{
			name: "unwritable FAILED log returns 500", fileName: "dup.csv", data: dupCSV,
			createErr:   errors.New("database is down"),
			wantProblem: problem.Internal, wantProblemHTTP: 500, wantLogs: 0,
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			svc, _, students, _, imports := newRosterFixture()
			imports.createErr = tc.createErr
			_, err := svc.Import(context.Background(), testAdminActor(), ImportInput{
				Kind: "ADMIN", Source: tc.source, FileName: tc.fileName, Data: tc.data,
			})
			switch {
			case tc.wantProblemHTTP != 0:
				p := problem.AsError(err)
				if p == nil || p.Status != tc.wantProblemHTTP || p.Code != tc.wantProblem {
					t.Fatalf("problem = %+v, want %d %s (err=%v)", p, tc.wantProblemHTTP, tc.wantProblem, err)
				}
			case tc.wantMediaType:
				var mediaTypeErr *parser.UnsupportedMediaTypeError
				if !errors.As(err, &mediaTypeErr) {
					t.Fatalf("err = %T (%v), want UnsupportedMediaTypeError", err, err)
				}
			default:
				if code, ok := domain.CodeOf(err); !ok || code != tc.wantDomainCode {
					t.Fatalf("code = %q/%v, want %s (err=%v)", code, ok, tc.wantDomainCode, err)
				}
			}
			if len(students.items) != 0 {
				t.Fatalf("students written despite failure: %d", len(students.items))
			}
			if len(imports.items) != tc.wantLogs {
				t.Fatalf("logs = %d, want %d: %+v", len(imports.items), tc.wantLogs, imports.items)
			}
			if tc.wantLogs == 1 {
				logged := imports.items[0]
				if logged.Status != tc.wantLogStatus {
					t.Fatalf("failed log = %+v, want status %s", logged, tc.wantLogStatus)
				}
				if tc.fileName == "empty.xlsx" && logged.TotalRows != 0 {
					t.Fatalf("failed log = %+v, want zero counts", logged)
				}
				for _, part := range tc.wantMessage {
					if !strings.Contains(logged.ErrorMessage, part) {
						t.Fatalf("error_message = %q, want %q", logged.ErrorMessage, part)
					}
				}
			}
		})
	}
}

// jwcWorkbook builds a small academic-affairs "班级名册" workbook. The ids and
// names are synthetic; real student data never enters the repository.
func jwcWorkbook(t *testing.T, rows [][]string) []byte {
	t.Helper()
	workbook := excelize.NewFile()
	defer func() { _ = workbook.Close() }()
	sheet := workbook.GetSheetName(0)
	for rowIndex, row := range rows {
		for colIndex, value := range row {
			axis, err := excelize.CoordinatesToCellName(colIndex+1, rowIndex+1)
			if err != nil {
				t.Fatalf("cell name: %v", err)
			}
			if err := workbook.SetCellValue(sheet, axis, value); err != nil {
				t.Fatalf("set cell %s: %v", axis, err)
			}
		}
	}
	buffer, err := workbook.WriteToBuffer()
	if err != nil {
		t.Fatalf("write workbook: %v", err)
	}
	return buffer.Bytes()
}

// TestRosterImportJWCWorkbook covers the source=JWC chain end to end at the use
// case: header aliases resolve, extra columns are ignored, and the same
// students/classes/log writes happen as with the template source.
func TestRosterImportJWCWorkbook(t *testing.T) {
	t.Parallel()
	svc, classes, students, _, imports := newRosterFixture()
	workbook := jwcWorkbook(t, [][]string{
		{"学号/工号", "姓名", "院系", "专业", "班级", "加入时间", "入学年份", "学校代码", "学校"},
		{"0256853", "张三", "虚拟现实（VR）现代产业学院", "虚拟现实技术", "虚拟现实技术261", "2026-09-01", "2026", "10421", "江西财经大学"},
		{"2202506854", "李四", "虚拟现实（VR）现代产业学院", "软件工程", "虚拟现实技术262", "2026-09-01", "2026", "10421", "江西财经大学"},
	})
	result, err := svc.Import(context.Background(), testAdminActor(), ImportInput{
		Kind: "ADMIN", Source: "JWC", FileName: "2026VR1班学生名单_161006966.xlsx", Data: workbook,
	})
	if err != nil {
		t.Fatalf("JWC import: %v", err)
	}
	if result.Import.TotalRows != 2 || result.Import.InsertedRows != 2 {
		t.Fatalf("JWC import log = %+v", result.Import)
	}
	if len(imports.items) != 1 || imports.items[0].Status != domain.RosterImportStatusSucceeded {
		t.Fatalf("import logs = %+v", imports.items)
	}
	class, found, err := classes.GetByTypeAndName(context.Background(), domain.ClassTypeAdmin, "虚拟现实技术261")
	if err != nil || !found {
		t.Fatalf("JWC class not created: %v", err)
	}
	student := students.items["2202506853"]
	if student.AdminClassID != class.ID || student.Name != "张三" || student.College != "虚拟现实（VR）现代产业学院" {
		t.Fatalf("JWC student = %+v", student)
	}
	// 重复导入同一文件：幂等，计 unchanged。
	again, err := svc.Import(context.Background(), testAdminActor(), ImportInput{
		Kind: "ADMIN", Source: "JWC", FileName: "2026VR1班学生名单_161006966.xlsx", Data: workbook,
	})
	if err != nil || again.Import.UnchangedRows != 2 || again.Import.InsertedRows != 0 {
		t.Fatalf("repeat JWC import = %+v (%v), want 2 unchanged", again.Import, err)
	}
}

// ───────────────────────── claim ─────────────────────────

func TestClaimService(t *testing.T) {
	t.Parallel()
	classes := newMemClasses()
	students := newMemStudents()
	members := newMemMembers()
	placement := newPlacementFor(students, members)
	reg := &fakeRegistrar{}
	svc := NewClaimService(placement, reg, immediateTx{}, newTestClock(), nil, testLogger())

	class, err := NewClassService(classes, placement, immediateTx{}, newTestClock(), nil, testLogger()).
		Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "软件工程251"})
	if err != nil {
		t.Fatalf("seed class: %v", err)
	}
	if err := students.Insert(context.Background(), domain.Student{
		StudentID: "2202506853", Name: "张三", College: "信息", AdminClassID: class.ID,
	}); err != nil {
		t.Fatalf("seed student: %v", err)
	}
	result, err := svc.Claim(context.Background(), ClaimInput{StudentID: " 2202506853 ", Name: " 张三 ", Username: "zhangsan", Password: "password123"})
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if result.AdminClassID != class.ID || len(reg.created) != 1 {
		t.Fatalf("claim = %+v / registrar = %+v", result, reg.created)
	}
	if result.Name != "张三" || result.StudentID != "2202506853" {
		t.Fatalf("claim identity = %+v, want trimmed 张三/2202506853", result)
	}
	// users.name 来自名单，不是提交时的拼写。
	if reg.created[0].Name != "张三" {
		t.Fatalf("registrar name = %q, want roster name 张三", reg.created[0].Name)
	}
	if result.Role != "STUDENT" || result.Status != "ACTIVE" || result.Username != "zhangsan" {
		t.Fatalf("projection not passed through: %+v", result)
	}
	if row := members.rows[result.UserID]; row.AdminClassID != class.ID || row.ElectiveClassID != "" {
		t.Fatalf("membership = %+v", row)
	}
	// 姓名不符 → 422；名单无此人 → 404；7 位学号 → 400。
	if _, err := svc.Claim(context.Background(), ClaimInput{StudentID: "2202506853", Name: "李四", Username: "lisi", Password: "password123"}); err == nil {
		t.Fatal("name mismatch accepted")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeUnprocessable {
		t.Fatalf("name mismatch code = %q/%v, want UNPROCESSABLE", code, ok)
	}
	if _, err := svc.Claim(context.Background(), ClaimInput{StudentID: "2202509999", Name: "无名", Username: "nobody", Password: "password123"}); err == nil {
		t.Fatal("unknown student accepted")
	} else if code, _ := domain.CodeOf(err); code != domain.CodeNotFound {
		t.Fatalf("unknown student code = %q, want NOT_FOUND", code)
	}
	if _, err := svc.Claim(context.Background(), ClaimInput{StudentID: "0256853", Name: "张三", Username: "short", Password: "password123"}); err == nil {
		t.Fatal("7-digit student id accepted (claim must not normalize)")
	} else if code, _ := domain.CodeOf(err); code != domain.CodeInvalidArgument {
		t.Fatalf("7-digit code = %q, want INVALID_ARGUMENT", code)
	}
}

func TestClaimServiceElectiveOnly(t *testing.T) {
	t.Parallel()
	classes := newMemClasses()
	students := newMemStudents()
	members := newMemMembers()
	placement := newPlacementFor(students, members)
	reg := &fakeRegistrar{}
	svc := NewClaimService(placement, reg, immediateTx{}, newTestClock(), nil, testLogger())

	class, err := NewClassService(classes, placement, immediateTx{}, newTestClock(), nil, testLogger()).
		Create(context.Background(), testAdminActor(), CreateClassInput{Type: "ELECTIVE", Name: "算法选班A"})
	if err != nil {
		t.Fatalf("seed class: %v", err)
	}
	if err := students.Insert(context.Background(), domain.Student{
		StudentID: "2202507000", Name: "李四", ElectiveClassID: class.ID,
	}); err != nil {
		t.Fatalf("seed student: %v", err)
	}
	result, err := svc.Claim(context.Background(), ClaimInput{StudentID: "2202507000", Name: "李四", Username: "lisi", Password: "password123"})
	if err != nil {
		t.Fatalf("elective-only claim: %v", err)
	}
	row := members.rows[result.UserID]
	if row.AdminClassID != "" || row.ElectiveClassID != class.ID {
		t.Fatalf("elective-only membership = %+v", row)
	}
}

func TestClaimErrorMapsToProblem(t *testing.T) {
	t.Parallel()
	students := newMemStudents()
	members := newMemMembers()
	svc := NewClaimService(newPlacementFor(students, members), &fakeRegistrar{},
		immediateTx{}, newTestClock(), nil, testLogger())

	_, err := svc.Claim(context.Background(), ClaimInput{
		StudentID: "2202506853", Name: "张三", Username: "zhangsan", Password: "password123",
	})
	if err == nil {
		t.Fatal("claim without a roster row accepted")
	}
	mapped := AsProblem(err)
	var problemErr *problem.Error
	if !errors.As(mapped, &problemErr) {
		t.Fatalf("AsProblem returned %T (%v), want *problem.Error", mapped, mapped)
	}
	if problemErr.Code != problem.NotFound || problem.StatusFor(problemErr.Code) != 404 {
		t.Fatalf("problem = %+v status=%d, want NOT_FOUND/404", problemErr, problem.StatusFor(problemErr.Code))
	}
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// TestRosterListImportsAllowsLookaheadLimit pins the internal lookahead allowance:
// the HTTP layer caps the client limit at 100 and passes limit+1 (101) to decide
// has_more, so 101 must be accepted by the use case while 102/0 stay invalid.
func TestRosterListImportsAllowsLookaheadLimit(t *testing.T) {
	svc, _, _, _, imports := newRosterFixture()
	ctx := context.Background()
	if _, err := svc.ListImports(ctx, RosterImportFilter{Limit: 101}); err != nil {
		t.Fatalf("ListImports(limit=101 lookahead): %v", err)
	}
	if imports.lastFilter.Limit != 101 {
		t.Fatalf("repo limit = %d, want 101", imports.lastFilter.Limit)
	}
	for _, limit := range []int{0, 102} {
		if _, err := svc.ListImports(ctx, RosterImportFilter{Limit: limit}); err == nil {
			t.Fatalf("ListImports(limit=%d) must be rejected", limit)
		}
	}
}
