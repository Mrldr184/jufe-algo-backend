package domain

import (
	"errors"
	"testing"
)

func TestClassValidation(t *testing.T) {
	t.Parallel()
	if _, err := ValidateClassType("admin"); err != nil {
		t.Fatalf("lowercase type should normalize: %v", err)
	}
	if _, err := ValidateClassType("OTHER"); err == nil {
		t.Fatal("unknown type accepted")
	}
	if name, err := ValidateClassName("  软件工程251  "); err != nil || name != "软件工程251" {
		t.Fatalf("name = %q, %v", name, err)
	}
	if _, err := ValidateClassName("   "); err == nil {
		t.Fatal("blank name accepted")
	}
	long := make([]rune, 129)
	for i := range long {
		long[i] = 'a'
	}
	if _, err := ValidateClassName(string(long)); err == nil {
		t.Fatal("129-rune name accepted")
	}
}

func TestMergeAndArchiveRules(t *testing.T) {
	t.Parallel()
	admin := Class{ID: "a", Type: ClassTypeAdmin, Status: ClassStatusActive}
	admin2 := Class{ID: "b", Type: ClassTypeAdmin, Status: ClassStatusActive}
	elective := Class{ID: "c", Type: ClassTypeElective, Status: ClassStatusActive}
	archived := Class{ID: "d", Type: ClassTypeAdmin, Status: ClassStatusArchived}

	if err := CheckMerge(admin, admin2); err != nil {
		t.Fatalf("valid merge rejected: %v", err)
	}
	for _, tc := range []struct {
		name string
		src  Class
		dst  Class
	}{
		{"self merge", admin, admin},
		{"type mismatch", admin, elective},
		{"archived target", admin, archived},
		{"archived source", archived, admin},
	} {
		if err := CheckMerge(tc.src, tc.dst); err == nil {
			t.Fatalf("%s: merge accepted", tc.name)
		}
	}
	if err := CheckArchiveRefs(ClassRefs{}); err != nil {
		t.Fatalf("empty class should archive: %v", err)
	}
	// 未认领学生也算引用：只统计 memberships 会放过「归档后无法认领」的班级。
	if err := CheckArchiveRefs(ClassRefs{Students: 2}); err == nil {
		t.Fatal("class with roster students archived")
	}
	if err := CheckArchiveRefs(ClassRefs{Members: 1}); err == nil {
		t.Fatal("class with claimed members archived")
	}
	if RestoreDecision(&archived) != true || RestoreDecision(&admin) != false || RestoreDecision(nil) != false {
		t.Fatal("RestoreDecision wrong")
	}
	if code, ok := CodeOf(CheckDelete()); !ok || code != CodeFailedPrecondition {
		t.Fatalf("CheckDelete code = %q/%v", code, ok)
	}
	if _, ok := CodeOf(errors.New("plain")); ok {
		t.Fatal("plain error reported as domain error")
	}
}
