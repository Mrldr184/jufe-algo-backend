package domain_test

import (
	"errors"
	"strings"
	"testing"

	"jufe-algo/internal/culture/internal/domain"
)

func TestValidateHonorFields(t *testing.T) {
	t.Parallel()
	if _, err := domain.ValidateContestName("   "); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("blank contest err = %v, want ErrValidation", err)
	}
	if _, err := domain.ValidateContestName(strings.Repeat("赛", domain.MaxContestNameRunes+1)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("oversized contest err = %v, want ErrValidation", err)
	}
	if got, err := domain.ValidateAwardLevel("  国家级一等奖 "); err != nil || got != "国家级一等奖" {
		t.Fatalf("ValidateAwardLevel = %q, %v", got, err)
	}
	if _, err := domain.ValidateAwardLevel(strings.Repeat("x", domain.MaxAwardLevelRunes+1)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("oversized award level err = %v, want ErrValidation", err)
	}
	tooMany := make([]string, domain.MaxHonorMembers+1)
	if _, err := domain.ValidateMemberIDs(tooMany); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("too many members err = %v, want ErrValidation", err)
	}
	if _, err := domain.ValidateMemberIDs([]string{"  "}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("blank member err = %v, want ErrValidation", err)
	}
}

func TestValidateLink(t *testing.T) {
	t.Parallel()
	for _, url := range []string{"https://example.com/a", "http://example.com"} {
		value := url
		got, err := domain.ValidateLink(&value)
		if err != nil || got == nil || *got != url {
			t.Errorf("ValidateLink(%s) = %v, %v", url, got, err)
		}
	}
	for _, url := range []string{"javascript:alert(1)", "ftp://example.com", "not a url", "https://", "  "} {
		value := url
		if _, err := domain.ValidateLink(&value); err != nil && !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ValidateLink(%s) err = %v, want ErrValidation", url, err)
		}
		if url == "  " {
			if got, err := domain.ValidateLink(&value); err != nil || got != nil {
				t.Errorf("blank link = %v, %v, want nil", got, err)
			}
		}
	}
	if got, err := domain.ValidateLink(nil); err != nil || got != nil {
		t.Fatalf("nil link = %v, %v", got, err)
	}
}

func TestCheckHonorReferences(t *testing.T) {
	t.Parallel()
	if err := domain.CheckHonorReferences(true, true); err != nil {
		t.Fatalf("both refs = %v", err)
	}
	for _, pair := range [][2]bool{{false, true}, {true, false}, {false, false}} {
		err := domain.CheckHonorReferences(pair[0], pair[1])
		if !errors.Is(err, domain.ErrUnprocessable) {
			t.Errorf("refs %v err = %v, want ErrUnprocessable", pair, err)
		}
		if code, ok := domain.CodeOf(err); !ok || code != domain.CodeUnprocessable {
			t.Errorf("refs %v code = %q/%v", pair, code, ok)
		}
	}
}
