package service

// 二期文化板块规则层单测（无 DB 依赖）：权限矩阵、审核状态机、置顶上限、字段校验、
// 图片大小/类型嗅探、存储路径与原始文件名清洗。
// 表驱动覆盖 spec §9.2/§9.3 与决策 R12/R18 的硬口径。

import (
	"context"
	"strings"
	"testing"
	"time"

	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

func testCultureSession(role int, userID int64) *auth.Session {
	return &auth.Session{UserID: userID, RoleID: role}
}

func testCultureArticle(authorID int64, status string) *model.CultureArticle {
	return &model.CultureArticle{
		ID:       1,
		Category: model.CultureCategoryNews,
		Title:    "旧标题",
		Status:   status,
		Pinned:   status == model.CultureStatusPublished,
		AuthorID: authorID,
	}
}

// TestCulturePermissionMatrix 覆盖 spec §3.2 / §9.2 的文化权限矩阵（学生/助教/管理员/教师 × 能力）。
func TestCulturePermissionMatrix(t *testing.T) {
	tests := []struct {
		name  string
		role  int
		check func(t *testing.T, sess *auth.Session)
	}{
		{
			name: "学生：不能审核/不能直接发布/不能管荣誉/不能置顶",
			role: 0,
			check: func(t *testing.T, sess *auth.Session) {
				t.Helper()
				if canReviewCulture(sess) {
					t.Error("学生不应能审核文化投稿")
				}
				if canPublishCultureDirectly(sess) {
					t.Error("学生投稿应进待审，不能直接发布")
				}
				if canManageCultureHonors(sess) {
					t.Error("学生不应能管理荣誉墙")
				}
				if canPinCulture(sess) {
					t.Error("学生不应能置顶")
				}
			},
		},
		{
			name: "助教：可审核/可直接发布/不能管荣誉/不能置顶",
			role: 1,
			check: func(t *testing.T, sess *auth.Session) {
				t.Helper()
				if !canReviewCulture(sess) {
					t.Error("助教应可审核文化投稿（2026-12-05 补录）")
				}
				if !canPublishCultureDirectly(sess) {
					t.Error("助教应可直接发布")
				}
				if canManageCultureHonors(sess) {
					t.Error("助教不应能管理荣誉墙（仅教师/管理员）")
				}
				if canPinCulture(sess) {
					t.Error("助教不应能置顶（仅教师/管理员）")
				}
			},
		},
		{
			name: "管理员：全部能力",
			role: 2,
			check: func(t *testing.T, sess *auth.Session) {
				t.Helper()
				if !canReviewCulture(sess) || !canPublishCultureDirectly(sess) ||
					!canManageCultureHonors(sess) || !canPinCulture(sess) {
					t.Error("管理员应具备文化全部管理能力")
				}
			},
		},
		{
			name: "教师：全部能力",
			role: 3,
			check: func(t *testing.T, sess *auth.Session) {
				t.Helper()
				if !canReviewCulture(sess) || !canPublishCultureDirectly(sess) ||
					!canManageCultureHonors(sess) || !canPinCulture(sess) {
					t.Error("教师应具备文化全部管理能力")
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.check(t, testCultureSession(tt.role, 100))
		})
	}
}

// TestCultureEditDeletePermission 覆盖「作者可改删自己的；教师/管理员可改删所有；助教只能改删自己的」。
func TestCultureEditDeletePermission(t *testing.T) {
	tests := []struct {
		name        string
		role        int
		articleFrom int64
		wantEdit    bool
	}{
		{name: "学生改自己的", role: 0, articleFrom: 100, wantEdit: true},
		{name: "学生改别人的", role: 0, articleFrom: 200, wantEdit: false},
		{name: "助教改自己的", role: 1, articleFrom: 100, wantEdit: true},
		{name: "助教改别人的", role: 1, articleFrom: 200, wantEdit: false},
		{name: "管理员改别人的", role: 2, articleFrom: 200, wantEdit: true},
		{name: "教师改别人的", role: 3, articleFrom: 200, wantEdit: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sess := testCultureSession(tt.role, 100)
			article := testCultureArticle(tt.articleFrom, model.CultureStatusPublished)
			if got := canEditCultureArticle(sess, article); got != tt.wantEdit {
				t.Errorf("canEditCultureArticle = %v, want %v", got, tt.wantEdit)
			}
			if got := canDeleteCultureArticle(sess, article); got != tt.wantEdit {
				t.Errorf("canDeleteCultureArticle = %v, want %v", got, tt.wantEdit)
			}
			if got := canEditCultureArticle(nil, article); got {
				t.Error("nil 会话不应有编辑权限")
			}
			if got := canEditCultureArticle(sess, nil); got {
				t.Error("nil 文章不应有编辑权限")
			}
		})
	}
}

// TestCultureArticleVisible 覆盖未发布文章的可见性：仅作者与审核角色可见。
func TestCultureArticleVisible(t *testing.T) {
	published := testCultureArticle(200, model.CultureStatusPublished)
	pending := testCultureArticle(200, model.CultureStatusPending)
	if !cultureArticleVisible(testCultureSession(0, 100), published) {
		t.Error("已发布文章应所有登录用户可见")
	}
	if cultureArticleVisible(testCultureSession(0, 100), pending) {
		t.Error("学生不应看到别人的待审文章")
	}
	if !cultureArticleVisible(testCultureSession(0, 200), pending) {
		t.Error("作者应能看到自己的待审文章")
	}
	for _, role := range []int{1, 2, 3} {
		if !cultureArticleVisible(testCultureSession(role, 100), pending) {
			t.Errorf("审核角色 role=%d 应能看到待审文章", role)
		}
	}
}

// TestCultureReviewStateMachine 覆盖 pending -> published/rejected 状态机与驳回理由校验。
func TestCultureReviewStateMachine(t *testing.T) {
	longReason := strings.Repeat("理", cultureMaxRejectReasonRunes+1)
	tests := []struct {
		name       string
		current    string
		approve    bool
		reason     string
		wantStatus string
		wantCode   int
	}{
		{name: "待审通过", current: model.CultureStatusPending, approve: true, wantStatus: model.CultureStatusPublished},
		{name: "待审驳回", current: model.CultureStatusPending, reason: "内容不符合栏目要求", wantStatus: model.CultureStatusRejected},
		{name: "驳回必须填理由", current: model.CultureStatusPending, reason: "   ", wantCode: 400},
		{name: "驳回理由不能超长", current: model.CultureStatusPending, reason: longReason, wantCode: 400},
		{name: "已发布不可再审", current: model.CultureStatusPublished, approve: true, wantCode: 409},
		{name: "已驳回不可再审", current: model.CultureStatusRejected, approve: true, wantCode: 409},
		{name: "草稿不可审", current: model.CultureStatusDraft, approve: true, wantCode: 409},
		{name: "归档不可审", current: model.CultureStatusArchived, approve: true, wantCode: 409},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, err := cultureReviewTargetStatus(tt.current, tt.approve, tt.reason)
			if tt.wantCode != 0 {
				if err == nil {
					t.Fatalf("期望错误码 %d，实际成功 status=%q", tt.wantCode, status)
				}
				if code := int(kerrors.FromError(err).Code); code != tt.wantCode {
					t.Fatalf("错误码 = %d, want %d", code, tt.wantCode)
				}
				return
			}
			if err != nil {
				t.Fatalf("不期望错误: %v", err)
			}
			if status != tt.wantStatus {
				t.Fatalf("目标状态 = %q, want %q", status, tt.wantStatus)
			}
		})
	}
}

// TestCultureSubmitStatus 覆盖「学生投稿 pending、教师/助教/管理员直接 published」。
func TestCultureSubmitStatus(t *testing.T) {
	want := map[int]string{
		0: model.CultureStatusPending,
		1: model.CultureStatusPublished,
		2: model.CultureStatusPublished,
		3: model.CultureStatusPublished,
	}
	for role, status := range want {
		if got := cultureSubmitStatus(testCultureSession(role, 1)); got != status {
			t.Errorf("role=%d submitStatus = %q, want %q", role, got, status)
		}
	}
}

// TestCultureEditResubmitStatus 覆盖「学生修改已发布/驳回文章重新进入待审」。
func TestCultureEditResubmitStatus(t *testing.T) {
	tests := []struct {
		role    int
		current string
		want    string
	}{
		{role: 0, current: model.CultureStatusPublished, want: model.CultureStatusPending},
		{role: 0, current: model.CultureStatusRejected, want: model.CultureStatusPending},
		{role: 0, current: model.CultureStatusPending, want: model.CultureStatusPending},
		{role: 1, current: model.CultureStatusPublished, want: model.CultureStatusPublished},
		{role: 2, current: model.CultureStatusRejected, want: model.CultureStatusRejected},
		{role: 3, current: model.CultureStatusPublished, want: model.CultureStatusPublished},
	}
	for _, tt := range tests {
		if got := cultureEditResubmitStatus(testCultureSession(tt.role, 1), tt.current); got != tt.want {
			t.Errorf("role=%d current=%q got %q, want %q", tt.role, tt.current, got, tt.want)
		}
	}
}

// TestCulturePinLimit 覆盖置顶最多 3 篇的 service 校验。
func TestCulturePinLimit(t *testing.T) {
	for _, count := range []int64{0, 1, 2} {
		if err := culturePinLimitError(count); err != nil {
			t.Errorf("已置顶 %d 篇时不应拒绝: %v", count, err)
		}
	}
	err := culturePinLimitError(3)
	if err == nil {
		t.Fatal("已置顶 3 篇时应拒绝第 4 篇置顶")
	}
	if code := kerrors.FromError(err).Code; code != 409 {
		t.Fatalf("错误码 = %d, want 409", code)
	}
	for _, count := range []int64{4, 100} {
		if err := culturePinLimitError(count); err == nil {
			t.Errorf("已置顶 %d 篇时应拒绝", count)
		}
	}
}

// TestNormalizeCultureFields 覆盖标题/摘要/正文/栏目/标签的校验与归一化。
func TestNormalizeCultureFields(t *testing.T) {
	if _, err := normalizeCultureTitle("  "); err == nil {
		t.Error("空标题应拒绝")
	}
	if got, err := normalizeCultureTitle("  题解 A  "); err != nil || got != "题解 A" {
		t.Errorf("标题应 trim，got=%q err=%v", got, err)
	}
	if _, err := normalizeCultureTitle(strings.Repeat("字", cultureMaxTitleRunes+1)); err == nil {
		t.Error("超长标题应拒绝")
	}
	if _, err := normalizeCultureSummary(strings.Repeat("字", cultureMaxSummaryRunes+1)); err == nil {
		t.Error("超长摘要应拒绝")
	}
	if got, err := normalizeCultureSummary("   "); err != nil || got != "" {
		t.Errorf("空摘要应归一为空串，got=%q err=%v", got, err)
	}
	if _, err := normalizeCultureContent(strings.Repeat("x", cultureMaxContentBytes+1)); err == nil {
		t.Error("超长正文应拒绝")
	}
	if _, err := normalizeCultureCategory("unknown"); err == nil {
		t.Error("非法栏目应拒绝")
	}
	for _, category := range model.CultureCategories {
		if got, err := normalizeCultureCategory(category); err != nil || got != category {
			t.Errorf("合法栏目 %q 被拒绝: %v", category, err)
		}
	}
}

// TestNormalizeCultureTags 覆盖标签 trim/去重/数量/长度。
func TestNormalizeCultureTags(t *testing.T) {
	tags, err := normalizeCultureTags(nil)
	if err != nil || len(tags) != 0 || tags == nil {
		t.Fatalf("空标签应返回非 nil 空切片, got=%v err=%v", tags, err)
	}
	tags, err = normalizeCultureTags([]string{" 算法 ", "算法", "", "训练", "   "})
	if err != nil {
		t.Fatalf("不期望错误: %v", err)
	}
	if len(tags) != 2 || tags[0] != "算法" || tags[1] != "训练" {
		t.Fatalf("标签归一化错误: %v", tags)
	}
	if _, err := normalizeCultureTags([]string{strings.Repeat("字", cultureMaxTagRunes+1)}); err == nil {
		t.Error("超长标签应拒绝")
	}
	many := make([]string, cultureMaxTags+1)
	for i := range many {
		many[i] = "t" + string(rune('a'+i%26)) + time.Now().String()
	}
	if _, err := normalizeCultureTags(many); err == nil {
		t.Error("超量标签应拒绝")
	}
}

// TestNormalizeCulturePagination 覆盖分页归一化。
func TestNormalizeCulturePagination(t *testing.T) {
	tests := []struct {
		page, pageSize         int64
		wantPage, wantPageSize int64
	}{
		{0, 0, 1, 10},
		{-1, -5, 1, 10},
		{2, 20, 2, 20},
		{3, 9999, 3, cultureMaxPageSize},
	}
	for _, tt := range tests {
		page, pageSize := normalizeCulturePagination(tt.page, tt.pageSize)
		if page != tt.wantPage || pageSize != tt.wantPageSize {
			t.Errorf("normalizeCulturePagination(%d,%d) = (%d,%d), want (%d,%d)",
				tt.page, tt.pageSize, page, pageSize, tt.wantPage, tt.wantPageSize)
		}
	}
}

// TestCultureStatusFilter 覆盖审核/我的投稿的状态过滤参数。
func TestCultureStatusFilter(t *testing.T) {
	if statuses, err := cultureStatusFilter("", true); err != nil || statuses != nil {
		t.Errorf("我的投稿空状态应表示全部, got=%v err=%v", statuses, err)
	}
	statuses, err := cultureStatusFilter("pending", false)
	if err != nil || len(statuses) != 1 || statuses[0] != model.CultureStatusPending {
		t.Errorf("pending 过滤错误: %v %v", statuses, err)
	}
	if _, err := cultureStatusFilter("", false); err == nil {
		t.Error("审核列表空状态应拒绝（handler 会先补默认 pending）")
	}
	if statuses, err := cultureStatusFilter("all", false); err != nil || statuses != nil {
		t.Errorf("显式 all 应表示全部状态, got=%v err=%v", statuses, err)
	}
	if _, err := cultureStatusFilter("bogus", true); err == nil {
		t.Error("非法状态应拒绝")
	}
}

// testCulturePNG / JPEG / WebP / GIF 是最小合法魔数样本。
func testCulturePNG() []byte {
	return append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, make([]byte, 32)...)
}

func testCultureJPEG() []byte {
	return append([]byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F'}, make([]byte, 32)...)
}

func testCultureWebP() []byte {
	sample := []byte("RIFF")
	sample = append(sample, 0x20, 0x00, 0x00, 0x00)
	sample = append(sample, []byte("WEBPVP8 ")...)
	return append(sample, make([]byte, 32)...)
}

func testCultureGIF() []byte {
	return append([]byte("GIF89a"), make([]byte, 32)...)
}

// TestSniffCultureImageMime 覆盖图片类型二次嗅探与扩展名映射。
func TestSniffCultureImageMime(t *testing.T) {
	tests := []struct {
		name     string
		content  []byte
		wantMime string
		wantOK   bool
	}{
		{name: "PNG", content: testCulturePNG(), wantMime: "image/png", wantOK: true},
		{name: "JPEG", content: testCultureJPEG(), wantMime: "image/jpeg", wantOK: true},
		{name: "WebP", content: testCultureWebP(), wantMime: "image/webp", wantOK: true},
		{name: "GIF 拒绝", content: testCultureGIF(), wantOK: false},
		{name: "SVG/文本拒绝", content: []byte("<svg onload=alert(1)></svg>"), wantOK: false},
		{name: "空内容拒绝", content: nil, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mime, ok := sniffCultureImageMime(tt.content)
			if ok != tt.wantOK || mime != tt.wantMime {
				t.Fatalf("sniff = (%q,%v), want (%q,%v)", mime, ok, tt.wantMime, tt.wantOK)
			}
		})
	}
	for mime, ext := range map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"} {
		if got, ok := cultureImageExtension(mime); !ok || got != ext {
			t.Errorf("extension(%q) = (%q,%v), want %q", mime, got, ok, ext)
		}
	}
	if _, ok := cultureImageExtension("image/gif"); ok {
		t.Error("GIF 不应有落盘扩展名")
	}
}

// TestCultureUploadTooLarge 覆盖 2MB 上传上限（413）。
func TestCultureUploadTooLarge(t *testing.T) {
	if err := cultureUploadTooLarge(cultureMaxUploadBytes); err != nil {
		t.Errorf("恰好 2MB 应允许: %v", err)
	}
	err := cultureUploadTooLarge(cultureMaxUploadBytes + 1)
	if err == nil {
		t.Fatal("超过 2MB 应拒绝")
	}
	if code := kerrors.FromError(err).Code; code != 413 {
		t.Fatalf("错误码 = %d, want 413", code)
	}
}

// TestCultureStoredName 覆盖存储路径规则与路径穿越兜底。
func TestCultureStoredName(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 30, 0, 0, time.Local)
	uuidName := "12345678-90ab-4cde-8f01-234567890abc"
	name := newCultureStoredName(now, uuidName, ".webp")
	if name != "2026/12/"+uuidName+".webp" {
		t.Fatalf("storedName = %q", name)
	}
	if !validCultureStoredName(name) {
		t.Fatalf("合法路径被拒绝: %q", name)
	}
	for _, bad := range []string{
		"",
		"../etc/passwd",
		"2026/12/../../etc/passwd",
		"2026/12/short.jpg",
		"2026/12/" + strings.Repeat("g", 36) + ".jpg",
		"2026/12/" + strings.Repeat("a", 32) + ".jpg",
		"2026/12/" + strings.Repeat("a", 32) + ".gif",
		"2026/12/" + uuidName + ".jpg/../x",
	} {
		if validCultureStoredName(bad) {
			t.Errorf("非法路径被接受: %q", bad)
		}
	}
	uuid, err := newCultureRandomHex()
	if err != nil || len(uuid) != 36 {
		t.Fatalf("随机文件名 = %q err=%v", uuid, err)
	}
	if !validCultureStoredName(newCultureStoredName(now, uuid, ".png")) {
		t.Fatalf("随机 UUID 路径不合法: %q", uuid)
	}
}

// TestSanitizeCultureOriginalName 覆盖原始文件名清洗（只取 basename、去控制字符、截断）。
func TestSanitizeCultureOriginalName(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"../../etc/passwd", "passwd"},
		{"C:\\Users\\a\\图片.PNG", "图片.PNG"},
		{"封面\x00图.png", "封面图.png"},
		{"   ", ""},
	}
	for _, tt := range tests {
		if got := sanitizeCultureOriginalName(tt.input); got != tt.want {
			t.Errorf("sanitize(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
	long := strings.Repeat("字", 300) + ".png"
	got := sanitizeCultureOriginalName(long)
	if len([]rune(got)) != 255 {
		t.Errorf("超长文件名应截断到 255 字符，got %d", len([]rune(got)))
	}
}

// TestCultureAssetFileURL 覆盖前端可直接使用的相对地址。
func TestCultureAssetFileURL(t *testing.T) {
	if got := cultureAssetFileURL(42); got != "/api/core/culture/asset?id=42" {
		t.Fatalf("assetFileURL = %q", got)
	}
}

// TestBuildCreateDraft 覆盖投稿状态与权限（学生 pending / 教师 published / 学生置顶 403 / 荣誉长文限制）。
func TestBuildCreateDraft(t *testing.T) {
	svc := &CultureService{}
	tests := []struct {
		name       string
		role       int
		req        *CultureCreateRequest
		wantStatus string
		wantPinned bool
		wantCode   int
	}{
		{
			name:       "学生投稿待审",
			role:       0,
			req:        &CultureCreateRequest{Category: "news", Title: "新闻", Summary: "s", ContentMD: "# hi", Tags: []string{"a", " a "}},
			wantStatus: model.CultureStatusPending,
		},
		{
			name:       "助教直接发布",
			role:       1,
			req:        &CultureCreateRequest{Category: "note", Title: "题解", ContentMD: "x"},
			wantStatus: model.CultureStatusPublished,
		},
		{
			name:       "教师置顶发布",
			role:       3,
			req:        &CultureCreateRequest{Category: "club", Title: "社团", Pinned: true},
			wantStatus: model.CultureStatusPublished,
			wantPinned: true,
		},
		{
			name:     "学生置顶被拒",
			role:     0,
			req:      &CultureCreateRequest{Category: "news", Title: "新闻", Pinned: true},
			wantCode: 403,
		},
		{
			name:     "学生创建荣誉长文被拒",
			role:     0,
			req:      &CultureCreateRequest{Category: "honor", Title: "荣誉"},
			wantCode: 403,
		},
		{
			name:     "标题为空",
			role:     0,
			req:      &CultureCreateRequest{Category: "news", Title: "  "},
			wantCode: 400,
		},
		{
			name:     "栏目非法",
			role:     0,
			req:      &CultureCreateRequest{Category: "bad", Title: "x"},
			wantCode: 400,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			article, err := svc.buildCreateDraft(context.Background(), testCultureSession(tt.role, 100), tt.req)
			if tt.wantCode != 0 {
				if err == nil {
					t.Fatalf("期望错误码 %d，实际成功", tt.wantCode)
				}
				if code := int(kerrors.FromError(err).Code); code != tt.wantCode {
					t.Fatalf("错误码 = %d, want %d (%v)", code, tt.wantCode, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("不期望错误: %v", err)
			}
			if article.Status != tt.wantStatus || article.Pinned != tt.wantPinned {
				t.Fatalf("status=%q pinned=%v, want %q/%v", article.Status, article.Pinned, tt.wantStatus, tt.wantPinned)
			}
			if tt.wantStatus == model.CultureStatusPublished && article.PublishedAt == nil {
				t.Error("已发布文章必须写 published_at")
			}
			if tt.wantStatus == model.CultureStatusPending && article.PublishedAt != nil {
				t.Error("待审文章不应有 published_at")
			}
			if article.AuthorID != 100 {
				t.Errorf("authorID = %d, want 100", article.AuthorID)
			}
		})
	}
}

// TestBuildUpdateFields 覆盖编辑后的状态/置顶/审核痕迹处理。
func TestBuildUpdateFields(t *testing.T) {
	svc := &CultureService{}
	title := "新标题"
	pinnedTrue := true
	pinnedFalse := false
	tests := []struct {
		name          string
		role          int
		articleStatus string
		req           *CultureUpdateRequest
		wantStatus    string
		wantPinned    bool
		wantCode      int
	}{
		{
			name:          "学生改已发布文章重新待审",
			role:          0,
			articleStatus: model.CultureStatusPublished,
			req:           &CultureUpdateRequest{Title: &title},
			wantStatus:    model.CultureStatusPending,
			wantPinned:    false,
		},
		{
			name:          "学生改被驳回文章重新待审",
			role:          0,
			articleStatus: model.CultureStatusRejected,
			req:           &CultureUpdateRequest{Title: &title},
			wantStatus:    model.CultureStatusPending,
		},
		{
			name:          "助教改自己的已发布文章保持已发布",
			role:          1,
			articleStatus: model.CultureStatusPublished,
			req:           &CultureUpdateRequest{Title: &title},
			wantStatus:    model.CultureStatusPublished,
			wantPinned:    true,
		},
		{
			name:          "教师取消置顶",
			role:          3,
			articleStatus: model.CultureStatusPublished,
			req:           &CultureUpdateRequest{Pinned: &pinnedFalse},
			wantStatus:    model.CultureStatusPublished,
			wantPinned:    false,
		},
		{
			name:          "教师对待审文章置顶被拒",
			role:          3,
			articleStatus: model.CultureStatusPending,
			req:           &CultureUpdateRequest{Pinned: &pinnedTrue},
			wantCode:      400,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			article := testCultureArticle(100, tt.articleStatus)
			updates, status, pinned, err := svc.buildUpdateFields(context.Background(), testCultureSession(tt.role, 100), article, tt.req)
			if tt.wantCode != 0 {
				if err == nil {
					t.Fatalf("期望错误码 %d，实际成功", tt.wantCode)
				}
				if code := int(kerrors.FromError(err).Code); code != tt.wantCode {
					t.Fatalf("错误码 = %d, want %d (%v)", code, tt.wantCode, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("不期望错误: %v", err)
			}
			if status != tt.wantStatus || pinned != tt.wantPinned {
				t.Fatalf("status=%q pinned=%v, want %q/%v", status, pinned, tt.wantStatus, tt.wantPinned)
			}
			if _, ok := updates["title"]; !ok && tt.req.Title != nil {
				t.Error("标题更新未写入 updates")
			}
			if tt.wantStatus != tt.articleStatus {
				if _, ok := updates["reviewer_id"]; !ok {
					t.Error("重新待审应清空 reviewer_id")
				}
				if _, ok := updates["reject_reason"]; !ok {
					t.Error("重新待审应清空 reject_reason")
				}
			}
		})
	}
}
