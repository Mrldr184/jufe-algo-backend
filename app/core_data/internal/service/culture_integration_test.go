//go:build integration

package service

// 二期文化板块集成测试（默认不参与 CI）：需要真实 PostgreSQL 16（迁移 0010）。
//
//	JUXFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" //	  go test -tags=integration -run TestCultureIntegration ./app/core_data/internal/service
//
// 覆盖验收要求：审核状态机（学生 pending → 助教审核通过可见 / 驳回填理由）、权限矩阵、
// 置顶 ≤3、点赞/收藏 toggle 幂等与计数、图片上传大小/类型拒绝与出图、阅读数 best-effort、
// 荣誉墙 CRUD 与成员展示名（组织数据用 fakeTaskOrgBridge 模拟 user 模块）。

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cwxu-algo/app/common/contracts"
	migrate2 "cwxu-algo/app/common/data/migrate"
	"cwxu-algo/app/common/utils/auth"
	"cwxu-algo/app/core_data/internal/data"
	"cwxu-algo/app/core_data/internal/data/model"
	"cwxu-algo/migrations"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// openCultureIntegrationDB 连接测试库、跑迁移并清空文化板块相关表。
func openCultureIntegrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("JUXFE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("JUXFE_TEST_POSTGRES_DSN 未设置，跳过文化板块集成测试")
	}
	gdb, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatalf("获取 sql.DB 失败: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := migrate2.RunUp(context.Background(), sqlDB, migrations.FS); err != nil {
		t.Fatalf("测试库迁移失败: %v", err)
	}
	if err := resetCultureIntegrationTables(sqlDB); err != nil {
		t.Fatalf("清理文化测试表失败: %v", err)
	}
	return gdb
}

func resetCultureIntegrationTables(db *sql.DB) error {
	_, err := db.Exec("TRUNCATE culture_honors, culture_favorites, culture_likes, culture_articles, " +
		"culture_assets RESTART IDENTITY CASCADE")
	return err
}

// newCultureIntegrationEnv 构造测试用户与文化服务（图片目录用 t.TempDir）。
func newCultureIntegrationEnv(t *testing.T) (*gorm.DB, *fakeTaskOrgBridge, *CultureService) {
	t.Helper()
	db := openCultureIntegrationDB(t)
	bridge := &fakeTaskOrgBridge{
		users: map[int64]contracts.OrgUser{
			1:   {UserID: 1, Username: "stu1", Name: "张三", RoleID: 0, Status: "active"},
			2:   {UserID: 2, Username: "stu2", Name: "李四", RoleID: 0, Status: "active"},
			100: {UserID: 100, Username: "teacher", Name: "王老师", RoleID: 3, Status: "active"},
			200: {UserID: 200, Username: "admin", Name: "管理员", RoleID: 2, Status: "active"},
			300: {UserID: 300, Username: "coach", Name: "助教", RoleID: 1, Status: "active"},
		},
		classes: map[int64]contracts.ClassBrief{},
		teams:   map[int64]contracts.TeamBrief{},
	}
	t.Setenv("UPLOAD_DIR", t.TempDir())
	return db, bridge, NewCultureService(&data.Data{DB: db}, bridge)
}

// cultureCtx 构造登录态上下文。
func cultureCtx(userID int64, role int) context.Context {
	return auth.WithSession(context.Background(), &auth.Session{UserID: userID, RoleID: role})
}

func mustCultureCode(t *testing.T, err error, want int, label string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: 期望错误码 %d，实际成功", label, want)
	}
	if got := kerrors.Code(err); got != want {
		t.Fatalf("%s: 错误码 = %d, want %d (err=%v)", label, got, want, err)
	}
}

func mustCultureOK(t *testing.T, err error, label string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: 期望成功，实际报错: %v", label, err)
	}
}

// createCultureArticleFixture 通过服务创建文章并返回 ID。
func createCultureArticleFixture(t *testing.T, service *CultureService, ctx context.Context, req *CultureCreateRequest) int64 {
	t.Helper()
	reply, err := service.Create(ctx, req)
	mustCultureOK(t, err, "创建文章")
	if reply.Data.ID <= 0 {
		t.Fatalf("创建文章返回非法 id: %+v", reply)
	}
	return reply.Data.ID
}

// TestCultureIntegrationReviewFlow 覆盖学生投稿 → 助教审核 → 可见/驳回状态机与红点。
func TestCultureIntegrationReviewFlow(t *testing.T) {
	_, _, service := newCultureIntegrationEnv(t)
	studentCtx := cultureCtx(1, 0)
	otherStudentCtx := cultureCtx(2, 0)
	coachCtx := cultureCtx(300, 1)

	articleID := createCultureArticleFixture(t, service, studentCtx, &CultureCreateRequest{
		Category: "news", Title: "学生投稿", Summary: "摘要", ContentMD: "# 正文", Tags: []string{"活动"},
	})
	// 学生投稿默认 pending：其他学生列表看不到、作者 my-articles 能看到。
	list, err := service.List(otherStudentCtx, &CultureListRequest{})
	mustCultureOK(t, err, "学生列表")
	if list.Data.Total != 0 {
		t.Fatalf("待审文章不应出现在已发布列表，total=%d", list.Data.Total)
	}
	mine, err := service.MyArticles(studentCtx, "pending", 1, 10)
	mustCultureOK(t, err, "我的投稿")
	if mine.Data.Total != 1 || mine.Data.List[0].Status != model.CultureStatusPending || mine.Data.List[0].ContentMD == "" {
		t.Fatalf("我的投稿返回错误: %+v", mine.Data)
	}
	// 学生不能审核；助教可审核。
	mustCultureCode(t, func() error {
		_, reviewErr := service.Review(studentCtx, &CultureReviewRequest{ID: articleID, Approve: true})
		return reviewErr
	}(), 403, "学生审核")
	mustCultureCode(t, func() error {
		_, badgeErr := service.Badge(studentCtx)
		return badgeErr
	}(), 403, "学生看待审红点")
	badge, err := service.Badge(coachCtx)
	mustCultureOK(t, err, "助教待审红点")
	if badge.Data.Count != 1 {
		t.Fatalf("待审红点 = %d, want 1", badge.Data.Count)
	}
	// 驳回必须填理由，然后可重新提交并审核通过。
	mustCultureCode(t, func() error {
		_, rejectErr := service.Review(coachCtx, &CultureReviewRequest{ID: articleID, Approve: false, Reason: "  "})
		return rejectErr
	}(), 400, "驳回空理由")
	reviewed, err := service.Review(coachCtx, &CultureReviewRequest{ID: articleID, Approve: false, Reason: "请补充图片"})
	mustCultureOK(t, err, "助教驳回")
	if reviewed.Data.Status != model.CultureStatusRejected {
		t.Fatalf("驳回后状态 = %q", reviewed.Data.Status)
	}
	mine, err = service.MyArticles(studentCtx, "rejected", 1, 10)
	mustCultureOK(t, err, "我的驳回投稿")
	if mine.Data.Total != 1 || mine.Data.List[0].RejectReason != "请补充图片" {
		t.Fatalf("驳回理由未返回: %+v", mine.Data)
	}
	// 已驳回不可再次审核（需作者先编辑重投）。
	mustCultureCode(t, func() error {
		_, againErr := service.Review(coachCtx, &CultureReviewRequest{ID: articleID, Approve: true})
		return againErr
	}(), 409, "已驳回再次审核")
	// 作者编辑 → 回到 pending → 助教审核通过。
	edited, err := service.Update(studentCtx, &CultureUpdateRequest{ID: articleID, ContentMD: stringPtr("# 补充后的正文")})
	mustCultureOK(t, err, "作者重新编辑")
	if edited.Data.Status != model.CultureStatusPending {
		t.Fatalf("学生编辑被驳回文章后状态 = %q, want pending", edited.Data.Status)
	}
	_, err = service.Review(coachCtx, &CultureReviewRequest{ID: articleID, Approve: true})
	mustCultureOK(t, err, "助教审核通过")
	list, err = service.List(otherStudentCtx, &CultureListRequest{Category: "news"})
	mustCultureOK(t, err, "审核通过后列表")
	if list.Data.Total != 1 || list.Data.List[0].Status != model.CultureStatusPublished {
		t.Fatalf("审核通过后列表错误: %+v", list.Data)
	}
	if list.Data.List[0].AuthorName != "张三" {
		t.Fatalf("列表作者名 = %q, want 张三", list.Data.List[0].AuthorName)
	}
	// 阅读数 +1 best-effort。
	detail, err := service.Detail(otherStudentCtx, articleID)
	mustCultureOK(t, err, "文章详情")
	if detail.Data.ViewCount != 1 {
		t.Fatalf("阅读数 = %d, want 1", detail.Data.ViewCount)
	}
	if detail.Data.CanReview || detail.Data.CanEdit {
		t.Fatalf("普通学生不应有编辑/审核权限: %+v", detail.Data)
	}
	// 荣誉墙 article 列表不返回 category=honor 的文章。
	if _, err := service.List(studentCtx, &CultureListRequest{Category: "honor"}); err == nil {
		t.Fatal("普通列表请求 category=honor 应返回参数错误")
	}
}

// TestCultureIntegrationPermissionsAndPin 覆盖编辑/删除权限矩阵与置顶上限。
func TestCultureIntegrationPermissionsAndPin(t *testing.T) {
	_, _, service := newCultureIntegrationEnv(t)
	student1 := cultureCtx(1, 0)
	student2 := cultureCtx(2, 0)
	teacher := cultureCtx(100, 3)
	admin := cultureCtx(200, 2)
	coach := cultureCtx(300, 1)

	// 学生不能置顶；助教不能置顶；教师可以。
	mustCultureCode(t, func() error {
		_, err := service.Create(student1, &CultureCreateRequest{Category: "news", Title: "学生置顶", Pinned: true})
		return err
	}(), 403, "学生创建置顶")
	mustCultureCode(t, func() error {
		_, err := service.Create(coach, &CultureCreateRequest{Category: "note", Title: "助教置顶", Pinned: true})
		return err
	}(), 403, "助教创建置顶")
	// 置顶最多 3 篇。
	for i := 0; i < 3; i++ {
		createCultureArticleFixture(t, service, teacher, &CultureCreateRequest{
			Category: "news", Title: "置顶文章" + string(rune('A'+i)), ContentMD: "x", Pinned: true,
		})
	}
	mustCultureCode(t, func() error {
		_, err := service.Create(admin, &CultureCreateRequest{Category: "news", Title: "第四篇置顶", Pinned: true})
		return err
	}(), 409, "置顶第 4 篇")
	// 取消一篇置顶后可再置顶。
	pinnedList, err := service.List(teacher, &CultureListRequest{})
	mustCultureOK(t, err, "置顶列表")
	var firstPinnedID int64
	for _, item := range pinnedList.Data.List {
		if item.Pinned {
			firstPinnedID = item.ID
			break
		}
	}
	if firstPinnedID == 0 {
		t.Fatal("列表中没有找到置顶文章")
	}
	unpin := false
	_, err = service.Update(teacher, &CultureUpdateRequest{ID: firstPinnedID, Pinned: &unpin})
	mustCultureOK(t, err, "取消置顶")
	createCultureArticleFixture(t, service, admin, &CultureCreateRequest{Category: "news", Title: "第四篇置顶", Pinned: true})

	// 编辑/删除权限：学生改别人的 403；助教改学生的 403；教师改学生的 OK；作者可删自己的。
	studentArticleID := createCultureArticleFixture(t, service, student1, &CultureCreateRequest{
		Category: "note", Title: "学生题解", ContentMD: "x",
	})
	mustCultureCode(t, func() error {
		_, updateErr := service.Update(student2, &CultureUpdateRequest{ID: studentArticleID, Title: stringPtr("越权改")})
		return updateErr
	}(), 403, "学生改别人文章")
	mustCultureCode(t, func() error {
		_, updateErr := service.Update(coach, &CultureUpdateRequest{ID: studentArticleID, Title: stringPtr("助教越权改")})
		return updateErr
	}(), 403, "助教改别人文章")
	_, err = service.Update(teacher, &CultureUpdateRequest{ID: studentArticleID, Title: stringPtr("教师代改")})
	mustCultureOK(t, err, "教师改学生文章")
	mustCultureCode(t, func() error {
		_, deleteErr := service.Delete(student2, studentArticleID)
		return deleteErr
	}(), 403, "学生删别人文章")
	mustCultureCode(t, func() error {
		_, deleteErr := service.Delete(coach, studentArticleID)
		return deleteErr
	}(), 403, "助教删别人文章")
	_, err = service.Delete(student1, studentArticleID)
	mustCultureOK(t, err, "作者删除自己的文章")
	// 管理员可删除他人文章。
	otherArticleID := createCultureArticleFixture(t, service, student1, &CultureCreateRequest{Category: "news", Title: "待管理员删除", ContentMD: "x"})
	_, err = service.Delete(admin, otherArticleID)
	mustCultureOK(t, err, "管理员删除他人文章")
}

// TestCultureIntegrationInteraction 覆盖点赞/收藏 toggle 幂等与计数、我的收藏。
func TestCultureIntegrationInteraction(t *testing.T) {
	_, _, service := newCultureIntegrationEnv(t)
	student1 := cultureCtx(1, 0)
	student2 := cultureCtx(2, 0)
	articleID := createCultureArticleFixture(t, service, student2, &CultureCreateRequest{Category: "news", Title: "互动文章", ContentMD: "x"})
	// 作者是学生 → pending；先由教师审核通过。
	if _, err := service.Review(cultureCtx(100, 3), &CultureReviewRequest{ID: articleID, Approve: true}); err != nil {
		t.Fatalf("审核通过失败: %v", err)
	}
	// 待审文章不可点赞：另建一篇 pending。
	pendingID := createCultureArticleFixture(t, service, student2, &CultureCreateRequest{Category: "news", Title: "待审文章"})
	mustCultureCode(t, func() error {
		_, likeErr := service.ToggleLike(student1, pendingID)
		return likeErr
	}(), 404, "点赞待审文章")

	// 点赞 toggle 幂等：true/1 → false/0 → true/1。
	likeReply, err := service.ToggleLike(student1, articleID)
	mustCultureOK(t, err, "第一次点赞")
	if !likeReply.Data.Liked || likeReply.Data.LikeCount != 1 {
		t.Fatalf("第一次点赞结果错误: %+v", likeReply.Data)
	}
	likeReply, err = service.ToggleLike(student1, articleID)
	mustCultureOK(t, err, "第二次点赞（取消）")
	if likeReply.Data.Liked || likeReply.Data.LikeCount != 0 {
		t.Fatalf("第二次点赞结果错误: %+v", likeReply.Data)
	}
	likeReply, err = service.ToggleLike(student1, articleID)
	mustCultureOK(t, err, "第三次点赞")
	if !likeReply.Data.Liked || likeReply.Data.LikeCount != 1 {
		t.Fatalf("第三次点赞结果错误: %+v", likeReply.Data)
	}
	if _, err := service.ToggleLike(student2, articleID); err != nil {
		t.Fatalf("第二个用户点赞失败: %v", err)
	}
	// 收藏 toggle + 我的收藏。
	favReply, err := service.ToggleFavorite(student1, articleID)
	mustCultureOK(t, err, "第一次收藏")
	if !favReply.Data.Favorited || favReply.Data.FavoriteCount != 1 {
		t.Fatalf("第一次收藏结果错误: %+v", favReply.Data)
	}
	favorites, err := service.Favorites(student1, 1, 10)
	mustCultureOK(t, err, "我的收藏")
	if favorites.Data.Total != 1 || favorites.Data.List[0].ID != articleID || !favorites.Data.List[0].Favorited {
		t.Fatalf("我的收藏返回错误: %+v", favorites.Data)
	}
	favReply, err = service.ToggleFavorite(student1, articleID)
	mustCultureOK(t, err, "第二次收藏（取消）")
	if favReply.Data.Favorited || favReply.Data.FavoriteCount != 0 {
		t.Fatalf("第二次收藏结果错误: %+v", favReply.Data)
	}
	favorites, err = service.Favorites(student1, 1, 10)
	mustCultureOK(t, err, "取消收藏后我的收藏")
	if favorites.Data.Total != 0 {
		t.Fatalf("取消收藏后 total = %d, want 0", favorites.Data.Total)
	}
}

// TestCultureIntegrationAssets 覆盖图片上传大小/类型拒绝、落盘与出图。
func TestCultureIntegrationAssets(t *testing.T) {
	_, _, service := newCultureIntegrationEnv(t)
	student := cultureCtx(1, 0)

	mustCultureCode(t, func() error {
		_, err := service.UploadAsset(student, "a.gif", testCultureGIF())
		return err
	}(), 400, "上传 GIF")
	mustCultureCode(t, func() error {
		_, err := service.UploadAsset(student, "a.png", append(testCulturePNG(), make([]byte, cultureMaxUploadBytes)...))
		return err
	}(), 413, "上传超 2MB")
	mustCultureCode(t, func() error {
		_, err := service.UploadAsset(student, "a.svg", []byte("<svg></svg>"))
		return err
	}(), 400, "上传 SVG")

	png := testCulturePNG()
	uploaded, err := service.UploadAsset(student, "../../evil.PNG", png)
	mustCultureOK(t, err, "上传 PNG")
	if uploaded.Data.AssetID <= 0 || uploaded.Data.URL != cultureAssetFileURL(uploaded.Data.AssetID) {
		t.Fatalf("上传返回错误: %+v", uploaded.Data)
	}
	// 文件确实落在 UPLOAD_DIR/yyyy/mm/ 下，且原始文件名已清洗。
	found := false
	_ = filepath.Walk(service.UploadDir(), func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info == nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, ".png") {
			found = true
		}
		return nil
	})
	if !found {
		t.Fatalf("上传文件未落盘: %s", service.UploadDir())
	}
	asset, err := service.Asset(student, uploaded.Data.AssetID)
	mustCultureOK(t, err, "读取图片")
	if asset.Mime != "image/png" || len(asset.Data) != len(png) {
		t.Fatalf("出图内容错误: mime=%q size=%d", asset.Mime, len(asset.Data))
	}
	mustCultureCode(t, func() error {
		_, err := service.Asset(student, 999999)
		return err
	}(), 404, "读取不存在图片")
	// 封面图必须引用已上传图片。
	coverID := uploaded.Data.AssetID
	articleID := createCultureArticleFixture(t, service, student, &CultureCreateRequest{
		Category: "gallery", Title: "图集", CoverAssetID: coverID, ContentMD: "x",
	})
	detail, err := service.Detail(student, articleID)
	mustCultureOK(t, err, "带封面文章详情")
	if detail.Data.CoverAssetID != coverID || detail.Data.CoverURL == "" {
		t.Fatalf("封面信息错误: %+v", detail.Data.CultureArticleItem)
	}
	mustCultureCode(t, func() error {
		_, err := service.Create(student, &CultureCreateRequest{Category: "gallery", Title: "坏封面", CoverAssetID: 999999})
		return err
	}(), 400, "引用不存在图片作封面")
}

// TestCultureIntegrationHonors 覆盖荣誉墙 CRUD 权限、成员展示名与关联文章。
func TestCultureIntegrationHonors(t *testing.T) {
	_, _, service := newCultureIntegrationEnv(t)
	student := cultureCtx(1, 0)
	coach := cultureCtx(300, 1)
	teacher := cultureCtx(100, 3)
	admin := cultureCtx(200, 2)

	// 教师先发布一篇荣誉长文供关联。
	articleID := createCultureArticleFixture(t, service, teacher, &CultureCreateRequest{
		Category: "honor", Title: "2026 省赛荣誉长文", ContentMD: "# 荣誉",
	})
	mustCultureCode(t, func() error {
		_, err := service.CreateHonor(coach, &CultureHonorRequest{ContestName: "省赛", AwardLevel: "省级"})
		return err
	}(), 403, "助教新增荣誉")
	mustCultureCode(t, func() error {
		_, err := service.CreateHonor(student, &CultureHonorRequest{ContestName: "省赛", AwardLevel: "省级"})
		return err
	}(), 403, "学生新增荣誉")
	created, err := service.CreateHonor(teacher, &CultureHonorRequest{
		ContestName:   "ICPC 省赛",
		AwardLevel:    "省级",
		MemberUserIDs: []int64{1, 2, 1},
		AwardDate:     "2026-05-20",
		ArticleID:     articleID,
		Link:          "https://example.com/contest",
	})
	mustCultureOK(t, err, "教师新增荣誉")
	if created.Data.ID <= 0 {
		t.Fatalf("新增荣誉返回非法 id: %+v", created.Data)
	}
	list, err := service.Honors(student, 1, 10)
	mustCultureOK(t, err, "学生查看荣誉墙")
	if list.Data.Total != 1 {
		t.Fatalf("荣誉墙 total = %d, want 1", list.Data.Total)
	}
	honor := list.Data.List[0]
	if honor.ContestName != "ICPC 省赛" || honor.AwardDate != "2026-05-20" {
		t.Fatalf("荣誉记录字段错误: %+v", honor)
	}
	if len(honor.MemberUserIDs) != 2 || len(honor.Members) != 2 {
		t.Fatalf("成员去重错误: ids=%v members=%v", honor.MemberUserIDs, honor.Members)
	}
	if honor.Members[0].Name != "张三" || honor.Members[1].Name != "李四" {
		t.Fatalf("成员展示名错误: %+v", honor.Members)
	}
	if honor.ArticleTitle != "2026 省赛荣誉长文" {
		t.Fatalf("关联文章标题 = %q", honor.ArticleTitle)
	}
	// 非法参数。
	mustCultureCode(t, func() error {
		_, err := service.CreateHonor(teacher, &CultureHonorRequest{ContestName: "x", AwardLevel: "y", MemberUserIDs: []int64{999999}})
		return err
	}(), 400, "不存在的获奖成员")
	mustCultureCode(t, func() error {
		_, err := service.CreateHonor(teacher, &CultureHonorRequest{ContestName: "x", AwardLevel: "y", Link: "javascript:alert(1)"})
		return err
	}(), 400, "非法链接")
	mustCultureCode(t, func() error {
		_, err := service.CreateHonor(teacher, &CultureHonorRequest{ContestName: "x", AwardLevel: "y", AwardDate: "2026/05/20"})
		return err
	}(), 400, "非法日期")
	// 修改与删除。
	updated, err := service.UpdateHonor(admin, &CultureHonorRequest{
		ID: created.Data.ID, ContestName: "ICPC 省赛（更正）", AwardLevel: "国家级", MemberUserIDs: []int64{2},
	})
	mustCultureOK(t, err, "管理员修改荣誉")
	if updated.Data.ID != created.Data.ID {
		t.Fatalf("修改返回 id 错误: %+v", updated.Data)
	}
	mustCultureCode(t, func() error {
		_, err := service.DeleteHonor(coach, created.Data.ID)
		return err
	}(), 403, "助教删除荣誉")
	_, err = service.DeleteHonor(teacher, created.Data.ID)
	mustCultureOK(t, err, "教师删除荣誉")
	list, err = service.Honors(teacher, 1, 10)
	mustCultureOK(t, err, "删除后荣誉墙")
	if list.Data.Total != 0 {
		t.Fatalf("删除后荣誉墙 total = %d, want 0", list.Data.Total)
	}
}

// stringPtr 返回字符串指针（局部更新请求用）。
func stringPtr(value string) *string {
	return &value
}
