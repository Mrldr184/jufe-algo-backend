package app

// Roster browse/correct/delete use cases (《班级与名单》).
//
// The roster (org.students) is the single source of names and placements, so the
// admin needs three things after a bad import: see the affected rows, fix one row,
// and remove one row. Bulk cleanup (clear) lives in roster_clear.go.
//
// A manual edit and a row deletion never touch iam.users: the account is identity,
// the roster is administrative placement. Only the membership projection is
// rewritten/cleared, in the same transaction.

import (
	"context"
	"log/slog"

	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/platform/audit"

	"jufe-algo/internal/platform/tx"

	iamapp "jufe-algo/internal/iam/app"
)

// claimLookupChunk bounds one IAM student-id batch (the port takes a slice; do not
// send thousands of ids in one call).
const claimLookupChunk = 500

// RosterAdminDeps are the collaborators of the roster admin use case (all of them
// already exist in ORG's module wiring).
type RosterAdminDeps struct {
	Placement   *PlacementService
	Students    StudentRepo
	Memberships MembershipRepo
	Classes     ClassRepo
	// Imports only provides the import advisory lock: cleanup and import must
	// never interleave (the log itself is history and stays untouched).
	Imports RosterImportRepo
	IAM     IAMReader
	Users   iamapp.UserDirectory
	Names   NameSyncer
	Tx      tx.Runner
	Audit   audit.Writer
	Logger  *slog.Logger
}

// RosterAdminService is the roster browse/correct/delete use case.
//
// Writes of org.students' class columns and org.memberships go through
// PlacementService (the single writer, 《数据长什么样》); the repos are only read here.
type RosterAdminService struct {
	placement   *PlacementService
	students    StudentRepo
	memberships MembershipRepo
	classes     ClassRepo
	imports     RosterImportRepo
	iam         IAMReader
	users       iamapp.UserDirectory
	names       NameSyncer
	tx          tx.Runner
	audit       audit.Writer
	logger      *slog.Logger
}

// NewRosterAdminService wires the roster admin use case.
func NewRosterAdminService(deps RosterAdminDeps) *RosterAdminService {
	return &RosterAdminService{placement: deps.Placement, students: deps.Students,
		memberships: deps.Memberships, classes: deps.Classes, imports: deps.Imports,
		iam: deps.IAM, users: deps.Users, names: deps.Names, tx: deps.Tx,
		audit: deps.Audit, logger: deps.Logger}
}

// RosterStudentFilter is the browse query (kind/class/keyword + keyset cursor).
type RosterStudentFilter struct {
	Kind            string
	ClassID         string
	Keyword         string
	BeforeStudentID string
	Limit           int
}

// RosterStudentView is one roster row plus the projections the admin page shows.
type RosterStudentView struct {
	Student       domain.Student
	AdminClass    *ClassBrief
	ElectiveClass *ClassBrief
	// Claimed is true when an undeleted account carries this student number.
	Claimed bool
	// Account is the claimed account summary (nil when unclaimed or when the IAM
	// user reader is not wired).
	Account *UserSummary
}

// ListStudents returns one keyset page of roster rows.
func (s *RosterAdminService) ListStudents(ctx context.Context, filter RosterStudentFilter) ([]RosterStudentView, error) {
	scope, err := s.listScope(ctx, filter)
	if err != nil {
		return nil, err
	}
	students, err := s.students.ListInScope(ctx, scope)
	if err != nil {
		return nil, err
	}
	return s.views(ctx, students)
}

// listScope validates the browse filter and resolves which class column it means.
func (s *RosterAdminService) listScope(ctx context.Context, filter RosterStudentFilter) (StudentScope, error) {
	scope := StudentScope{BeforeStudentID: filter.BeforeStudentID, Limit: filter.Limit}
	if filter.Kind != "" {
		kind, err := domain.ValidateRosterKind(filter.Kind)
		if err != nil {
			return StudentScope{}, err
		}
		scope.Kind = kind
	}
	keyword, err := domain.ValidateRosterKeyword(filter.Keyword)
	if err != nil {
		return StudentScope{}, err
	}
	scope.Keyword = keyword
	if filter.ClassID == "" {
		return scope, nil
	}
	class, err := s.classes.Get(ctx, filter.ClassID)
	if err != nil {
		return StudentScope{}, err // missing class -> NOT_FOUND
	}
	if scope.Kind != "" && scope.Kind != class.Type {
		return StudentScope{}, domain.Unprocessable("班级 %q 的类型是 %s，与筛选的名单类型 %s 不一致",
			class.Name, class.Type, scope.Kind)
	}
	// A class filter alone means "the column that class lives in".
	scope.Kind = class.Type
	scope.ClassID = class.ID
	return scope, nil
}

// views adds the class/account projection to a page of roster rows. It reads the
// class catalog once (a small table) instead of joining iam/org in the repo.
func (s *RosterAdminService) views(ctx context.Context, students []domain.Student) ([]RosterStudentView, error) {
	if len(students) == 0 {
		return nil, nil
	}
	classByID, err := s.classBriefs(ctx)
	if err != nil {
		return nil, err
	}
	userByStudent, err := s.claimedUsers(ctx, studentIDsOf(students))
	if err != nil {
		return nil, err
	}
	accounts, err := s.accounts(ctx, userByStudent)
	if err != nil {
		return nil, err
	}
	out := make([]RosterStudentView, 0, len(students))
	for _, student := range students {
		userID := userByStudent[student.StudentID]
		view := RosterStudentView{Student: student, Claimed: userID != "",
			AdminClass: classByID[student.AdminClassID], ElectiveClass: classByID[student.ElectiveClassID]}
		if summary, ok := accounts[userID]; ok {
			summary := summary
			view.Account = &summary
		}
		out = append(out, view)
	}
	return out, nil
}

// classBriefs indexes every class by id (roster rows point at org.classes).
func (s *RosterAdminService) classBriefs(ctx context.Context) (map[string]*ClassBrief, error) {
	classes, err := s.classes.List(ctx, ClassListFilter{})
	if err != nil {
		return nil, err
	}
	out := make(map[string]*ClassBrief, len(classes))
	for _, class := range classes {
		brief := toBrief(class)
		out[class.ID] = &brief
	}
	return out, nil
}

// accounts resolves the claimed accounts' public summaries (username for display).
func (s *RosterAdminService) accounts(ctx context.Context, userByStudent map[string]string) (map[string]UserSummary, error) {
	if len(userByStudent) == 0 || s.users == nil {
		return nil, nil
	}
	ids := make([]string, 0, len(userByStudent))
	for _, userID := range userByStudent {
		ids = append(ids, userID)
	}
	summaries, err := s.users.GetUsersByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]UserSummary, len(summaries))
	for _, summary := range summaries {
		out[summary.ID] = summary
	}
	return out, nil
}

// claimedUsers maps student numbers to existing accounts in bounded batches.
func (s *RosterAdminService) claimedUsers(ctx context.Context, studentIDs []string) (map[string]string, error) {
	out := make(map[string]string, len(studentIDs))
	for start := 0; start < len(studentIDs); start += claimLookupChunk {
		end := start + claimLookupChunk
		if end > len(studentIDs) {
			end = len(studentIDs)
		}
		found, err := s.iam.GetUsersByStudentIDs(ctx, studentIDs[start:end])
		if err != nil {
			return nil, err
		}
		for studentID, userID := range found {
			out[studentID] = userID
		}
	}
	return out, nil
}

// claimedUser returns the account of one roster student ("" when unclaimed).
func (s *RosterAdminService) claimedUser(ctx context.Context, studentID string) (string, error) {
	users, err := s.iam.GetUsersByStudentIDs(ctx, []string{studentID})
	if err != nil {
		return "", err
	}
	return users[studentID], nil
}

// studentIDsOf lists the roster keys of a page/scope.
func studentIDsOf(students []domain.Student) []string {
	out := make([]string, 0, len(students))
	for _, student := range students {
		out = append(out, student.StudentID)
	}
	return out
}

// userIDsOf lists the account ids of a student-number mapping.
func userIDsOf(users map[string]string) []string {
	out := make([]string, 0, len(users))
	for _, userID := range users {
		out = append(out, userID)
	}
	return out
}
