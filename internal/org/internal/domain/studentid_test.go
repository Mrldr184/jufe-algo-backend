package domain

import (
	"errors"
	"testing"
)

func TestNormalizeStudentID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "10-digit passes through", in: "2202506853", want: "2202506853"},
		{name: "trims whitespace", in: "  2202506853 ", want: "2202506853"},
		{name: "7-digit to 10", in: "0256853", want: "2202506853"},
		{name: "empty", in: "", wantErr: true},
		{name: "non numeric", in: "22025068a3", wantErr: true},
		{name: "8 digits", in: "22025068", wantErr: true},
		{name: "10-digit wrong prefix", in: "2302506853", wantErr: true},
		{name: "10-digit missing separator", in: "2202566853", wantErr: true},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := NormalizeStudentID(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("NormalizeStudentID(%q) = %q, want error", tc.in, got)
				}
				if code, ok := CodeOf(err); !ok || code != CodeInvalidArgument {
					t.Fatalf("code = %q/%v, want INVALID_ARGUMENT", code, ok)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("NormalizeStudentID(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
			}
		})
	}
}

func TestStudentID7RoundTrip(t *testing.T) {
	t.Parallel()
	got, err := StudentID7("2202506853")
	if err != nil {
		t.Fatalf("StudentID7: %v", err)
	}
	if got != "0256853" {
		t.Fatalf("StudentID7 = %q, want 0256853", got)
	}
	back, err := NormalizeStudentID(got)
	if err != nil || back != "2202506853" {
		t.Fatalf("round trip = %q, %v", back, err)
	}
}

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
	} {
		if err := CheckMerge(tc.src, tc.dst); err == nil {
			t.Fatalf("%s: merge accepted", tc.name)
		}
	}
	if err := CheckArchiveWithMembers(0); err != nil {
		t.Fatalf("empty class should archive: %v", err)
	}
	if err := CheckArchiveWithMembers(2); err == nil {
		t.Fatal("class with members archived")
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
