package app

// 名单导入/认领/班级治理的用例编排（端口 fake）。
// 期望来自 《用户与登录》、《数据长什么样》 与 private.yaml（计数、错误码与合并口径），
// 不复用实现者的断言；只通过导出的 app API 与内存端口观察行为。

import (
	"context"
	"errors"
	"strings"
	"testing"

	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/org/internal/parser"
)

func qaCode(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	if code, ok := domain.CodeOf(err); ok {
		return code, true
	}
	msg := err.Error()
	if idx := strings.Index(msg, " ("); idx > 0 {
		candidate := msg[:idx]
		if candidate == strings.ToUpper(candidate) && !strings.ContainsAny(candidate, " 	") {
			return candidate, true
		}
	}
	return "", false
}

const qaAdminCSV = "学号,姓名,学院,专业,班级\n" +
	"0256853,张三,信息学院,软件工程,软件工程251\n" +
	"2202506854,李四,信息学院,软件工程,软件工程251\n"

func TestQAImportCountsAndFieldOwnership(t *testing.T) {
	svc, _, students, _, imports := newRosterFixture()
	ctx := context.Background()
	actor := testAdminActor()

	first, err := svc.Import(ctx, actor, ImportInput{Kind: "ADMIN", FileName: "qa-admin.csv", Data: []byte(qaAdminCSV)})
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	if l := first.Import; l.TotalRows != 2 || l.InsertedRows != 2 || l.UpdatedRows != 0 || l.UnchangedRows != 0 || l.Status != domain.RosterImportStatusSucceeded {
		t.Fatalf("first import log = %+v", l)
	}

	// 同一文件第二次：幂等 → 全部 unchanged，不新增学生（计数与幂等）。
	second, err := svc.Import(ctx, actor, ImportInput{Kind: "ADMIN", FileName: "qa-admin.csv", Data: []byte(qaAdminCSV)})
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if l := second.Import; l.TotalRows != 2 || l.InsertedRows != 0 || l.UpdatedRows != 0 || l.UnchangedRows != 2 {
		t.Fatalf("second import log = %+v", l)
	}
	if len(students.items) != 2 {
		t.Fatalf("students = %d, want 2", len(students.items))
	}

	// ADMIN 覆盖姓名；学院/专业留空不覆盖已有值（《班级与名单》）。
	update := "学号,姓名,学院,专业,班级\n0256853,张三丰,,,软件工程251\n"
	if _, err := svc.Import(ctx, actor, ImportInput{Kind: "ADMIN", FileName: "qa-admin-2.csv", Data: []byte(update)}); err != nil {
		t.Fatalf("update import: %v", err)
	}
	zhang := students.items["2202506853"]
	if zhang.Name != "张三丰" || zhang.College != "信息学院" || zhang.Major != "软件工程" {
		t.Fatalf("admin update = %+v (name must change, blank college/major must not overwrite)", zhang)
	}

	// ELECTIVE：已有学生的姓名不被覆盖，只改选课班；新学生可 elective-only（《班级与名单》）。
	elective := "学号,姓名,班级\n0256853,错误姓名,算法选班A\n2202506855,王五,算法选班A\n"
	res, err := svc.Import(ctx, actor, ImportInput{Kind: "ELECTIVE", FileName: "qa-elective.csv", Data: []byte(elective)})
	if err != nil {
		t.Fatalf("elective import: %v", err)
	}
	if l := res.Import; l.TotalRows != 2 || l.InsertedRows != 1 || l.UpdatedRows != 1 || l.UnchangedRows != 0 {
		t.Fatalf("elective import log = %+v", l)
	}
	zhang = students.items["2202506853"]
	if zhang.Name != "张三丰" {
		t.Fatalf("ELECTIVE overwrote the roster name: %q", zhang.Name)
	}
	if zhang.AdminClassID == "" || zhang.ElectiveClassID == "" {
		t.Fatalf("overlap student must have both classes: %+v", zhang)
	}
	fresh := students.items["2202506855"]
	if fresh.AdminClassID != "" || fresh.ElectiveClassID == "" || fresh.Name != "王五" {
		t.Fatalf("elective-only student = %+v", fresh)
	}
	if len(imports.items) != 4 {
		t.Fatalf("import logs = %d, want 4 (every successful upload writes one)", len(imports.items))
	}
}

func TestQAImportFailureLogCoverage(t *testing.T) {
	svc, _, students, _, imports := newRosterFixture()
	ctx := context.Background()

	// 文件内重复学号：422 + 一条 FAILED 日志（计数 0），零学生（失败日志规则）。
	dup := "学号,姓名,学院,专业,班级\n2202507001,甲,信息,计科,A\n2202507001,乙,信息,计科,B\n"
	_, err := svc.Import(ctx, testAdminActor(), ImportInput{Kind: "ADMIN", FileName: "qa-dup.csv", Data: []byte(dup)})
	if code, ok := qaCode(err); !ok || code != domain.CodeUnprocessable {
		t.Fatalf("duplicate code = %q/%v, want UNPROCESSABLE", code, ok)
	}
	if len(students.items) != 0 {
		t.Fatalf("students after failed import = %d, want 0 (all-or-nothing)", len(students.items))
	}
	if len(imports.items) != 1 {
		t.Fatalf("FAILED logs = %d, want 1", len(imports.items))
	}
	failed := imports.items[0]
	if failed.Status != domain.RosterImportStatusFailed || failed.TotalRows != 0 || failed.InsertedRows != 0 ||
		!strings.Contains(failed.ErrorMessage, "qa-dup.csv") || !strings.Contains(failed.ErrorMessage, "第 3 行") {
		t.Fatalf("FAILED log = %+v", failed)
	}

	// 0 字节文件：400 + 一条 FAILED 日志（失败日志规则）。
	_, err = svc.Import(ctx, testAdminActor(), ImportInput{Kind: "ADMIN", FileName: "qa-empty.csv", Data: []byte{}})
	if code, ok := qaCode(err); !ok || code != domain.CodeInvalidArgument {
		t.Fatalf("empty file code = %q/%v, want INVALID_ARGUMENT", code, ok)
	}
	if len(imports.items) != 2 || imports.items[1].Status != domain.RosterImportStatusFailed {
		t.Fatalf("empty-file FAILED log missing: %+v", imports.items)
	}

	// 415（扩展名不支持）：请求级拒绝，不写日志（失败日志规则）。
	_, err = svc.Import(ctx, testAdminActor(), ImportInput{Kind: "ADMIN", FileName: "qa.txt", Data: []byte("学号,姓名,班级\n")})
	var unsupported *parser.UnsupportedMediaTypeError
	if !errors.As(err, &unsupported) {
		t.Fatalf("txt import err = %T (%v), want UnsupportedMediaTypeError", err, err)
	}
	if len(imports.items) != 2 {
		t.Fatalf("415 must not write a FAILED log; logs = %d", len(imports.items))
	}
}

func TestQAImportFailureLogWriteErrorIsInternal(t *testing.T) {
	svc, _, students, _, imports := newRosterFixture()
	imports.createErr = errors.New("database unavailable")
	dup := "学号,姓名,班级\n2202507001,甲,A\n2202507001,乙,B\n"
	_, err := svc.Import(context.Background(), testAdminActor(), ImportInput{Kind: "ADMIN", FileName: "qa-dup.csv", Data: []byte(dup)})
	if code, ok := qaCode(err); !ok || code != "INTERNAL" {
		t.Fatalf("log-write failure code = %q/%v, want INTERNAL (never hide the log-write error behind the 4xx)", code, ok)
	}
	if len(students.items) != 0 {
		t.Fatalf("students after log-write failure = %d, want 0", len(students.items))
	}
}
