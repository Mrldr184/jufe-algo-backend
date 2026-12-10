package domain

// 独立验证（t9）：名单导入的领域规则，期望来自 08 §2.2/§2.4 与 07 §3.3，
// 不复用实现者的用例。只覆盖纯规则，不碰 DB/HTTP。

import (
	"strings"
	"testing"
)

func TestQAStudentIDNormalizationForImport(t *testing.T) {
	// 导入链路接受 7/10 位，清洗首尾空白/Excel 前缀/全角数字（08 §2.2、§2.4-7）。
	ok := []struct{ raw, want string }{
		{"0256853", "2202506853"},
		{"0246853", "2202406853"},
		{"０２５６８５３", "2202506853"},
		{"'0256853", "2202506853"},
		{" \u30000256853\u3000", "2202506853"},
		{"2202506853", "2202506853"},
	}
	for _, c := range ok {
		row, err := ValidateRosterRow(2, c.raw, "张三", "", "", "软件工程251", nil)
		if err != nil {
			t.Errorf("student id %q: unexpected error %v", c.raw, err)
			continue
		}
		if row.StudentID != c.want {
			t.Errorf("student id %q -> %q, want %q", c.raw, row.StudentID, c.want)
		}
	}

	// 拒绝：7 位非 0 开头、长度 6/8/9/11、字母、非 22 前缀、第 6 位非 0。
	for _, raw := range []string{"1256853", "256853", "02568531", "025685312", "22025068531", "02568a3", "2302506853", "2202516853"} {
		_, err := ValidateRosterRow(2, raw, "张三", "", "", "软件工程251", nil)
		if err == nil {
			t.Errorf("student id %q accepted, want rejection", raw)
			continue
		}
		if code, ok := CodeOf(err); !ok || code != CodeUnprocessable {
			t.Errorf("student id %q code = %q/%v, want UNPROCESSABLE (row errors are 422)", raw, code, ok)
		}
		if !strings.Contains(err.Error(), "第 2 行") {
			t.Errorf("student id %q error must carry the row number: %v", raw, err)
		}
	}
}

func TestQARosterRowRequiredFields(t *testing.T) {
	long := strings.Repeat("名", 65)
	classLong := strings.Repeat("班", 129)
	cases := []struct{ name, student, nameCell, class string }{
		{"blank name", "2202506853", "  ", "软件工程251"},
		{"name too long", "2202506853", long, "软件工程251"},
		{"blank class", "2202506853", "张三", "  "},
		{"class too long", "2202506853", "张三", classLong},
	}
	for _, c := range cases {
		_, err := ValidateRosterRow(7, c.student, c.nameCell, "信息", "计科", c.class, nil)
		if err == nil {
			t.Errorf("%s accepted, want 422", c.name)
			continue
		}
		if code, ok := CodeOf(err); !ok || code != CodeUnprocessable {
			t.Errorf("%s code = %q/%v, want UNPROCESSABLE", c.name, code, ok)
		}
		if !strings.Contains(err.Error(), "第 7 行") {
			t.Errorf("%s must mention the row: %v", c.name, err)
		}
	}

	// 学院/专业可空（08 §2.4-2：空值不覆盖，且允许为空）。
	row, err := ValidateRosterRow(2, "2202506853", "张三", "", "", "软件工程251", nil)
	if err != nil || row.College != "" || row.Major != "" {
		t.Fatalf("blank college/major must be allowed: row=%+v err=%v", row, err)
	}
	// 学院/专业超 128 字 → 行错误 422。
	if _, err := ValidateRosterRow(2, "2202506853", "张三", strings.Repeat("院", 129), "", "软件工程251", nil); err == nil {
		t.Fatal("college >128 accepted")
	}
}

func TestQARosterSizeAndDuplicates(t *testing.T) {
	if err := CheckRosterSize(10, 2000); err != nil {
		t.Fatalf("2000 rows must be accepted: %v", err)
	}
	if err := CheckRosterSize(10, 2001); err == nil {
		t.Fatal("2001 rows must be rejected")
	} else if code, ok := CodeOf(err); !ok || code != CodeUnprocessable {
		t.Fatalf("2001 rows code = %q/%v, want UNPROCESSABLE", code, ok)
	}
	if err := CheckRosterSize(0, 1); err == nil {
		t.Fatal("empty file must be rejected")
	} else if code, ok := CodeOf(err); !ok || code != CodeInvalidArgument {
		t.Fatalf("empty file code = %q/%v, want INVALID_ARGUMENT", code, ok)
	}
	if err := CheckRosterSize(MaxRosterFileBytes+1, 1); err == nil {
		t.Fatal(">5MiB must be rejected")
	}

	dups := []RosterRow{
		{StudentID: "2202506853", RowNo: 2},
		{StudentID: "2202506854", RowNo: 3},
		{StudentID: "2202506853", RowNo: 5},
	}
	err := CheckDuplicateStudentIDs(dups)
	if err == nil {
		t.Fatal("duplicate student ids accepted")
	}
	if code, ok := CodeOf(err); !ok || code != CodeUnprocessable {
		t.Fatalf("duplicate code = %q/%v, want UNPROCESSABLE", code, ok)
	}
	msg := err.Error()
	for _, want := range []string{"第 2 行", "第 5 行", "2202506853"} {
		if !strings.Contains(msg, want) {
			t.Errorf("duplicate error %q missing %q", msg, want)
		}
	}
}

func TestQARosterSourceDefaultsAndRejects(t *testing.T) {
	if got, err := ValidateRosterSource(""); err != nil || got != RosterSourceTemplate {
		t.Fatalf("empty source = %q/%v, want TEMPLATE default", got, err)
	}
	for _, raw := range []string{"template", " JWC "} {
		if _, err := ValidateRosterSource(raw); err != nil {
			t.Errorf("source %q must be accepted case/space-insensitively: %v", raw, err)
		}
	}
	if _, err := ValidateRosterSource("OTHER"); err == nil {
		t.Fatal("source OTHER accepted")
	} else if code, ok := CodeOf(err); !ok || code != CodeInvalidArgument {
		t.Fatalf("source OTHER code = %q/%v, want INVALID_ARGUMENT", code, ok)
	}
	if _, err := ValidateRosterKind("x"); err == nil {
		t.Fatal("kind x accepted")
	}
}

func TestQAClassGovernanceRules(t *testing.T) {
	// 归档：students/memberships 任一有引用 → 409 FAILED_PRECONDITION（08 §2.5-2）。
	for _, refs := range []ClassRefs{{Students: 1}, {Members: 1}, {Students: 1, Members: 1}} {
		if err := CheckArchiveRefs(refs); err == nil {
			t.Errorf("archive with refs %+v accepted", refs)
		} else if code, ok := CodeOf(err); !ok || code != CodeFailedPrecondition {
			t.Errorf("archive refs %+v code = %q/%v, want FAILED_PRECONDITION", refs, code, ok)
		}
	}
	if err := CheckArchiveRefs(ClassRefs{}); err != nil {
		t.Fatalf("empty class must be archivable: %v", err)
	}

	active := Class{ID: "a", Type: ClassTypeAdmin, Status: ClassStatusActive}
	active2 := Class{ID: "b", Type: ClassTypeAdmin, Status: ClassStatusActive}
	elective := Class{ID: "c", Type: ClassTypeElective, Status: ClassStatusActive}
	archived := Class{ID: "d", Type: ClassTypeAdmin, Status: ClassStatusArchived}

	if err := CheckMerge(active, active2); err != nil {
		t.Fatalf("valid merge rejected: %v", err)
	}
	bad := []struct {
		name   string
		source Class
		target Class
	}{
		{"same id", active, active},
		{"type mismatch", active, elective},
		{"source archived", archived, active2},
		{"target archived", active, archived},
	}
	for _, c := range bad {
		if err := CheckMerge(c.source, c.target); err == nil {
			t.Errorf("%s merge accepted", c.name)
		} else if code, ok := CodeOf(err); !ok || code != CodeFailedPrecondition {
			t.Errorf("%s code = %q/%v, want FAILED_PRECONDITION (Q6)", c.name, code, ok)
		}
	}
}
