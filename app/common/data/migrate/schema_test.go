package migrate

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
)

// validV1Signature 是 v1 基线结构签名的全真事实（单测基准）。
func validV1Signature() v1SignatureProbe {
	return v1SignatureProbe{
		ContestCalendarExists:       true,
		UsersStudentIDExists:        true,
		UsersStudentID10Absent:      true,
		ClassesTermAbsent:           true,
		SubmitLogsProblemNameExists: true,
		SubmitLogsProblemAbsent:     true,
		SolvedFirstAcTimeExists:     true,
		SolvedFirstAcAtAbsent:       true,
		SystemConfigsIDAbsent:       true,
	}
}

func TestEvaluateGooseVersionRowsAcceptsV1Baseline(t *testing.T) {
	rows := []gooseVersionRow{{Version: 0, Applied: true}, {Version: 1, Applied: true}}
	if err := evaluateGooseVersionRows(rows); err != nil {
		t.Fatalf("v1 基线版本行应通过，实际报错: %v", err)
	}
}

// TestEvaluateGooseVersionRowsRejectsInvalidStates 覆盖版本断言的全部反例：
// 空表、缺哨兵、缺基线、旧库 1..11、多版本、未应用行、重复行。
func TestEvaluateGooseVersionRowsRejectsInvalidStates(t *testing.T) {
	cases := []struct {
		name string
		rows []gooseVersionRow
		want string
	}{
		{"空版本表", nil, "未迁移到 v1"},
		{"只有哨兵", []gooseVersionRow{{Version: 0, Applied: true}}, "未迁移到 v1"},
		{"缺哨兵只有基线", []gooseVersionRow{{Version: 1, Applied: true}}, "未迁移到 v1"},
		{"旧库 0..11", []gooseVersionRow{
			{Version: 0, Applied: true}, {Version: 1, Applied: true}, {Version: 2, Applied: true},
			{Version: 3, Applied: true}, {Version: 4, Applied: true}, {Version: 5, Applied: true},
			{Version: 6, Applied: true}, {Version: 7, Applied: true}, {Version: 8, Applied: true},
			{Version: 9, Applied: true}, {Version: 10, Applied: true}, {Version: 11, Applied: true},
		}, "max(version_id)=11"},
		{"未来版本 2", []gooseVersionRow{{Version: 0, Applied: true}, {Version: 1, Applied: true}, {Version: 2, Applied: true}}, "max(version_id)=2"},
		{"基线未应用", []gooseVersionRow{{Version: 0, Applied: true}, {Version: 1, Applied: false}}, "未迁移到 v1"},
		{"存在未应用行", []gooseVersionRow{{Version: 0, Applied: true}, {Version: 1, Applied: true}, {Version: 0, Applied: false}}, "版本状态不明"},
		{"重复行", []gooseVersionRow{{Version: 0, Applied: true}, {Version: 1, Applied: true}, {Version: 0, Applied: true}}, "版本记录不干净"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := evaluateGooseVersionRows(tc.rows)
			if err == nil {
				t.Fatalf("版本行 %v 应被拒绝，实际通过", tc.rows)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误信息应包含 %q，实际: %v", tc.want, err)
			}
			// 所有版本错误都必须给出可操作提示（-migrate / rebuild-db-v1.sh 路径）。
			if !strings.Contains(err.Error(), "-migrate") || !strings.Contains(err.Error(), "rebuild-db-v1.sh") {
				t.Fatalf("版本错误必须带 -migrate 与 rebuild-db-v1.sh 提示，实际: %v", err)
			}
		})
	}
}

func TestEvaluateV1SignatureAcceptsBaseline(t *testing.T) {
	if err := evaluateV1Signature(validV1Signature()); err != nil {
		t.Fatalf("v1 结构签名应通过，实际报错: %v", err)
	}
}

// TestEvaluateV1SignatureRejectsOldShape 逐条覆盖签名反例：
// 这是「旧库 version=1 与 v1 同号」陷阱的最后一道防线，任何一条不成立都必须拒绝。
func TestEvaluateV1SignatureRejectsOldShape(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*v1SignatureProbe)
		want   string
	}{
		{"缺 contest_calendar", func(p *v1SignatureProbe) { p.ContestCalendarExists = false }, "contest_calendar"},
		{"缺 users.student_id", func(p *v1SignatureProbe) { p.UsersStudentIDExists = false }, "users 学号列"},
		{"旧 users.student_id_10 仍在", func(p *v1SignatureProbe) { p.UsersStudentID10Absent = false }, "student_id_10"},
		{"旧 classes.term 仍在", func(p *v1SignatureProbe) { p.ClassesTermAbsent = false }, "term"},
		{"缺 submit_logs.problem_name", func(p *v1SignatureProbe) { p.SubmitLogsProblemNameExists = false }, "problem_name"},
		{"旧 submit_logs.problem 仍在", func(p *v1SignatureProbe) { p.SubmitLogsProblemAbsent = false }, "problem"},
		{"缺 first_ac_time", func(p *v1SignatureProbe) { p.SolvedFirstAcTimeExists = false }, "first_ac_time"},
		{"旧 first_ac_at 仍在", func(p *v1SignatureProbe) { p.SolvedFirstAcAtAbsent = false }, "first_ac_at"},
		{"旧 system_configs.id 仍在", func(p *v1SignatureProbe) { p.SystemConfigsIDAbsent = false }, "system_configs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			probe := validV1Signature()
			tc.mutate(&probe)
			err := evaluateV1Signature(probe)
			if err == nil {
				t.Fatal("旧结构签名应被拒绝，实际通过")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误信息应包含 %q，实际: %v", tc.want, err)
			}
			if !strings.Contains(err.Error(), "-migrate") || !strings.Contains(err.Error(), "rebuild-db-v1.sh") {
				t.Fatalf("签名错误必须带 -migrate 与 rebuild-db-v1.sh 提示，实际: %v", err)
			}
		})
	}
}

// TestSignatureProbeSQLMentionsKeyProbes 锁定签名 SQL 与 v1SignatureProbe 字段的对应关系，
// 防止日后改字段却漏改 SQL 导致签名探测恒 false/true 而静默失效。
func TestSignatureProbeSQLMentionsKeyProbes(t *testing.T) {
	for _, token := range []string{
		"contest_calendar",
		"table_name = 'users'",
		"column_name = 'student_id'",
		"column_name = 'student_id_10'",
		"table_name = 'classes'",
		"column_name = 'term'",
		"table_name = 'submit_logs'",
		"column_name = 'problem_name'",
		"column_name = 'problem'",
		"table_name = 'user_solved_problems'",
		"column_name = 'first_ac_time'",
		"column_name = 'first_ac_at'",
		"table_name = 'system_configs'",
		"column_name = 'id'",
	} {
		if !strings.Contains(v1SignatureProbeSQL, token) {
			t.Fatalf("v1SignatureProbeSQL 缺少探测项 %q", token)
		}
	}
}

func TestCheckV1SchemaRejectsNilDB(t *testing.T) {
	err := CheckV1Schema(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "nil *sql.DB") {
		t.Fatalf("expected nil db error, got %v", err)
	}
}

// TestCheckV1SchemaNilContextDoesNotPanic 证明 nil ctx 回落 Background（stub 连接失败收尾）。
func TestCheckV1SchemaNilContextDoesNotPanic(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("CheckV1Schema panicked on nil context: %v", r)
		}
	}()
	err := CheckV1Schema(nil, newStubDB(t))
	if err == nil || !strings.Contains(err.Error(), "探测 goose_db_version") {
		t.Fatalf("expected goose version table probe error, got %v", err)
	}
}

func TestRunPublishMigrationRejectsNilDB(t *testing.T) {
	err := RunPublishMigration(context.Background(), nil, validFS())
	if err == nil || !strings.Contains(err.Error(), "nil *sql.DB") {
		t.Fatalf("expected nil db error, got %v", err)
	}
}

func TestRunPublishMigrationRejectsMissingMigrations(t *testing.T) {
	err := RunPublishMigration(context.Background(), newStubDB(t), fstest.MapFS{})
	if err == nil || !strings.Contains(err.Error(), "contains no *.sql files") {
		t.Fatalf("expected empty migration filesystem error, got %v", err)
	}
}
