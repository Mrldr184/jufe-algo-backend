package app

import (
	"context"
	"errors"
	"time"

	"jufe-algo/internal/culture/internal/domain"
	"jufe-algo/internal/platform/authz"
)

// CreateHonorInput is one POST /api/culture/honors body.
type CreateHonorInput struct {
	ContestName        string
	AwardLevel         string
	MemberUserIDs      []string
	AwardedOn          *time.Time
	CertificateAssetID *string
	ArticleID          *string
	Link               *string
}

// UpdateHonorInput is one PATCH /api/culture/honors/{id} body (nil = unchanged).
type UpdateHonorInput struct {
	ContestName        *string
	AwardLevel         *string
	MemberUserIDs      *[]string
	AwardedOn          *time.Time
	CertificateAssetID *string
	ArticleID          *string
	Link               *string
}

// HasAny reports whether the PATCH carries at least one field.
func (in UpdateHonorInput) HasAny() bool {
	return in.ContestName != nil || in.AwardLevel != nil || in.MemberUserIDs != nil ||
		in.AwardedOn != nil || in.CertificateAssetID != nil || in.ArticleID != nil || in.Link != nil
}

// CreateHonor implements POST /api/culture/honors (honor_write only).
func (s *Service) CreateHonor(ctx context.Context, actor authz.Principal, input CreateHonorInput) (HonorView, error) {
	if !s.can(actor, authz.CultureHonorWrite) {
		return HonorView{}, AsProblem(domain.Forbidden("只有教师或管理员可以维护荣誉墙。"))
	}
	honor, err := normalizeNewHonor(input, actor)
	if err != nil {
		return HonorView{}, AsProblem(err)
	}
	if err := s.validateHonorRefs(ctx, honor.CertificateAssetID, honor.ArticleID); err != nil {
		return HonorView{}, AsProblem(err)
	}
	id, err := s.ids.New()
	if err != nil {
		return HonorView{}, err
	}
	honor.ID = id.String()
	created, err := s.honors.Create(ctx, honor)
	if err != nil {
		return HonorView{}, err
	}
	s.writeAudits(ctx, actor, []pendingAudit{{
		Action: "culture.honor.create", TargetType: "culture_honor", TargetID: created.ID,
		Detail: map[string]any{"member_count": len(created.MemberUserIDs)},
	}})
	return s.honorView(ctx, created)
}

// UpdateHonor implements PATCH /api/culture/honors/{id}; member_user_ids is a
// full replacement and an empty array clears the member set.
func (s *Service) UpdateHonor(ctx context.Context, actor authz.Principal, honorID string, input UpdateHonorInput) (HonorView, error) {
	if !s.can(actor, authz.CultureHonorWrite) {
		return HonorView{}, AsProblem(domain.Forbidden("只有教师或管理员可以维护荣誉墙。"))
	}
	if !input.HasAny() {
		return HonorView{}, AsProblem(domain.InvalidArgument("请求体不能为空。"))
	}
	current, err := s.honors.Get(ctx, honorID)
	if err != nil {
		return HonorView{}, AsProblem(err)
	}
	merged, err := mergeHonor(current, input)
	if err != nil {
		return HonorView{}, AsProblem(err)
	}
	if err := s.validateHonorRefs(ctx, input.CertificateAssetID, input.ArticleID); err != nil {
		return HonorView{}, AsProblem(err)
	}
	updated, err := s.honors.Update(ctx, merged)
	if err != nil {
		return HonorView{}, err
	}
	s.writeAudits(ctx, actor, []pendingAudit{{
		Action: "culture.honor.update", TargetType: "culture_honor", TargetID: honorID,
	}})
	return s.honorView(ctx, updated)
}

// DeleteHonor implements DELETE /api/culture/honors/{id} (physical delete).
func (s *Service) DeleteHonor(ctx context.Context, actor authz.Principal, honorID string) error {
	if !s.can(actor, authz.CultureHonorWrite) {
		return AsProblem(domain.Forbidden("只有教师或管理员可以维护荣誉墙。"))
	}
	rows, err := s.honors.Delete(ctx, honorID)
	if err != nil {
		return AsProblem(err)
	}
	if rows == 0 {
		return AsProblem(domain.NotFound("荣誉条目不存在。"))
	}
	s.writeAudits(ctx, actor, []pendingAudit{{
		Action: "culture.honor.delete", TargetType: "culture_honor", TargetID: honorID,
	}})
	return nil
}

// normalizeNewHonor validates and normalizes a create body.
func normalizeNewHonor(input CreateHonorInput, actor authz.Principal) (domain.Honor, error) {
	contest, err := domain.ValidateContestName(input.ContestName)
	if err != nil {
		return domain.Honor{}, err
	}
	level, err := domain.ValidateAwardLevel(input.AwardLevel)
	if err != nil {
		return domain.Honor{}, err
	}
	members, err := domain.ValidateMemberIDs(input.MemberUserIDs)
	if err != nil {
		return domain.Honor{}, err
	}
	link, err := domain.ValidateLink(input.Link)
	if err != nil {
		return domain.Honor{}, err
	}
	return domain.Honor{
		ContestName: contest, AwardLevel: level, MemberUserIDs: members,
		AwardedOn: input.AwardedOn, CertificateAssetID: input.CertificateAssetID,
		ArticleID: input.ArticleID, Link: link, CreatedBy: actor.UserID,
	}, nil
}

// mergeHonor overlays the provided patch fields and re-validates the result.
func mergeHonor(current domain.Honor, input UpdateHonorInput) (domain.Honor, error) {
	merged := current
	if input.ContestName != nil {
		merged.ContestName = *input.ContestName
	}
	if input.AwardLevel != nil {
		merged.AwardLevel = *input.AwardLevel
	}
	if input.MemberUserIDs != nil {
		merged.MemberUserIDs = *input.MemberUserIDs
	}
	if input.AwardedOn != nil {
		merged.AwardedOn = input.AwardedOn
	}
	if input.CertificateAssetID != nil {
		merged.CertificateAssetID = input.CertificateAssetID
	}
	if input.ArticleID != nil {
		merged.ArticleID = input.ArticleID
	}
	if input.Link != nil {
		merged.Link = input.Link
	}
	contest, err := domain.ValidateContestName(merged.ContestName)
	if err != nil {
		return domain.Honor{}, err
	}
	level, err := domain.ValidateAwardLevel(merged.AwardLevel)
	if err != nil {
		return domain.Honor{}, err
	}
	members, err := domain.ValidateMemberIDs(merged.MemberUserIDs)
	if err != nil {
		return domain.Honor{}, err
	}
	link, err := domain.ValidateLink(merged.Link)
	if err != nil {
		return domain.Honor{}, err
	}
	merged.ContestName, merged.AwardLevel, merged.MemberUserIDs, merged.Link = contest, level, members, link
	return merged, nil
}

// validateHonorRefs resolves the logical references (no FK, 《数据长什么样》). A missing
// image, a missing article, a non-HONOR article or an archived article is 422.
func (s *Service) validateHonorRefs(ctx context.Context, certificateAssetID, articleID *string) error {
	certificateOK, articleOK := true, true
	if certificateAssetID != nil {
		if _, err := s.assets.Get(ctx, *certificateAssetID); err != nil {
			if !errors.Is(err, domain.ErrNotFound) {
				return err
			}
			certificateOK = false
		}
	}
	if articleID != nil {
		article, err := s.articles.Get(ctx, *articleID)
		switch {
		case errors.Is(err, domain.ErrNotFound):
			articleOK = false
		case err != nil:
			return err
		case article.Category != domain.CategoryHonor || article.Status == domain.StatusArchived:
			articleOK = false
		}
	}
	return domain.CheckHonorReferences(certificateOK, articleOK)
}
