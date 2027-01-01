package app

import (
	"context"
	"time"

	"jufe-algo/internal/org/internal/domain"
)

// ClassBrief is the cross-domain class projection (no PII).
type ClassBrief struct {
	ID      string
	Type    string
	Name    string
	College string
	Major   string
	Status  string
}

// Org is a user's current organization projection.
type Org struct {
	UserID        string
	AdminClass    *ClassBrief
	ElectiveClass *ClassBrief
}

// RankingOrgSnapshot is the organization slice ranking needs (listed once,
// not per user): classes by id + memberships by user id.
type RankingOrgSnapshot struct {
	Classes     map[string]ClassBrief
	Memberships map[string]Org
}

// Reader implements ORG's cross-domain read port.
type Reader struct {
	classes ClassRepo
	members MembershipRepo
}

// NewReader wires the cross-domain reader.
func NewReader(classes ClassRepo, members MembershipRepo) *Reader {
	return &Reader{classes: classes, members: members}
}

// GetUserOrg returns one user's current classes; a user without a membership
// row (new account, pre-claim) yields an empty projection.
func (r *Reader) GetUserOrg(ctx context.Context, userID string) (Org, error) {
	membership, ok, err := r.members.Get(ctx, userID)
	if err != nil {
		return Org{}, err
	}
	org := Org{UserID: userID}
	if !ok {
		return org, nil
	}
	if org.AdminClass, err = r.classBrief(ctx, membership.AdminClassID); err != nil {
		return Org{}, err
	}
	if org.ElectiveClass, err = r.classBrief(ctx, membership.ElectiveClassID); err != nil {
		return Org{}, err
	}
	return org, nil
}

// GetUserOrgs is the batch variant (rankings, rosters, exports).
func (r *Reader) GetUserOrgs(ctx context.Context, userIDs []string) (map[string]Org, error) {
	out := make(map[string]Org, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	snapshot, err := r.ListRankingSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	for _, userID := range userIDs {
		if org, ok := snapshot.Memberships[userID]; ok {
			out[userID] = org
		}
	}
	return out, nil
}

// ListClassMembers returns the member user ids of one class.
func (r *Reader) ListClassMembers(ctx context.Context, classID, classType string) ([]string, error) {
	if classType != domain.ClassTypeElective {
		classType = domain.ClassTypeAdmin
	}
	return r.members.ListByClass(ctx, classID, classType)
}

// GetClassBrief returns one class, or NotFound.
func (r *Reader) GetClassBrief(ctx context.Context, classID string) (ClassBrief, error) {
	class, err := r.classes.Get(ctx, classID)
	if err != nil {
		return ClassBrief{}, err
	}
	return toBrief(class), nil
}

// ListRankingSnapshot loads every class and membership once (ranking needs
// class/team names per user without N+1 queries).
func (r *Reader) ListRankingSnapshot(ctx context.Context) (RankingOrgSnapshot, error) {
	classes, err := r.classes.List(ctx, ClassListFilter{})
	if err != nil {
		return RankingOrgSnapshot{}, err
	}
	memberships, err := r.members.ListAll(ctx)
	if err != nil {
		return RankingOrgSnapshot{}, err
	}
	snapshot := RankingOrgSnapshot{
		Classes:     make(map[string]ClassBrief, len(classes)),
		Memberships: make(map[string]Org, len(memberships)),
	}
	for _, class := range classes {
		snapshot.Classes[class.ID] = toBrief(class)
	}
	for _, membership := range memberships {
		org := Org{UserID: membership.UserID}
		if brief, ok := snapshot.Classes[membership.AdminClassID]; ok {
			brief := brief
			org.AdminClass = &brief
		}
		if brief, ok := snapshot.Classes[membership.ElectiveClassID]; ok {
			brief := brief
			org.ElectiveClass = &brief
		}
		snapshot.Memberships[membership.UserID] = org
	}
	return snapshot, nil
}

// classBrief loads a class by id, returning nil for the empty column.
func (r *Reader) classBrief(ctx context.Context, classID string) (*ClassBrief, error) {
	if classID == "" {
		return nil, nil
	}
	class, err := r.classes.Get(ctx, classID)
	if err != nil {
		return nil, err
	}
	brief := toBrief(class)
	return &brief, nil
}

func toBrief(class domain.Class) ClassBrief {
	return ClassBrief{
		ID: class.ID, Type: class.Type, Name: class.Name,
		College: class.College, Major: class.Major, Status: class.Status,
	}
}

// ReportOrganization is ORG's read-only projection for the admin period report.
type ReportOrganization struct {
	ClassesActive, ClassesCreated                  int64
	MembersWithoutClass                            int64
	RosterStudents, RosterClaimed, RosterUnclaimed int64
	RosterImports, RosterImportFailures            int64
}

type ReportStore interface {
	OrganizationCounts(ctx context.Context, from, to time.Time) (ReportOrganization, error)
	StudentIDs(ctx context.Context) ([]string, error)
}

// ReportService owns ORG's report projection and the batched IAM claim lookup.
type ReportService struct {
	store ReportStore
	iam   IAMReader
}

func NewReportService(store ReportStore, iam IAMReader) *ReportService {
	return &ReportService{store: store, iam: iam}
}

func (s *ReportService) ReportOrganization(ctx context.Context, from, to time.Time) (ReportOrganization, error) {
	out, err := s.store.OrganizationCounts(ctx, from, to)
	if err != nil {
		return ReportOrganization{}, err
	}
	ids, err := s.store.StudentIDs(ctx)
	if err != nil {
		return ReportOrganization{}, err
	}
	claimed := 0
	if len(ids) > 0 && s.iam != nil {
		users, err := s.iam.GetUsersByStudentIDs(ctx, ids)
		if err != nil {
			return ReportOrganization{}, err
		}
		claimed = len(users)
	}
	out.RosterClaimed = int64(claimed)
	out.RosterUnclaimed = out.RosterStudents - out.RosterClaimed
	return out, nil
}
