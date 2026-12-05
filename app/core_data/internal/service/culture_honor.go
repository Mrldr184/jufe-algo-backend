package service

// 二期文化板块：荣誉墙（spec §9.1 / §9.2；迁移 0010；决策 R12、R22）。
//
// 口径：
//   - 荣誉墙是结构化记录（culture_honors），增删改仅教师/管理员（助教只读，学生只读）；
//   - 成员只存 user_id 数组，展示名走 contracts.UserBridge.GetUsersByIDs 批量补全；
//   - 证书图与关联文章都校验存在性；链接只接受 http(s)；
//   - category='honor' 的文章只是关联长文载体，普通文章列表不返回。

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"jufe-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// Honors GET /v1/core/culture/honors：荣誉墙列表（所有登录用户只读）。
func (s *CultureService) Honors(ctx context.Context, page, pageSize int64) (*CultureHonorListReply, error) {
	if _, err := requireCultureSession(ctx); err != nil {
		return nil, err
	}
	page, pageSize = normalizeCulturePagination(page, pageSize)
	honors, total, err := s.dal.ListHonors(ctx, page, pageSize)
	if err != nil {
		return nil, cultureMappedError("获取荣誉墙失败", "CultureService.Honors", err)
	}
	items, err := s.buildHonorItems(ctx, honors)
	if err != nil {
		return nil, err
	}
	return &CultureHonorListReply{
		Code:    0,
		Message: "获取荣誉墙成功",
		Data:    CultureHonorListData{Page: page, PageSize: pageSize, Total: total, List: items},
	}, nil
}

// buildHonorItems 批量装配荣誉记录（成员展示名 + 关联文章标题一次批量查询）。
func (s *CultureService) buildHonorItems(ctx context.Context, honors []model.CultureHonor) ([]CultureHonorItem, error) {
	items := make([]CultureHonorItem, 0, len(honors))
	if len(honors) == 0 {
		return items, nil
	}
	memberIDs := make([]int64, 0)
	articleIDs := make([]int64, 0)
	for i := range honors {
		memberIDs = append(memberIDs, honors[i].MemberUserIDs...)
		if honors[i].ArticleID > 0 {
			articleIDs = append(articleIDs, honors[i].ArticleID)
		}
	}
	briefs := s.cultureUserBriefs(ctx, memberIDs)
	articleTitles, err := s.cultureArticleTitles(ctx, articleIDs)
	if err != nil {
		return nil, err
	}
	for i := range honors {
		honor := &honors[i]
		memberIDsCopy := make([]int64, 0, len(honor.MemberUserIDs))
		members := make([]CultureHonorMember, 0, len(honor.MemberUserIDs))
		for _, memberID := range honor.MemberUserIDs {
			memberIDsCopy = append(memberIDsCopy, memberID)
			member := CultureHonorMember{UserID: memberID}
			if brief, ok := briefs[memberID]; ok {
				member.Name = brief.Name
				member.Username = brief.Username
				member.Avatar = brief.Avatar
			}
			members = append(members, member)
		}
		items = append(items, CultureHonorItem{
			ID:                 int64(honor.ID),
			ContestName:        honor.ContestName,
			AwardLevel:         honor.AwardLevel,
			MemberUserIDs:      memberIDsCopy,
			Members:            members,
			AwardDate:          cultureAwardDateString(honor.AwardDate),
			CertificateAssetID: honor.CertificateAssetID,
			CertificateURL:     cultureCoverURL(honor.CertificateAssetID),
			ArticleID:          honor.ArticleID,
			ArticleTitle:       articleTitles[honor.ArticleID],
			Link:               honor.Link,
			CreatedBy:          honor.CreatedBy,
			CreatedAt:          honor.CreatedAt.Unix(),
			UpdatedAt:          honor.UpdatedAt.Unix(),
		})
	}
	return items, nil
}

// cultureArticleTitles 批量取文章标题（关联文章展示用）。
func (s *CultureService) cultureArticleTitles(ctx context.Context, articleIDs []int64) (map[int64]string, error) {
	result := make(map[int64]string)
	ids := dedupePositiveIDs(articleIDs)
	if len(ids) == 0 {
		return result, nil
	}
	var rows []struct {
		ID    int64
		Title string
	}
	err := s.db.WithContext(ctx).Model(&model.CultureArticle{}).
		Select("id", "title").Where("id IN ?", ids).Scan(&rows).Error
	if err != nil {
		return nil, cultureMappedError("获取关联文章失败", "CultureService.cultureArticleTitles", err)
	}
	for _, row := range rows {
		result[row.ID] = row.Title
	}
	return result, nil
}

// CreateHonor POST /v1/core/culture/honors/create：新增荣誉记录（教师/管理员）。
func (s *CultureService) CreateHonor(ctx context.Context, req *CultureHonorRequest) (*CultureHonorMutationReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	if !canManageCultureHonors(sess) {
		return nil, kerrors.Forbidden("权限不足", "仅教师/管理员可管理荣誉墙")
	}
	fields, err := s.normalizeHonorFields(ctx, req)
	if err != nil {
		return nil, err
	}
	honor := &model.CultureHonor{
		ContestName:        fields.ContestName,
		AwardLevel:         fields.AwardLevel,
		MemberUserIDs:      model.Int64Array(fields.MemberUserIDs),
		AwardDate:          fields.AwardDate,
		CertificateAssetID: fields.CertificateAssetID,
		ArticleID:          fields.ArticleID,
		Link:               fields.Link,
		CreatedBy:          sess.UserID,
	}
	if err := s.dal.CreateHonor(ctx, honor); err != nil {
		return nil, cultureMappedError("新增荣誉记录失败", "CultureService.CreateHonor", err)
	}
	return &CultureHonorMutationReply{
		Code:    0,
		Message: "新增成功",
		Data:    CultureHonorMutationData{ID: int64(honor.ID)},
	}, nil
}

// UpdateHonor POST /v1/core/culture/honors/update：修改荣誉记录（教师/管理员）。
func (s *CultureService) UpdateHonor(ctx context.Context, req *CultureHonorRequest) (*CultureHonorMutationReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	if !canManageCultureHonors(sess) {
		return nil, kerrors.Forbidden("权限不足", "仅教师/管理员可管理荣誉墙")
	}
	if req == nil || req.ID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "荣誉记录 ID 不能为空")
	}
	honor, err := s.dal.GetHonor(ctx, req.ID)
	if err != nil {
		return nil, cultureMappedError("修改荣誉记录失败", "CultureService.UpdateHonor.GetHonor", err)
	}
	if honor == nil {
		return nil, kerrors.NotFound("荣誉记录不存在", "荣誉记录不存在或已删除")
	}
	fields, err := s.normalizeHonorFields(ctx, req)
	if err != nil {
		return nil, err
	}
	updates := map[string]any{
		"contest_name":         fields.ContestName,
		"award_level":          fields.AwardLevel,
		"member_user_ids":      model.Int64Array(fields.MemberUserIDs),
		"award_date":           fields.AwardDate,
		"certificate_asset_id": fields.CertificateAssetID,
		"article_id":           fields.ArticleID,
		"link":                 fields.Link,
	}
	if err := s.dal.UpdateHonor(ctx, req.ID, updates); err != nil {
		return nil, cultureMappedError("修改荣誉记录失败", "CultureService.UpdateHonor", err)
	}
	return &CultureHonorMutationReply{
		Code:    0,
		Message: "修改成功",
		Data:    CultureHonorMutationData{ID: req.ID},
	}, nil
}

// DeleteHonor POST /v1/core/culture/honors/delete：删除荣誉记录（教师/管理员）。
func (s *CultureService) DeleteHonor(ctx context.Context, id int64) (*CultureSimpleReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	if !canManageCultureHonors(sess) {
		return nil, kerrors.Forbidden("权限不足", "仅教师/管理员可管理荣誉墙")
	}
	if id <= 0 {
		return nil, kerrors.BadRequest("参数错误", "荣誉记录 ID 不能为空")
	}
	honor, err := s.dal.GetHonor(ctx, id)
	if err != nil {
		return nil, cultureMappedError("删除荣誉记录失败", "CultureService.DeleteHonor.GetHonor", err)
	}
	if honor == nil {
		return nil, kerrors.NotFound("荣誉记录不存在", "荣誉记录不存在或已删除")
	}
	if _, err := s.dal.DeleteHonor(ctx, id); err != nil {
		return nil, cultureMappedError("删除荣誉记录失败", "CultureService.DeleteHonor", err)
	}
	return &CultureSimpleReply{Code: 0, Message: "删除成功"}, nil
}

// cultureHonorFields 是校验后的荣誉记录字段。
type cultureHonorFields struct {
	ContestName        string
	AwardLevel         string
	MemberUserIDs      []int64
	AwardDate          *time.Time
	CertificateAssetID int64
	ArticleID          int64
	Link               string
}

// normalizeHonorFields 校验荣誉记录字段（名称/奖项/成员/时间/证书图/关联文章/链接）。
func (s *CultureService) normalizeHonorFields(ctx context.Context, req *CultureHonorRequest) (*cultureHonorFields, error) {
	if req == nil {
		return nil, kerrors.BadRequest("参数错误", "请求不能为空")
	}
	contestName := strings.TrimSpace(req.ContestName)
	if contestName == "" {
		return nil, kerrors.BadRequest("参数错误", "比赛名称不能为空")
	}
	if utf8.RuneCountInString(contestName) > 200 {
		return nil, kerrors.BadRequest("参数错误", "比赛名称不能超过 200 字")
	}
	awardLevel := strings.TrimSpace(req.AwardLevel)
	if awardLevel == "" {
		return nil, kerrors.BadRequest("参数错误", "奖项等级不能为空")
	}
	if utf8.RuneCountInString(awardLevel) > 32 {
		return nil, kerrors.BadRequest("参数错误", "奖项等级不能超过 32 字")
	}
	memberIDs := dedupePositiveIDs(req.MemberUserIDs)
	if len(memberIDs) > cultureMaxHonorMembers {
		return nil, kerrors.BadRequest("参数错误", "获奖成员不能超过 50 人")
	}
	if len(memberIDs) > 0 && s.userBridge != nil {
		briefs, err := s.userBridge.GetUsersByIDs(ctx, memberIDs)
		if err != nil {
			return nil, cultureMappedError("校验获奖成员失败", "CultureService.normalizeHonorFields.GetUsersByIDs", err)
		}
		for _, memberID := range memberIDs {
			if _, ok := briefs[memberID]; !ok {
				return nil, kerrors.BadRequest("参数错误", "获奖成员不存在")
			}
		}
	}
	awardDate, err := parseCultureAwardDate(req.AwardDate)
	if err != nil {
		return nil, err
	}
	if err := s.validateCultureImageAsset(ctx, req.CertificateAssetID); err != nil {
		return nil, err
	}
	if req.ArticleID > 0 {
		article, articleErr := s.dal.GetArticle(ctx, req.ArticleID)
		if articleErr != nil {
			return nil, cultureMappedError("校验关联文章失败", "CultureService.normalizeHonorFields.GetArticle", articleErr)
		}
		if article == nil {
			return nil, kerrors.BadRequest("参数错误", "关联文章不存在")
		}
	}
	link := strings.TrimSpace(req.Link)
	if link != "" {
		if utf8.RuneCountInString(link) > cultureMaxHonorLinkRunes {
			return nil, kerrors.BadRequest("参数错误", "比赛链接不能超过 1000 字")
		}
		if !strings.HasPrefix(link, "http://") && !strings.HasPrefix(link, "https://") {
			return nil, kerrors.BadRequest("参数错误", "比赛链接必须以 http:// 或 https:// 开头")
		}
	}
	return &cultureHonorFields{
		ContestName:        contestName,
		AwardLevel:         awardLevel,
		MemberUserIDs:      memberIDs,
		AwardDate:          awardDate,
		CertificateAssetID: req.CertificateAssetID,
		ArticleID:          req.ArticleID,
		Link:               link,
	}, nil
}

// parseCultureAwardDate 解析 "YYYY-MM-DD"（空串表示无获奖时间）。
func parseCultureAwardDate(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parsed, err := time.ParseInLocation("2006-01-02", raw, time.Local)
	if err != nil {
		return nil, kerrors.BadRequest("参数错误", "获奖时间格式应为 YYYY-MM-DD")
	}
	return &parsed, nil
}

// cultureAwardDateString 把 DATE 列格式化为 "YYYY-MM-DD"（空值返回空串）。
func cultureAwardDateString(value *time.Time) string {
	if value == nil || value.IsZero() {
		return ""
	}
	return value.Format("2006-01-02")
}
