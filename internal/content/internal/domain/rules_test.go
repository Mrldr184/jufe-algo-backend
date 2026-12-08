package domain

import (
	"errors"
	"testing"
)

// requireCode asserts that err is a *domain.Error with the wanted code.
func requireCode(t *testing.T, err error, want Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected a *domain.Error with code %s, got nil", want)
	}
	var ruleErr *Error
	if !errors.As(err, &ruleErr) {
		t.Fatalf("expected *domain.Error, got %T (%v)", err, err)
	}
	if ruleErr.Code != want {
		t.Fatalf("code = %s, want %s", ruleErr.Code, want)
	}
	if ruleErr.Message == "" {
		t.Fatal("rule error must carry a user-facing message")
	}
}
