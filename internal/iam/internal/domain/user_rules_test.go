package domain

import (
	"errors"
	"testing"

	"jufe-algo/internal/platform/problem"
)

func TestValidRoleStatus(t *testing.T) {
	for _, role := range []string{RoleStudent, RoleAssistant, RoleAdmin, RoleTeacher} {
		if !ValidRole(role) {
			t.Fatalf("ValidRole(%q) = false", role)
		}
	}
	for _, bad := range []string{"", "student", "ROOT", "ADMIN "} {
		if ValidRole(bad) {
			t.Fatalf("ValidRole(%q) = true, want false", bad)
		}
	}
	for _, status := range []string{StatusActive, StatusLeft, StatusGraduated, StatusDisabled} {
		if !ValidStatus(status) {
			t.Fatalf("ValidStatus(%q) = false", status)
		}
	}
	for _, bad := range []string{"", "active", "DELETED"} {
		if ValidStatus(bad) {
			t.Fatalf("ValidStatus(%q) = true, want false", bad)
		}
	}
}

func TestValidateUsername(t *testing.T) {
	cases := map[string]bool{
		"abc":                               true,
		"abc_123":                           true,
		"ABCdef09_":                         true,
		"ab":                                false,
		"a b":                               false,
		"用户名":                               false,
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": false, // 33 chars
		"":                                  false,
	}
	for input, want := range cases {
		got := ValidateUsername(input) == nil
		if got != want {
			t.Fatalf("ValidateUsername(%q) ok=%v want=%v", input, got, want)
		}
	}
}

func TestValidateName(t *testing.T) {
	if err := ValidateName("  张三  "); err != nil {
		t.Fatalf("trimmed 2-char name rejected: %v", err)
	}
	if err := ValidateName("   "); err == nil {
		t.Fatal("blank name accepted")
	}
	long := make([]rune, 65)
	for i := range long {
		long[i] = 'a'
	}
	if err := ValidateName(string(long)); err == nil {
		t.Fatal("65-rune name accepted")
	}
}

func TestCheckAdminTargetRules(t *testing.T) {
	cases := []struct {
		name       string
		actorID    string
		actorRole  string
		targetID   string
		targetRole string
		wantErr    error
	}{
		{"admin edits student", "a1", RoleAdmin, "u1", RoleStudent, nil},
		{"admin edits teacher", "a1", RoleAdmin, "u1", RoleTeacher, nil},
		{"self edit blocked", "a1", RoleAdmin, "a1", RoleAdmin, ErrCannotModifySelf},
		{"other admin blocked", "a1", RoleAdmin, "a2", RoleAdmin, ErrCannotModifyAdmin},
		{"non admin blocked", "u1", RoleStudent, "u2", RoleStudent, ErrForbidden},
	}
	for _, tc := range cases {
		err := CheckAdminTargetRules(tc.actorID, tc.actorRole, tc.targetID, tc.targetRole)
		if !errors.Is(err, tc.wantErr) {
			t.Fatalf("%s: err=%v want=%v", tc.name, err, tc.wantErr)
		}
	}
}

func TestCheckStudentIDUnchanged(t *testing.T) {
	current := "2202506853"
	other := "2202506854"
	cases := []struct {
		name      string
		current   *string
		requested *string
		wantErr   error
	}{
		{"absent field ok", &current, nil, nil},
		{"same value ok", &current, &current, nil},
		{"changed value 422", &current, &other, ErrStudentIDImmutable},
		{"set where none existed 422", nil, &other, ErrStudentIDImmutable},
	}
	for _, tc := range cases {
		if err := CheckStudentIDUnchanged(tc.current, tc.requested); !errors.Is(err, tc.wantErr) {
			t.Fatalf("%s: err=%v want=%v", tc.name, err, tc.wantErr)
		}
	}
}

func TestErrorCodes(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code string
	}{
		{"forbidden", ErrForbidden, problem.PermissionDenied},
		{"self", ErrCannotModifySelf, problem.PermissionDenied},
		{"admin", ErrCannotModifyAdmin, problem.PermissionDenied},
		{"student id", ErrStudentIDImmutable, problem.Unprocessable},
		{"username taken", ErrUsernameTaken, problem.AlreadyExists},
	}
	for _, tc := range cases {
		var perr *problem.Error
		if !errors.As(tc.err, &perr) {
			t.Fatalf("%s: not a problem.Error: %v", tc.name, tc.err)
		}
		if perr.Code != tc.code {
			t.Fatalf("%s: code=%s want=%s", tc.name, perr.Code, tc.code)
		}
	}
}
