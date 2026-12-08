package domain_test

// F 组（班级治理）+ E 组（名单领域规则）的独立断言：08 §2.5 / §2.4、07 §3.3。
//
// 放在包旁边是因为 internal/org/internal/domain 受 Go internal 规则保护；本文件仍是
// 外部测试包 domain_test，只调导出符号，不触碰任何生产文件。

import (
	"strings"
	"testing"

	"jufe-algo/internal/org/internal/domain"
)

func activeClass(id, typ, name string) domain.Class {
	return domain.Class{ID: id, Type: typ, Name: name, Status: domain.ClassStatusActive}
}

// TestF02ClassNameAndType 覆盖 08:130「同类型同名大小写不敏感唯一」的前置校验。
func TestF02ClassNameAndType(t *testing.T) {
	for _, raw := range []string{"ADMIN", "admin", " elective "} {
		if _, err := domain.ValidateClassType(raw); err != nil {
			t.Errorf("type %q must be accepted: %v", raw, err)
		}
	}
	for _, raw := range []string{"", "CLASS", "GROUPS"} {
		if _, err := domain.ValidateClassType(raw); err == nil {
			t.Errorf("type %q must be rejected", raw)
		}
	}

	// 名称：trim 后非空，≤128 个 rune（中文字符按 rune 计）。
	if name, err := domain.ValidateClassName("  计算机 2301  "); err != nil || name != "计算机 2301" {
		t.Fatalf("ValidateClassName trim failed: %q %v", name, err)
	}
	if _, err := domain.ValidateClassName(strings.Repeat("班", 128)); err != nil {
		t.Errorf("128-rune name must be accepted: %v", err)
	}
	if _, err := domain.ValidateClassName(strings.Repeat("班", 129)); err == nil {
		t.Errorf("129-rune name must be rejected (07:132 1..128)")
	}
	if _, err := domain.ValidateClassName("   "); err == nil {
		t.Errorf("whitespace-only name must be rejected")
	}
	// 大小写不同的同名：同名判定由 DB 的 lower(name) 部分唯一索引保证；
	// 这里断言校验函数**不**擅自改写大小写（否则会掩盖唯一冲突）。
	if name, _ := domain.ValidateClassName("Class A"); name != "Class A" {
		t.Errorf("ValidateClassName must not lowercase the name, got %q", name)
	}
}

// TestF03ArchiveWithMembers 覆盖 08:131「有成员引用时 409」。
func TestF03ArchiveWithMembers(t *testing.T) {
	if err := domain.CheckArchiveWithMembers(0); err != nil {
		t.Fatalf("archiving an empty class must be allowed: %v", err)
	}
	err := domain.CheckArchiveWithMembers(3)
	if err == nil {
		t.Fatalf("archiving a class with members must fail (08 §2.5 #2)")
	}
	if code, ok := domain.CodeOf(err); !ok || code != "FAILED_PRECONDITION" {
		t.Fatalf("error code = %q, want FAILED_PRECONDITION (409) — got %v", code, err)
	}
	if !strings.Contains(err.Error(), "3") {
		t.Errorf("error should name the member count, got %q", err.Error())
	}
}

// TestF04MergeRules 覆盖 08:132「仅同类型 + 目标 ACTIVE + 重复合并 409」。
func TestF04MergeRules(t *testing.T) {
	adminA := activeClass("c1", domain.ClassTypeAdmin, "A")
	adminB := activeClass("c2", domain.ClassTypeAdmin, "B")
	elective := activeClass("c3", domain.ClassTypeElective, "E")

	// 正例：同类型、目标 ACTIVE、源 != 目标。
	if err := domain.CheckMerge(adminA, adminB); err != nil {
		t.Fatalf("valid merge must be allowed: %v", err)
	}
	// 反例：源==目标。
	if err := domain.CheckMerge(adminA, adminA); err == nil {
		t.Fatalf("merging a class into itself must fail")
	}
	// 反例：跨类型。
	if err := domain.CheckMerge(adminA, elective); err == nil {
		t.Fatalf("cross-type merge must fail (08 §2.5 #3)")
	}
	// 反例：目标已归档。
	archived := domain.Class{ID: "c4", Type: domain.ClassTypeAdmin, Name: "old", Status: domain.ClassStatusArchived}
	if err := domain.CheckMerge(adminA, archived); err == nil {
		t.Fatalf("merge into an archived target must fail")
	}
	// 反例：源已归档（重复合并）。
	if err := domain.CheckMerge(archived, adminA); err == nil {
		t.Fatalf("merging an archived source must fail (重复合并 409)")
	}
}

// TestF03NoPhysicalDelete 覆盖 08:131「删除=归档，不支持物理删除」。
func TestF03NoPhysicalDelete(t *testing.T) {
	err := domain.CheckDelete()
	if err == nil {
		t.Fatalf("physical class deletion must be refused")
	}
	if code, ok := domain.CodeOf(err); !ok || code != "FAILED_PRECONDITION" {
		t.Fatalf("code = %q, want FAILED_PRECONDITION", code)
	}
}

// TestF01RestoreArchivedClass 覆盖 08:130「归档班同名重建时恢复 active」的判定。
func TestF01RestoreArchivedClass(t *testing.T) {
	archived := domain.Class{ID: "c9", Type: domain.ClassTypeAdmin, Name: "A", Status: domain.ClassStatusArchived}
	if !domain.RestoreDecision(&archived) {
		t.Fatalf("an archived same-name class must be restored, not duplicated (08 §2.5 #1)")
	}
	live := activeClass("c10", domain.ClassTypeAdmin, "A")
	if domain.RestoreDecision(&live) {
		t.Fatalf("an ACTIVE same-name class must conflict (409), not be restored")
	}
	if domain.RestoreDecision(nil) {
		t.Fatalf("no existing class means a plain insert")
	}
}

// TestE01RosterKindAndSize 覆盖 08:122「≤5MB、≤2000 行」。
func TestE01RosterKindAndSize(t *testing.T) {
	if _, err := domain.ValidateRosterKind(" admin "); err != nil {
		t.Errorf("kind admin must be accepted: %v", err)
	}
	for _, bad := range []string{"", "CLASS", "students"} {
		if _, err := domain.ValidateRosterKind(bad); err == nil {
			t.Errorf("kind %q must be rejected", bad)
		}
	}

	if err := domain.CheckRosterSize(1, 1); err != nil {
		t.Errorf("minimal roster must pass: %v", err)
	}
	// 边界：恰好 5MB / 恰好 2000 行 必须通过。
	if err := domain.CheckRosterSize(domain.MaxRosterFileBytes, domain.MaxRosterRows); err != nil {
		t.Errorf("exact limits must pass: %v", err)
	}
	// 边界+1 必须拒绝。
	if err := domain.CheckRosterSize(domain.MaxRosterFileBytes+1, 1); err == nil {
		t.Errorf(">5MB must be rejected")
	}
	if err := domain.CheckRosterSize(1, domain.MaxRosterRows+1); err == nil {
		t.Errorf(">2000 rows must be rejected")
	}
	// 空文件 / 0 行。
	if err := domain.CheckRosterSize(0, 1); err == nil {
		t.Errorf("empty file must be rejected")
	}
	if err := domain.CheckRosterSize(1, 0); err == nil {
		t.Errorf("zero rows must be rejected")
	}
}

// TestE03DuplicateStudentIDs 覆盖 08:125「重复学号整批拒绝并给行号」。
func TestE03DuplicateStudentIDs(t *testing.T) {
	unique := []domain.RosterRow{
		{RowNo: 2, StudentID: "2202506853"},
		{RowNo: 3, StudentID: "2202506854"},
	}
	if err := domain.CheckDuplicateStudentIDs(unique); err != nil {
		t.Fatalf("unique rows must pass: %v", err)
	}
	dups := []domain.RosterRow{
		{RowNo: 2, StudentID: "2202506853"},
		{RowNo: 5, StudentID: "2202506853"},
	}
	err := domain.CheckDuplicateStudentIDs(dups)
	if err == nil {
		t.Fatalf("duplicate student ids must reject the whole batch (08 §2.4 #4)")
	}
	// 必须能定位到两行（行号），否则运营无法修表。
	for _, want := range []string{"2", "5", "2202506853"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error must mention %q, got %q", want, err.Error())
		}
	}
}

// TestE05DiffDoesNotInferRemovals 覆盖 08:124「不自动移除」。
func TestE05DiffDoesNotInferRemovals(t *testing.T) {
	previous := map[string]domain.RosterEntry{
		"2202506853": {StudentID: "2202506853", Name: "张三", College: "信息", Major: "计科", ClassName: "A"},
		"2202506854": {StudentID: "2202506854", Name: "李四", College: "信息", Major: "计科", ClassName: "A"},
	}
	// 新文件只含一个学生，且信息未变 -> 只应有 UNCHANGED，没有 REMOVED 概念。
	rows := []domain.RosterRow{{RowNo: 2, StudentID: "2202506853", Name: "张三", College: "信息", Major: "计科", ClassName: "A"}}
	summary := domain.ComputeDiff(rows, previous)
	if summary.Total != 1 || summary.Unchanged != 1 || summary.Added != 0 || summary.Updated != 0 {
		t.Fatalf("diff = %+v, want total=1 unchanged=1 (未出现的学生不得被推断为移除)", summary)
	}
	// 变化检测：只有班级变化 -> UPDATED。
	changed := []domain.RosterRow{{RowNo: 2, StudentID: "2202506853", Name: "张三", College: "信息", Major: "计科", ClassName: "B"}}
	summary = domain.ComputeDiff(changed, previous)
	if summary.Updated != 1 {
		t.Fatalf("changed class must be UPDATED, got %+v", summary)
	}
	// 新增：名单里没有的学号 -> ADDED。
	fresh := []domain.RosterRow{{RowNo: 2, StudentID: "2202509999", Name: "新人", College: "信息", Major: "计科", ClassName: "A"}}
	summary = domain.ComputeDiff(fresh, previous)
	if summary.Added != 1 {
		t.Fatalf("unknown student must be ADDED, got %+v", summary)
	}
}

// TestE07RosterRowNormalizesStudentID 覆盖 08:122+学号规则「7 位归一 10 位」。
func TestE07RosterRowNormalizesStudentID(t *testing.T) {
	row, err := domain.ValidateRosterRow(2, "0256853", "张三", "信息", "计科", "A", map[string]string{"A": "0256853"})
	if err != nil {
		t.Fatalf("7-digit row must be accepted and normalized: %v", err)
	}
	if row.StudentID != "2202506853" {
		t.Fatalf("student id = %q, want canonical 2202506853", row.StudentID)
	}
	// 反例：非 0 开头的 7 位 -> 整行错误（带行号）。
	if _, err := domain.ValidateRosterRow(7, "1256853", "张三", "信息", "计科", "A", nil); err == nil {
		t.Fatalf("7-digit id not starting with 0 must be rejected")
	} else if !strings.Contains(err.Error(), "7") {
		t.Errorf("row error should carry the row number, got %q", err.Error())
	}
	// 反例：空姓名。
	if _, err := domain.ValidateRosterRow(2, "2202506853", "   ", "信息", "计科", "A", nil); err == nil {
		t.Fatalf("empty name must be rejected")
	}
}

// TestB02ClaimResolution 覆盖 08:111-113（名单无→404、姓名不符→422、命中→match）。
func TestB02ClaimResolution(t *testing.T) {
	entries := []domain.ClaimEntry{
		{Kind: domain.RosterKindAdmin, StudentID: "2202506853", Name: "张三", ClassName: "计算机2301"},
		{Kind: domain.RosterKindElective, StudentID: "2202506853", Name: "张三", ClassName: "算法选班"},
	}
	// 正例：两条 kind 都命中 → 两个班级都拿到。
	match, err := domain.ResolveClaim(entries, "2202506853", "张三")
	if err != nil {
		t.Fatalf("claim must resolve: %v", err)
	}
	if match.AdminClass != "计算机2301" || match.ElectiveClass != "算法选班" {
		t.Fatalf("both class names must be resolved per kind, got %+v", match)
	}
	if match.StudentID != "2202506853" {
		t.Fatalf("match must echo the canonical student id, got %q", match.StudentID)
	}
	// 反例：姓名不符 → UNPROCESSABLE(422)。
	if _, err := domain.ResolveClaim(entries, "2202506853", "李四"); err == nil {
		t.Fatalf("name mismatch must fail (08 §2.2 #4 422)")
	} else if code, ok := domain.CodeOf(err); !ok || code != "UNPROCESSABLE" {
		t.Errorf("code = %q, want UNPROCESSABLE", code)
	}
	// 反例：名单无此人 → NOT_FOUND(404)。
	// 契约：entries 是「调用方已按学号过滤后」的记录集合，空集合即"名单无此人"。
	if _, err := domain.ResolveClaim(nil, "2202509999", "张三"); err == nil {
		t.Fatalf("empty entries must be NOT_FOUND")
	} else if code, ok := domain.CodeOf(err); !ok || code != "NOT_FOUND" {
		t.Errorf("code = %q, want NOT_FOUND", code)
	}
	// 观察项（非本次断言）：传入学号不匹配的 entries 时，ResolveClaim 只比对姓名、
	// 不回看 entry.StudentID，因此会返回空班级的 match 而不是报错。当前契约把过滤
	// 责任放在调用方；若未来有调用方忘记预过滤，这里会静默通过 —— 已在结果报告记录。
	// 边界：08:111「精确匹配(trim)」——trim 发生在入口校验（ValidateClaimInput），
	// ResolveClaim 收到的是已归一的值。按真实流水线断言，而不是绕过归一直接喂脏输入。
	canonicalID, trimmedName, err := domain.ValidateClaimInput(" 0256853 ", "  张三  ")
	if err != nil {
		t.Fatalf("ValidateClaimInput must trim and normalize: %v", err)
	}
	if canonicalID != "2202506853" || trimmedName != "张三" {
		t.Fatalf("normalized = (%q,%q), want (2202506853, 张三)", canonicalID, trimmedName)
	}
	if _, err := domain.ResolveClaim(entries, canonicalID, trimmedName); err != nil {
		t.Errorf("normalized claim must resolve: %v", err)
	}
}

// TestB02ClaimRejectsMixedStudentIDs 是 O-1 的回归锁（Lead 已判真缺陷）：
// 若调用方把不同学号的条目混进来，必须 FailedPrecondition 拒绝，**不得**返回任何班级匹配，
// 否则会出现「静默认领到别人班级」。
func TestB02ClaimRejectsMixedStudentIDs(t *testing.T) {
	entries := []domain.ClaimEntry{
		{Kind: domain.RosterKindAdmin, StudentID: "2202506853", Name: "张三", ClassName: "计算机2301"},
		{Kind: domain.RosterKindElective, StudentID: "2202509999", Name: "张三", ClassName: "别人班"},
	}
	match, err := domain.ResolveClaim(entries, "2202506853", "张三")
	if err == nil {
		t.Fatalf("mixed student ids must be rejected, got match %+v", match)
	}
	if code, ok := domain.CodeOf(err); !ok || code != "FAILED_PRECONDITION" {
		t.Fatalf("code = %q, want FAILED_PRECONDITION (调用方违反前置条件)", code)
	}
	// 关键：绝不能带着部分班级返回（那正是"认领到别人班级"的事故形态）。
	if match.AdminClass != "" || match.ElectiveClass != "" || match.StudentID != "" {
		t.Fatalf("rejected claim must not carry any class match, got %+v", match)
	}

	// 反向确认：学号一致的条目仍然正常解析（避免修过头）。
	consistent := []domain.ClaimEntry{
		{Kind: domain.RosterKindAdmin, StudentID: "2202506853", Name: "张三", ClassName: "计算机2301"},
		{Kind: domain.RosterKindElective, StudentID: "2202506853", Name: "张三", ClassName: "算法选班"},
	}
	ok, err := domain.ResolveClaim(consistent, "2202506853", "张三")
	if err != nil {
		t.Fatalf("consistent entries must resolve: %v", err)
	}
	if ok.AdminClass != "计算机2301" || ok.ElectiveClass != "算法选班" {
		t.Fatalf("resolved classes = %+v", ok)
	}
}

// TestB02ClaimTrimsInputName 是 O-2 的回归锁：入参姓名的首尾空白（含全角空格 U+3000）
// 必须被容忍，与名单条目匹配成功。
func TestB02ClaimTrimsInputName(t *testing.T) {
	entries := []domain.ClaimEntry{
		{Kind: domain.RosterKindAdmin, StudentID: "2202506853", Name: "张三", ClassName: "计算机2301"},
	}
	for _, name := range []string{"  张三  ", "\u3000张三\u3000", " \u3000张三 "} {
		match, err := domain.ResolveClaim(entries, "2202506853", name)
		if err != nil {
			t.Errorf("padded name %q must match after trim (O-2): %v", name, err)
			continue
		}
		if match.AdminClass != "计算机2301" {
			t.Errorf("padded name %q resolved class = %q", name, match.AdminClass)
		}
	}
	// 内部空白不是首尾空白：仍然不匹配（不得过度宽容）。
	if _, err := domain.ResolveClaim(entries, "2202506853", "张 三"); err == nil {
		t.Fatalf("internal whitespace must still fail (422)")
	}
}

// TestB02ClaimErrorRegression 回归：姓名不符仍 422、entries 为空仍 404。
func TestB02ClaimErrorRegression(t *testing.T) {
	entries := []domain.ClaimEntry{
		{Kind: domain.RosterKindAdmin, StudentID: "2202506853", Name: "张三", ClassName: "计算机2301"},
	}
	if _, err := domain.ResolveClaim(entries, "2202506853", "李四"); err == nil {
		t.Fatalf("name mismatch must fail")
	} else if code, ok := domain.CodeOf(err); !ok || code != "UNPROCESSABLE" {
		t.Fatalf("name mismatch code = %q, want UNPROCESSABLE", code)
	}
	if _, err := domain.ResolveClaim(nil, "2202506853", "张三"); err == nil {
		t.Fatalf("empty entries must fail")
	} else if code, ok := domain.CodeOf(err); !ok || code != "NOT_FOUND" {
		t.Fatalf("empty entries code = %q, want NOT_FOUND", code)
	}
}

// TestB05ClaimInputValidation 覆盖 08:113「400 INVALID_ARGUMENT」的输入面。
func TestB05ClaimInputValidation(t *testing.T) {
	if _, _, err := domain.ValidateClaimInput("0256853", "张三"); err != nil {
		t.Fatalf("7-digit input must be accepted after normalization: %v", err)
	}
	for _, tc := range []struct{ id, name string }{
		{"1256853", "张三"},    // 7 位不以 0 开头
		{"", "张三"},           // 空学号
		{"2202506853", ""},   // 空姓名
		{"2202506853", "  "}, // 空白姓名
	} {
		if _, _, err := domain.ValidateClaimInput(tc.id, tc.name); err == nil {
			t.Errorf("ValidateClaimInput(%q,%q) must fail (400)", tc.id, tc.name)
		}
	}
}
