package app

import (
	"context"

	"github.com/google/uuid"

	"jufe-algo/internal/content/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// CreateBulletinInput is the publish payload (author comes from the session).
type CreateBulletinInput struct {
	Title     string
	ContentMD string
	IsPinned  bool
}

// BulletinPatch carries "present means update" fields (openapi PATCH semantics).
type BulletinPatch struct {
	Title     *string
	ContentMD *string
	IsPinned  *bool
}

// empty reports an all-absent patch, which the contract rejects with 400.
func (p BulletinPatch) empty() bool {
	return p.Title == nil && p.ContentMD == nil && p.IsPinned == nil
}

// BulletinPage is one keyset page; Next is nil on the last page.
type BulletinPage struct {
	Items []domain.Bulletin
	Next  *BulletinCursor
}

// CreateBulletin publishes an announcement (staff only, 《文化与公告》 #1).
func (s *Service) CreateBulletin(ctx context.Context, actor authz.Principal, in CreateBulletinInput) (domain.Bulletin, error) {
	callerID, err := actor.UserUUID()
	if err != nil {
		return domain.Bulletin{}, err
	}
	if err := s.authorize(actor, authz.BulletinWrite); err != nil {
		return domain.Bulletin{}, err
	}
	title, err := domain.ValidateBulletinTitle(in.Title)
	if err != nil {
		return domain.Bulletin{}, err
	}
	content, err := domain.ValidateBulletinContent(in.ContentMD)
	if err != nil {
		return domain.Bulletin{}, err
	}
	id, err := s.ids.New()
	if err != nil {
		return domain.Bulletin{}, err
	}
	bulletin, err := s.bulletins.Create(ctx, domain.Bulletin{
		ID: id, Title: title, ContentMD: content, IsPinned: in.IsPinned,
		AuthorID: callerID, AuthorName: actor.Name,
	})
	if err != nil {
		return domain.Bulletin{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, "content.bulletin.create", "bulletin", bulletin.ID.String(),
		titleDetail(bulletin.Title))
	return bulletin, nil
}

// UpdateBulletin applies the present fields of the patch (staff only).
func (s *Service) UpdateBulletin(ctx context.Context, actor authz.Principal, id uuid.UUID, patch BulletinPatch) (domain.Bulletin, error) {
	if _, err := actor.UserUUID(); err != nil {
		return domain.Bulletin{}, err
	}
	if err := s.authorize(actor, authz.BulletinWrite); err != nil {
		return domain.Bulletin{}, err
	}
	if patch.empty() {
		return domain.Bulletin{}, problem.ErrInvalid("至少提供一个可更新字段。")
	}
	current, err := s.bulletins.Get(ctx, id)
	if err != nil {
		return domain.Bulletin{}, err
	}
	if patch.Title != nil {
		if current.Title, err = domain.ValidateBulletinTitle(*patch.Title); err != nil {
			return domain.Bulletin{}, err
		}
	}
	if patch.ContentMD != nil {
		if current.ContentMD, err = domain.ValidateBulletinContent(*patch.ContentMD); err != nil {
			return domain.Bulletin{}, err
		}
	}
	if patch.IsPinned != nil {
		current.IsPinned = *patch.IsPinned
	}
	updated, err := s.bulletins.Update(ctx, current)
	if err != nil {
		return domain.Bulletin{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, "content.bulletin.update", "bulletin", updated.ID.String(),
		titleDetail(updated.Title))
	return updated, nil
}

// DeleteBulletin physically removes an announcement; a repeat delete is 404.
func (s *Service) DeleteBulletin(ctx context.Context, actor authz.Principal, id uuid.UUID) error {
	if _, err := actor.UserUUID(); err != nil {
		return err
	}
	if err := s.authorize(actor, authz.BulletinWrite); err != nil {
		return err
	}
	current, err := s.bulletins.Get(ctx, id)
	if err != nil {
		return err
	}
	removed, err := s.bulletins.Delete(ctx, id)
	if err != nil {
		return err
	}
	if !removed {
		return domain.NotFound("公告不存在。")
	}
	writeAudit(ctx, s.logger, s.audit, actor, "content.bulletin.delete", "bulletin", id.String(),
		titleDetail(current.Title))
	return nil
}

// GetBulletin returns one announcement including its Markdown source.
func (s *Service) GetBulletin(ctx context.Context, id uuid.UUID) (domain.Bulletin, error) {
	return s.bulletins.Get(ctx, id)
}

// ListBulletins returns pinned-first pages (is_pinned DESC, created_at DESC, id DESC).
func (s *Service) ListBulletins(ctx context.Context, before *BulletinCursor, limit int) (BulletinPage, error) {
	rows, err := s.bulletins.List(ctx, before, limit+1)
	if err != nil {
		return BulletinPage{}, err
	}
	page := BulletinPage{Items: rows}
	if len(rows) > limit {
		page.Items = rows[:limit]
		last := page.Items[len(page.Items)-1]
		page.Next = &BulletinCursor{IsPinned: last.IsPinned, CreatedAt: last.CreatedAt, ID: last.ID}
	}
	return page, nil
}
