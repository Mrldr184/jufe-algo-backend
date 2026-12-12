package w5_test

// 独立验证（t6）· 文化硬删除与名单单条新增的集成用例（真 PostgreSQL + 真 HTTP 契约面）。
//
// 门控与隔离：newW5Stack -> testutil.NewTestDatabase，未设置 JUFE_TEST_POSTGRES_DSN
// 时整包 skip（**skip 不等于通过**；PR 级 CI 必须带 DSN 跑一遍）。
//
// 这里只覆盖内存替身证明不了的 DB 语义：
//   - 文化硬删：FK CASCADE 带走 likes/favorites、honors.article_id 置 NULL、
//     零引用封面资产的元数据行真被删（荣誉证书引用的资产必须留下）、重复删 404；
//   - 名单新增：org.students 行落库、不建账号/不写导入日志、已认领学号恢复
//     org.memberships 并同步 iam.users.name、学号重复被主键/预检挡成 409。

import (
	"net/http"
	"testing"
)

// TestCultureHardDeleteIntegration covers private.yaml#deleteCultureArticle on a
// real database.
func TestCultureHardDeleteIntegration(t *testing.T) {
	s := newW5Stack(t)
	teacher := s.seedUser(t, "TEACHER", "教师T6", "t6_cul_teacher", nil).String()
	admin := s.seedUser(t, "ADMIN", "管理员T6", "t6_cul_admin", nil).String()
	liker := s.seedUser(t, "STUDENT", "点赞学生T6", "t6_cul_liker", nil).String()

	// 已发布文章（教师直接发布）+ 封面 + 点赞/收藏，再加一条引用它的荣誉条目。
	_, article := createCultureArticle(t, s, teacher, "NEWS", "硬删除集成文章", "# 正文")
	articleID := article["id"].(string)
	title := article["title"].(string)
	coverResp := s.uploadFile(t, teacher, "cover.png", "image/png", pngBytes(t, 2, 2))
	requireStatus(t, coverResp, http.StatusCreated)
	coverID := decodeMap(t, coverResp)["id"].(string)
	requireStatus(t, patchCulture(t, s, teacher, articleID, map[string]any{"cover_asset_id": coverID}), http.StatusOK)

	_, honorArticle := createCultureArticle(t, s, admin, "HONOR", "荣誉长文T6", "# 长文")
	honorArticleID := honorArticle["id"].(string)
	certResp := s.uploadFile(t, admin, "cert.png", "image/png", pngBytes(t, 2, 2))
	requireStatus(t, certResp, http.StatusCreated)
	certID := decodeMap(t, certResp)["id"].(string)
	_, honor := createCultureHonor(t, s, admin, map[string]any{
		"contest_name": "ICPC 区域赛", "award_level": "国家级一等奖",
		"member_user_ids": []any{}, "certificate_asset_id": certID, "article_id": honorArticleID,
	})
	honorID := honor["id"].(string)

	likePath := "/api/culture/articles/" + articleID + "/likes"
	favoritePath := "/api/culture/articles/" + articleID + "/favorites"
	requireStatus(t, s.doJSON(t, http.MethodPut, likePath, liker, nil), http.StatusOK)
	requireStatus(t, s.doJSON(t, http.MethodPut, favoritePath, liker, nil), http.StatusOK)
	if rows := s.countRows(t, "SELECT count(*) FROM culture.likes WHERE article_id = $1", articleID); rows != 1 {
		t.Fatalf("likes before delete = %d, want 1", rows)
	}
	if rows := s.countRows(t, "SELECT count(*) FROM culture.favorites WHERE article_id = $1", articleID); rows != 1 {
		t.Fatalf("favorites before delete = %d, want 1", rows)
	}
	if rows := s.countRows(t, "SELECT count(*) FROM culture.honors WHERE id = $1 AND article_id = $2", honorID, honorArticleID); rows != 1 {
		t.Fatalf("honor reference before delete = %d, want 1", rows)
	}

	// 非作者学生 -> 403；标题不符 -> 422；缺 confirm_title -> 422（参数在契约里可选，
	// 服务端仍强制）；三者都不得删行。
	requireProblem(t, deleteCultureArticle(t, s, liker, articleID, title),
		http.StatusForbidden, "PERMISSION_DENIED")
	requireProblem(t, deleteCultureArticle(t, s, teacher, articleID, title+"（副本）"),
		http.StatusUnprocessableEntity, "UNPROCESSABLE")
	requireProblem(t, s.doJSON(t, http.MethodDelete, "/api/culture/articles/"+articleID, teacher, nil),
		http.StatusUnprocessableEntity, "UNPROCESSABLE")
	if rows := s.countRows(t, "SELECT count(*) FROM culture.articles WHERE id = $1", articleID); rows != 1 {
		t.Fatalf("articles after rejected deletes = %d, want 1", rows)
	}
	requireStatus(t, s.get(t, "/api/culture/articles/"+articleID, teacher), http.StatusOK)

	// 作者本人硬删除 -> 204，响应无 body。
	deleteResp := deleteCultureArticle(t, s, teacher, articleID, title)
	requireStatus(t, deleteResp, http.StatusNoContent)
	if len(deleteResp.Body) != 0 {
		t.Fatalf("204 body = %q, want empty", deleteResp.Body)
	}

	// 行与互动随 CASCADE 消失；荣誉条目保留但 article_id 置 NULL。
	if rows := s.countRows(t, "SELECT count(*) FROM culture.articles WHERE id = $1", articleID); rows != 0 {
		t.Fatalf("article rows after delete = %d, want 0 (hard delete)", rows)
	}
	if rows := s.countRows(t, "SELECT count(*) FROM culture.likes WHERE article_id = $1", articleID); rows != 0 {
		t.Fatalf("likes after delete = %d, want 0 (FK CASCADE)", rows)
	}
	if rows := s.countRows(t, "SELECT count(*) FROM culture.favorites WHERE article_id = $1", articleID); rows != 0 {
		t.Fatalf("favorites after delete = %d, want 0 (FK CASCADE)", rows)
	}
	if rows := s.countRows(t, "SELECT count(*) FROM culture.honors WHERE id = $1", honorID); rows != 1 {
		t.Fatalf("honor rows after delete = %d, want 1 (entries survive)", rows)
	}
	if rows := s.countRows(t, "SELECT count(*) FROM culture.honors WHERE id = $1 AND article_id IS NULL", honorID); rows != 1 {
		t.Fatalf("honor article_id after delete = %d, want NULL", rows)
	}

	// 零引用封面资产：元数据行删除、下载 404；仍被荣誉证书引用的资产保留。
	if rows := s.countRows(t, "SELECT count(*) FROM culture.assets WHERE id = $1", coverID); rows != 0 {
		t.Fatalf("cover asset rows after delete = %d, want 0 (zero references)", rows)
	}
	requireProblem(t, s.get(t, "/api/culture/assets/"+coverID, admin), http.StatusNotFound, "NOT_FOUND")
	if rows := s.countRows(t, "SELECT count(*) FROM culture.assets WHERE id = $1", certID); rows != 1 {
		t.Fatalf("certificate asset rows after delete = %d, want 1 (still referenced by the honor)", rows)
	}
	requireStatus(t, s.get(t, "/api/culture/assets/"+certID, admin), http.StatusOK)

	// 重复删同一 id -> 404（不是 204 幂等、也不是 409），且不再写审计。
	requireProblem(t, deleteCultureArticle(t, s, teacher, articleID, title),
		http.StatusNotFound, "NOT_FOUND")
	requireStatus(t, s.get(t, "/api/culture/articles/"+articleID, teacher), http.StatusNotFound)

	// 一次成功删除一条审计：digest 带状态、封面资产 id、是否解绑过荣誉引用。
	row := s.singleOperationLog(t, "culture.article.delete", articleID)
	requireManagementAudit(t, row, "culture.article.delete", teacher, "教师T6", "TEACHER",
		deleteResp.RequestID, "status", "asset_ids", "had_honor_ref")
	detail := decodeAuditDetail(t, row)
	if detail["had_honor_ref"] != true {
		t.Fatalf("audit had_honor_ref = %v, want true", detail["had_honor_ref"])
	}
	assetIDs, ok := detail["asset_ids"].([]any)
	if !ok || len(assetIDs) != 1 || assetIDs[0] != coverID {
		t.Fatalf("audit asset_ids = %v, want [%s]", detail["asset_ids"], coverID)
	}
	if detail["status"] != "PUBLISHED" {
		t.Fatalf("audit status = %v, want PUBLISHED", detail["status"])
	}
	if rows := s.countOperationLogs(t, "culture.article.delete", articleID); rows != 1 {
		t.Fatalf("culture.article.delete audit rows = %d, want 1", rows)
	}
}

// TestRosterCreateIntegration covers private.yaml#postRosterStudent on a real
// database (POST /api/roster-students).
func TestRosterCreateIntegration(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "管理员T6", "t6_roster_admin", nil).String()
	teacher := s.seedUser(t, "TEACHER", "教师T6", "t6_roster_teacher", nil).String()
	studentNumber := "2205900101"
	claimedNumber := "2205900103"
	adminClass := s.seedClass(t, "ADMIN", "软件工程T6")
	electiveClass := s.seedClass(t, "ELECTIVE", "算法选班T6")

	// 未认领：只写名单行，不建账号/不建班/不写导入日志/不动 memberships。
	createResp := s.doJSON(t, http.MethodPost, "/api/roster-students", admin, map[string]any{
		"student_id": studentNumber, "name": "新增学生T6", "college": "信息学院", "major": "软件工程",
		"admin_class_id": adminClass.String(),
	})
	requireStatus(t, createResp, http.StatusCreated)
	body := decodeMap(t, createResp)
	if body["student_id"] != studentNumber || body["name"] != "新增学生T6" || body["claimed"] != false {
		t.Fatalf("201 body = %v", body)
	}
	if body["admin_class"] == nil || body["elective_class"] != nil {
		t.Fatalf("201 class projections = %v", body)
	}
	if rows := s.countRows(t,
		"SELECT count(*) FROM org.students WHERE student_id = $1 AND name = $2 AND admin_class_id = $3 AND elective_class_id IS NULL",
		studentNumber, "新增学生T6", adminClass); rows != 1 {
		t.Fatalf("roster row = %d, want 1 with the posted columns", rows)
	}
	if rows := s.countRows(t, "SELECT count(*) FROM iam.users WHERE student_id = $1", studentNumber); rows != 0 {
		t.Fatalf("account rows = %d, want 0 (accounts come from claim registration)", rows)
	}
	if rows := s.countRows(t, "SELECT count(*) FROM org.memberships WHERE admin_class_id = $1", adminClass); rows != 0 {
		t.Fatalf("membership rows = %d, want 0 for an unclaimed row", rows)
	}
	if rows := s.countRows(t, "SELECT count(*) FROM org.roster_imports"); rows != 0 {
		t.Fatalf("import logs = %d, want 0 (only a file import logs)", rows)
	}

	// 学号已在名单 -> 409 ALREADY_EXISTS（本接口不做 upsert），既有行不变。
	requireProblem(t, s.doJSON(t, http.MethodPost, "/api/roster-students", admin, map[string]any{
		"student_id": studentNumber, "name": "覆盖姓名", "college": "", "major": "",
		"admin_class_id": adminClass.String(),
	}), http.StatusConflict, "ALREADY_EXISTS")
	if rows := s.countRows(t, "SELECT count(*) FROM org.students WHERE student_id = $1 AND name = $2", studentNumber, "新增学生T6"); rows != 1 {
		t.Fatalf("duplicate create modified the row (rows=%d)", rows)
	}

	// 校验边界：两列同 null 422、班级类型不符 422、班级不存在 422、学号格式 400、
	// 非 ADMIN 403、未登录 401、空请求体 400。全部不落行。
	cases := []struct {
		name    string
		user    string
		payload map[string]any
		status  int
		code    string
	}{
		{"both-classes-null", admin, map[string]any{
			"student_id": "2205900102", "name": "无效", "college": "", "major": "",
		}, http.StatusUnprocessableEntity, "UNPROCESSABLE"},
		{"class-type-mismatch", admin, map[string]any{
			"student_id": "2205900102", "name": "无效", "college": "", "major": "",
			"admin_class_id": electiveClass.String(),
		}, http.StatusUnprocessableEntity, "UNPROCESSABLE"},
		{"class-not-found", admin, map[string]any{
			"student_id": "2205900102", "name": "无效", "college": "", "major": "",
			"elective_class_id": "01930000-0000-7000-8000-000000000000",
		}, http.StatusUnprocessableEntity, "UNPROCESSABLE"},
		{"bad-student-id", admin, map[string]any{
			"student_id": "220590102", "name": "无效", "college": "", "major": "",
			"admin_class_id": adminClass.String(),
		}, http.StatusBadRequest, "INVALID_ARGUMENT"},
		{"teacher-is-forbidden", teacher, map[string]any{
			"student_id": "2205900102", "name": "无效", "college": "", "major": "",
			"admin_class_id": adminClass.String(),
		}, http.StatusForbidden, "PERMISSION_DENIED"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			requireProblem(t, s.doJSON(t, http.MethodPost, "/api/roster-students", testCase.user, testCase.payload),
				testCase.status, testCase.code)
		})
	}
	requireProblem(t, s.doJSON(t, http.MethodPost, "/api/roster-students", "", map[string]any{
		"student_id": "2205900102", "name": "无效", "college": "", "major": "",
		"admin_class_id": adminClass.String(),
	}), http.StatusUnauthorized, "UNAUTHENTICATED")
	if rows := s.countRows(t, "SELECT count(*) FROM org.students WHERE student_id = $1", "2205900102"); rows != 0 {
		t.Fatalf("a rejected create wrote %d roster rows, want 0", rows)
	}

	// 已认领学号（账号还在、名单行被删过）：201 且同事务恢复 memberships、同步姓名。
	claimed := s.seedUser(t, "STUDENT", "旧姓名T6", "t6_roster_claimed", &claimedNumber)
	if rows := s.countRows(t, "SELECT count(*) FROM org.memberships WHERE user_id = $1", claimed); rows != 0 {
		t.Fatalf("precondition: memberships = %d, want 0", rows)
	}
	claimedResp := s.doJSON(t, http.MethodPost, "/api/roster-students", admin, map[string]any{
		"student_id": claimedNumber, "name": "新姓名T6", "college": "信息学院", "major": "软件工程",
		"admin_class_id": adminClass.String(), "elective_class_id": electiveClass.String(),
	})
	requireStatus(t, claimedResp, http.StatusCreated)
	claimedBody := decodeMap(t, claimedResp)
	if claimedBody["claimed"] != true || claimedBody["account"] == nil {
		t.Fatalf("claimed 201 body = %v, want claimed=true with the account summary", claimedBody)
	}
	if rows := s.countRows(t, "SELECT count(*) FROM org.students WHERE student_id = $1", claimedNumber); rows != 1 {
		t.Fatalf("claimed roster row = %d, want 1", rows)
	}
	if rows := s.countRows(t,
		"SELECT count(*) FROM org.memberships WHERE user_id = $1 AND admin_class_id = $2 AND elective_class_id = $3",
		claimed, adminClass, electiveClass); rows != 1 {
		t.Fatalf("restored membership rows = %d, want 1 with both columns", rows)
	}
	if rows := s.countRows(t, "SELECT count(*) FROM iam.users WHERE id = $1 AND name = $2", claimed, "新姓名T6"); rows != 1 {
		t.Fatalf("iam.users.name = %d rows of 新姓名T6, want 1 (roster is the name source)", rows)
	}

	// 一次成功新增一条审计，detail 只记布尔与班级列存在性。
	row := s.singleOperationLog(t, "admin.roster.student.create", studentNumber)
	requireManagementAudit(t, row, "admin.roster.student.create", admin, "管理员T6", "ADMIN",
		createResp.RequestID, "claimed", "name_synced", "has_admin_class", "has_elective_class")
	detail := decodeAuditDetail(t, row)
	if len(detail) != 4 || detail["claimed"] != false || detail["has_admin_class"] != true {
		t.Fatalf("audit detail = %v", detail)
	}
	claimedRow := s.singleOperationLog(t, "admin.roster.student.create", claimedNumber)
	claimedDetail := decodeAuditDetail(t, claimedRow)
	if claimedDetail["claimed"] != true || claimedDetail["name_synced"] != true {
		t.Fatalf("claimed audit detail = %v, want claimed/name_synced true", claimedDetail)
	}
	if rows := s.countOperationLogs(t, "admin.roster.student.create", ""); rows != 2 {
		t.Fatalf("admin.roster.student.create rows = %d, want 2 (one per successful request)", rows)
	}
}
