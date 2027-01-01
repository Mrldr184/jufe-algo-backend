package app

import (
	"context"
	"log/slog"

	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"

	"jufe-algo/internal/platform/tx"

	"jufe-algo/internal/platform/authz"
)

// ClassService is the class-governance use case (W2-09 / 《班级与名单》).
type ClassService struct {
	classes   ClassRepo
	placement *PlacementService
	tx        tx.Runner
	clock     clock.Clock
	audit     audit.Writer
	logger    *slog.Logger
}

// NewClassService wires the class use case.
func NewClassService(classes ClassRepo, placement *PlacementService, tx tx.Runner, clk clock.Clock,
	writer audit.Writer, logger *slog.Logger) *ClassService {
	return &ClassService{classes: classes, placement: placement, tx: tx, clock: clk, audit: writer, logger: logger}
}

// CreateClassInput is the create payload.
type CreateClassInput struct {
	Type    string
	Name    string
	College string
	Major   string
}

// Create inserts a class, reviving an ARCHIVED same-name class instead of
// failing on the uniqueness rule (《班级与名单》 #1).
func (s *ClassService) Create(ctx context.Context, actor authz.Principal, in CreateClassInput) (domain.Class, error) {
	classType, err := domain.ValidateClassType(in.Type)
	if err != nil {
		return domain.Class{}, err
	}
	name, err := domain.ValidateClassName(in.Name)
	if err != nil {
		return domain.Class{}, err
	}
	college, major, err := domain.ValidateCollegeMajor(in.College, in.Major)
	if err != nil {
		return domain.Class{}, err
	}
	var out domain.Class
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		existing, found, err := s.classes.GetByTypeAndName(ctx, classType, name)
		if err != nil {
			return err
		}
		if found && existing.IsActive() {
			return domain.AlreadyExists("同类型下已存在同名班级 %q", name)
		}
		if found {
			return s.restore(ctx, existing, name, college, major, &out)
		}
		id, err := newID()
		if err != nil {
			return err
		}
		out, err = s.classes.Create(ctx, domain.Class{
			ID: id, Type: classType, Name: name, College: college, Major: major,
		})
		return err
	})
	if err != nil {
		return domain.Class{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, "admin.class.create", "class", out.ID,
		map[string]string{"type": out.Type, "name": out.Name})
	return out, nil
}

// restore revives an archived class and refreshes college/major.
func (s *ClassService) restore(ctx context.Context, existing domain.Class, name, college, major string, out *domain.Class) error {
	if _, err := s.classes.Update(ctx, existing.ID, name, college, major); err != nil {
		return err
	}
	if _, err := s.classes.SetStatus(ctx, existing.ID, domain.ClassStatusActive); err != nil {
		return err
	}
	// SetStatus does not aggregate students; re-read so the restored class reports
	// its real member_count (normally 0 by the archive guard, but legacy rows may
	// carry roster students).
	restored, err := s.classes.Get(ctx, existing.ID)
	if err != nil {
		return err
	}
	*out = restored
	return nil
}

// UpdateClassInput is the update payload (type is immutable).
type UpdateClassInput struct {
	ID      string
	Name    string
	College string
	Major   string
}

// Update renames/re-colleges a class.
func (s *ClassService) Update(ctx context.Context, actor authz.Principal, in UpdateClassInput) (domain.Class, error) {
	name, err := domain.ValidateClassName(in.Name)
	if err != nil {
		return domain.Class{}, err
	}
	college, major, err := domain.ValidateCollegeMajor(in.College, in.Major)
	if err != nil {
		return domain.Class{}, err
	}
	var out domain.Class
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		current, err := s.classes.Get(ctx, in.ID)
		if err != nil {
			return err
		}
		conflict, found, err := s.classes.GetByTypeAndName(ctx, current.Type, name)
		if err != nil {
			return err
		}
		if found && conflict.ID != current.ID && conflict.IsActive() {
			return domain.AlreadyExists("同类型下已存在同名班级 %q", name)
		}
		out, err = s.classes.Update(ctx, current.ID, name, college, major)
		if err != nil {
			return err
		}
		// UpdateClass does not aggregate students; the read above carries the same
		// count (a rename cannot change it) and the response must not fall back to 0.
		out.MemberCount = current.MemberCount
		return nil
	})
	if err != nil {
		return domain.Class{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, "admin.class.update", "class", out.ID,
		map[string]string{"name": out.Name})
	return out, nil
}

// Archive soft-deletes a class; roster students or claimed members block it (409).
func (s *ClassService) Archive(ctx context.Context, actor authz.Principal, classID string) (domain.Class, error) {
	var out domain.Class
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		current, err := s.classes.Get(ctx, classID)
		if err != nil {
			return err
		}
		refs, err := s.placement.ClassRefs(ctx, current.Type, current.ID)
		if err != nil {
			return err
		}
		if err := domain.CheckArchiveRefs(refs); err != nil {
			return err
		}
		out, err = s.classes.SetStatus(ctx, current.ID, domain.ClassStatusArchived)
		return err
	})
	if err != nil {
		return domain.Class{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, "admin.class.delete", "class", out.ID, nil)
	return out, nil
}

// MergeInput is the merge payload.
type MergeInput struct {
	SourceID string
	TargetID string
}

// Merge moves roster students and memberships, then archives the source class
// (《班级与名单》 #3). The source must end with zero references.
func (s *ClassService) Merge(ctx context.Context, actor authz.Principal, in MergeInput) (int64, error) {
	var moved int64
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		source, err := s.classes.Get(ctx, in.SourceID)
		if err != nil {
			return err
		}
		target, err := s.classes.Get(ctx, in.TargetID)
		if err != nil {
			return err
		}
		if err := domain.CheckMerge(source, target); err != nil {
			return err
		}
		counts, err := s.placement.MoveClass(ctx, source.Type, source.ID, target.ID)
		if err != nil {
			return err
		}
		moved = counts.Members
		_, err = s.classes.SetStatus(ctx, source.ID, domain.ClassStatusArchived)
		return err
	})
	if err != nil {
		return 0, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, "admin.class.merge", "class", in.SourceID,
		map[string]any{"targetId": in.TargetID, "moved": moved})
	return moved, nil
}

// Get returns one class.
func (s *ClassService) Get(ctx context.Context, classID string) (domain.Class, error) {
	return s.classes.Get(ctx, classID)
}

// ClassCursor is the keyset position of the last returned class row
// (ordered by name ASC, id ASC).
type ClassCursor struct {
	Name string
	ID   string
}

// ClassListFilter is the repository-side keyset query for the class list.
// Limit is the requested row count including the lookahead row.
type ClassListFilter struct {
	Type   string
	Status string
	After  *ClassCursor
	Limit  int
}

// ClassPage is one keyset page; HasMore is derived from the limit+1 fetch.
type ClassPage struct {
	Items   []domain.Class
	HasMore bool
}

// ListQuery filters the class list.
type ListQuery struct {
	Type   string
	Status string
	After  *ClassCursor
	Limit  int
}

// List returns one keyset page of classes (name ASC, id ASC) for the admin
// page and the public class catalog.
//
// An absent status means ACTIVE (contract: 缺省只返回 ACTIVE); an explicit
// ARCHIVED is honoured. R30-7: archived classes must not leak into the default
// admin list just because the query string was omitted.
func (s *ClassService) List(ctx context.Context, q ListQuery) (ClassPage, error) {
	classType := ""
	if q.Type != "" {
		normalized, err := domain.ValidateClassType(q.Type)
		if err != nil {
			return ClassPage{}, err
		}
		classType = normalized
	}
	status := domain.ClassStatusActive
	if q.Status != "" {
		switch q.Status {
		case domain.ClassStatusActive, domain.ClassStatusArchived:
			status = q.Status
		default:
			return ClassPage{}, domain.InvalidArgument("状态必须是 ACTIVE 或 ARCHIVED，收到 %q", q.Status)
		}
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		return ClassPage{}, domain.InvalidArgument("limit 必须在 1..100 之间")
	}
	rows, err := s.classes.List(ctx, ClassListFilter{
		Type: classType, Status: status, After: q.After, Limit: limit + 1,
	})
	if err != nil {
		return ClassPage{}, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	return ClassPage{Items: rows, HasMore: hasMore}, nil
}
