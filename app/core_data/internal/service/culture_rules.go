package service

// 二期文化板块纯规则（spec §9.2 / §9.3 / §12.2.1；决策 R11、R12、R18）。
//
// 本文件只放可单测的纯函数：权限矩阵、审核状态机、置顶上限、字段校验、图片嗅探与存储路径规则。
// 需要读写 DB 的编排在 culture.go。

import (
	"crypto/rand"
	"fmt"
	nethttp "net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

const (
	// cultureMaxPinned 置顶上限（spec §9.2：最多 3 篇，DB 不强制、service 校验）。
	cultureMaxPinned = 3
	// cultureMaxPageSize 分页上限（与 ranking/task 一致）。
	cultureMaxPageSize = 50
	// cultureMaxContentBytes 正文 Markdown 最大字节数（保护 DB；正常文章远小于此值）。
	cultureMaxContentBytes = 200 * 1024
	// cultureMaxSummaryRunes 摘要最大字符数（DB VARCHAR(500)）。
	cultureMaxSummaryRunes = 500
	// cultureMaxTitleRunes 标题最大字符数（DB VARCHAR(200)）。
	cultureMaxTitleRunes = 200
	// cultureMaxTags 单篇文章标签数上限。
	cultureMaxTags = 20
	// cultureMaxTagRunes 单个标签字符数上限。
	cultureMaxTagRunes = 30
	// cultureMaxRejectReasonRunes 驳回理由字符数上限。
	cultureMaxRejectReasonRunes = 500
	// cultureMaxHonorMembers 单条荣誉记录成员数上限。
	cultureMaxHonorMembers = 50
	// cultureMaxHonorLinkRunes 荣誉记录外链长度上限。
	cultureMaxHonorLinkRunes = 1000
	// cultureMaxUploadBytes 单张图片上限 2MB（前端压缩到 ≤500KB 再上传，R12/R18）。
	cultureMaxUploadBytes = 2 * 1024 * 1024
	// cultureDefaultUploadDir UPLOAD_DIR 未配置时的默认目录。
	cultureDefaultUploadDir = "./data/uploads"
)

// cultureAllowedImageMimes 允许上传的图片类型 → 落盘扩展名（扩展名由服务端决定，不信任用户文件名）。
var cultureAllowedImageMimes = map[string]string{
	"image/jpeg": ".jpg",
	"image/png":  ".png",
	"image/webp": ".webp",
}

// cultureStoredNamePattern 是 DB 内 stored_name 的必须形态：
// yyyy/mm/<8-4-4-4-12 小写 uuid>.<jpg|png|webp>。出图前用它做路径穿越兜底（不信任 DB 内容）。
var cultureStoredNamePattern = regexp.MustCompile("^[0-9]{4}/[0-9]{2}/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\\.(jpg|png|webp)$")

// ---------------------------------------------------------------- 权限矩阵（§9.2 / §3.2）

// canReviewCulture 是否可审核学生投稿：助教、管理员、教师（2026-12-05 补录），学生禁止。
func canReviewCulture(sess *auth.Session) bool {
	return sess != nil && sess.CanReviewCulture()
}

// canPublishCultureDirectly 是否可直接发布（学生投稿一律 pending）。
func canPublishCultureDirectly(sess *auth.Session) bool {
	return sess != nil && sess.CanPublishCulture()
}

// canManageCultureHonors 是否可增删改荣誉墙：教师/管理员（§9.2；助教只读）。
func canManageCultureHonors(sess *auth.Session) bool {
	return sess != nil && (sess.IsTeacher() || sess.IsAdmin())
}

// canPinCulture 是否可置顶文章：教师/管理员（§9.2；助教 ❌）。
func canPinCulture(sess *auth.Session) bool {
	return sess != nil && (sess.IsTeacher() || sess.IsAdmin())
}

// canEditCultureArticle 是否可编辑文章：作者本人，或教师/管理员（可改删所有）。
// 助教只能改自己的（作者命中），不能改别人的。
func canEditCultureArticle(sess *auth.Session, article *model.CultureArticle) bool {
	if sess == nil || article == nil {
		return false
	}
	if sess.UserID == article.AuthorID {
		return true
	}
	return sess.IsTeacher() || sess.IsAdmin()
}

// canDeleteCultureArticle 是否可删除文章：口径同编辑（作者本人或教师/管理员）。
func canDeleteCultureArticle(sess *auth.Session, article *model.CultureArticle) bool {
	return canEditCultureArticle(sess, article)
}

// ---------------------------------------------------------------- 审核状态机

// cultureReviewTargetStatus 计算审核通过/驳回后的目标状态。
// pending 之外的任何状态都不允许再次审核（409）；驳回必须填理由（400）。
func cultureReviewTargetStatus(current string, approve bool, reason string) (string, error) {
	if current != model.CultureStatusPending {
		return "", kerrors.Conflict("状态冲突", "该文章当前状态不可审核")
	}
	if approve {
		return model.CultureStatusPublished, nil
	}
	if strings.TrimSpace(reason) == "" {
		return "", kerrors.BadRequest("参数错误", "驳回必须填写理由")
	}
	if utf8.RuneCountInString(strings.TrimSpace(reason)) > cultureMaxRejectReasonRunes {
		return "", kerrors.BadRequest("参数错误", fmt.Sprintf("驳回理由不能超过 %d 字", cultureMaxRejectReasonRunes))
	}
	return model.CultureStatusRejected, nil
}

// cultureSubmitStatus 计算作者提交/编辑后的状态：
// 学生投稿一律 pending；教师/助教/管理员直接 published。
func cultureSubmitStatus(sess *auth.Session) string {
	if canPublishCultureDirectly(sess) {
		return model.CultureStatusPublished
	}
	return model.CultureStatusPending
}

// cultureEditResubmitStatus 计算作者编辑后的状态：
// 学生的已发布/已驳回文章修改后重新进入 pending 复核（防止先审后改绕过审核）；
// 学生 pending 保持不变；教师/助教/管理员编辑保持原状态。
func cultureEditResubmitStatus(sess *auth.Session, current string) string {
	if canPublishCultureDirectly(sess) {
		return current
	}
	switch current {
	case model.CultureStatusPublished, model.CultureStatusRejected:
		return model.CultureStatusPending
	default:
		return current
	}
}

// ---------------------------------------------------------------- 置顶上限

// culturePinLimitError 校验置顶上限：当前已发布置顶数 ≥3 时拒绝再置顶（409）。
func culturePinLimitError(pinnedCount int64) error {
	if pinnedCount >= cultureMaxPinned {
		return kerrors.Conflict("置顶已满", fmt.Sprintf("置顶最多 %d 篇，请先取消其他文章置顶", cultureMaxPinned))
	}
	return nil
}

// ---------------------------------------------------------------- 字段校验

// normalizeCultureTitle 去首尾空白并按字符数校验标题。
func normalizeCultureTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", kerrors.BadRequest("参数错误", "标题不能为空")
	}
	if utf8.RuneCountInString(title) > cultureMaxTitleRunes {
		return "", kerrors.BadRequest("参数错误", fmt.Sprintf("标题不能超过 %d 字", cultureMaxTitleRunes))
	}
	return title, nil
}

// normalizeCultureSummary 去首尾空白并按字符数校验摘要（可空）。
func normalizeCultureSummary(summary string) (string, error) {
	summary = strings.TrimSpace(summary)
	if utf8.RuneCountInString(summary) > cultureMaxSummaryRunes {
		return "", kerrors.BadRequest("参数错误", fmt.Sprintf("摘要不能超过 %d 字", cultureMaxSummaryRunes))
	}
	return summary, nil
}

// normalizeCultureContent 校验 Markdown 正文长度（只存源、不渲染）。
func normalizeCultureContent(content string) (string, error) {
	if len(content) > cultureMaxContentBytes {
		return "", kerrors.BadRequest("参数错误", "正文过长，请控制在 200KB 以内")
	}
	return content, nil
}

// normalizeCultureCategory 校验 5 栏目。
func normalizeCultureCategory(category string) (string, error) {
	category = strings.TrimSpace(category)
	if !model.IsCultureCategory(category) {
		return "", kerrors.BadRequest("参数错误", "栏目非法")
	}
	return category, nil
}

// normalizeCultureTags 清空空白、去重并限制标签数与长度；返回非 nil 切片（JSON 不返回 null）。
func normalizeCultureTags(tags []string) ([]string, error) {
	result := make([]string, 0, len(tags))
	seen := make(map[string]struct{}, len(tags))
	for _, raw := range tags {
		tag := strings.TrimSpace(raw)
		if tag == "" {
			continue
		}
		if utf8.RuneCountInString(tag) > cultureMaxTagRunes {
			return nil, kerrors.BadRequest("参数错误", fmt.Sprintf("单个标签不能超过 %d 字", cultureMaxTagRunes))
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		result = append(result, tag)
	}
	if len(result) > cultureMaxTags {
		return nil, kerrors.BadRequest("参数错误", fmt.Sprintf("标签最多 %d 个", cultureMaxTags))
	}
	return result, nil
}

// normalizeCultureRejectReason 汇总审核驳回理由（先经状态机校验，这里只做 trim）。
func normalizeCultureRejectReason(reason string) string {
	return strings.TrimSpace(reason)
}

// normalizeCulturePagination 归一化分页参数（page ≥1，1 ≤ pageSize ≤ 50）。
func normalizeCulturePagination(page, pageSize int64) (int64, int64) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 10
	}
	if pageSize > cultureMaxPageSize {
		pageSize = cultureMaxPageSize
	}
	return page, pageSize
}

// ---------------------------------------------------------------- 图片上传规则

// cultureUploadTooLarge 上传大小校验：超过 2MB 返回 413。
func cultureUploadTooLarge(size int) error {
	if size > cultureMaxUploadBytes {
		return kerrors.New(nethttp.StatusRequestEntityTooLarge, "图片过大", "图片不能超过 2MB")
	}
	return nil
}

// sniffCultureImageMime 二次嗅探图片真实类型，只接受 image/jpeg、image/png、image/webp。
// 注意 Go 标准库对 WebP 的嗅探在部分版本不稳定，这里额外按 RIFF....WEBP 魔数兜底。
func sniffCultureImageMime(content []byte) (string, bool) {
	if len(content) == 0 {
		return "", false
	}
	if len(content) >= 12 && string(content[0:4]) == "RIFF" && string(content[8:12]) == "WEBP" {
		return "image/webp", true
	}
	detected := nethttp.DetectContentType(content)
	if _, ok := cultureAllowedImageMimes[detected]; ok {
		return detected, true
	}
	return "", false
}

// cultureImageExtension 按嗅探出的 mime 返回落盘扩展名。
func cultureImageExtension(mime string) (string, bool) {
	ext, ok := cultureAllowedImageMimes[mime]
	return ext, ok
}

// newCultureStoredName 生成 yyyy/mm/<32 位 hex>.<ext> 相对路径；随机名不来自用户输入。
func newCultureStoredName(now time.Time, randomHex, ext string) string {
	return fmt.Sprintf("%04d/%02d/%s%s", now.Year(), int(now.Month()), randomHex, ext)
}

// newCultureRandomHex 生成 RFC 4122 v4 形态的小写 UUID（8-4-4-4-12，不引入新依赖）。
func newCultureRandomHex() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	buf[6] = (buf[6] & 0x0f) | 0x40 // version 4
	buf[8] = (buf[8] & 0x3f) | 0x80 // variant RFC 4122
	return fmt.Sprintf("%x-%x-%x-%x-%x", buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16]), nil
}

// validCultureStoredName 校验 stored_name 形态（防路径穿越）。
func validCultureStoredName(storedName string) bool {
	return cultureStoredNamePattern.MatchString(storedName)
}

// cultureAssetFileURL 返回前端可直接使用的出图地址（经 Nginx /api/ 反代到 /v1/）。
func cultureAssetFileURL(assetID int64) string {
	return fmt.Sprintf("/api/core/culture/asset?id=%d", assetID)
}

// sanitizeCultureOriginalName 清洗上传原始文件名：只取 basename、去控制字符、按字符截断到 255。
func sanitizeCultureOriginalName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if utf8.RuneCountInString(name) > 255 {
		runes := []rune(name)
		name = string(runes[:255])
	}
	return name
}
