package domain_test

import (
	"errors"
	"strings"
	"testing"

	"jufe-algo/internal/culture/internal/domain"
)

func TestCheckReviewTransition(t *testing.T) {
	t.Parallel()
	allowed := [][2]string{
		{domain.StatusDraft, domain.StatusPending},
		{domain.StatusDraft, domain.StatusPublished},
		{domain.StatusPending, domain.StatusPublished},
		{domain.StatusPending, domain.StatusRejected},
		{domain.StatusRejected, domain.StatusPending},
		{domain.StatusPublished, domain.StatusArchived},
	}
	for _, pair := range allowed {
		if err := domain.CheckReviewTransition(pair[0], pair[1]); err != nil {
			t.Errorf("%s -> %s rejected: %v", pair[0], pair[1], err)
		}
	}
	denied := [][2]string{
		{domain.StatusDraft, domain.StatusRejected},
		{domain.StatusDraft, domain.StatusArchived},
		{domain.StatusPublished, domain.StatusPending},
		{domain.StatusPublished, domain.StatusRejected},
		{domain.StatusRejected, domain.StatusPublished},
		{domain.StatusArchived, domain.StatusPublished},
		{domain.StatusPublished, domain.StatusPublished},
		{domain.StatusPending, domain.StatusPending},
	}
	for _, pair := range denied {
		err := domain.CheckReviewTransition(pair[0], pair[1])
		if !errors.Is(err, domain.ErrInvalidTransition) {
			t.Errorf("%s -> %s err = %v, want ErrInvalidTransition", pair[0], pair[1], err)
		}
		if code, ok := domain.CodeOf(err); !ok || code != domain.CodeFailedPrecondition {
			t.Errorf("%s -> %s code = %q/%v, want FAILED_PRECONDITION", pair[0], pair[1], code, ok)
		}
	}
}

func TestCheckArchive(t *testing.T) {
	t.Parallel()
	for _, status := range []string{domain.StatusPublished, domain.StatusArchived} {
		if err := domain.CheckArchive(status); err != nil {
			t.Errorf("CheckArchive(%s) = %v, want nil", status, err)
		}
	}
	for _, status := range []string{domain.StatusDraft, domain.StatusPending, domain.StatusRejected} {
		if err := domain.CheckArchive(status); !errors.Is(err, domain.ErrInvalidTransition) {
			t.Errorf("CheckArchive(%s) = %v, want ErrInvalidTransition", status, err)
		}
	}
}

func TestCheckContentEditable(t *testing.T) {
	t.Parallel()
	for _, status := range []string{domain.StatusDraft, domain.StatusPending,
		domain.StatusPublished, domain.StatusRejected} {
		if err := domain.CheckContentEditable(status); err != nil {
			t.Errorf("CheckContentEditable(%s) = %v, want nil", status, err)
		}
	}
	if err := domain.CheckContentEditable(domain.StatusArchived); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("archived edit err = %v, want ErrInvalidTransition", err)
	}
}

func TestCheckPatchCombination(t *testing.T) {
	t.Parallel()
	if err := domain.CheckPatchCombination(true, true); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("status+content err = %v, want ErrValidation", err)
	}
	for _, pair := range [][2]bool{{true, false}, {false, true}, {false, false}} {
		if err := domain.CheckPatchCombination(pair[0], pair[1]); err != nil {
			t.Errorf("combination %v = %v, want nil", pair, err)
		}
	}
}

func TestReviewReason(t *testing.T) {
	t.Parallel()
	if _, err := domain.ReviewReason(domain.StatusRejected, nil); !errors.Is(err, domain.ErrRejectReasonRequired) {
		t.Fatalf("REJECTED without reason err = %v, want ErrRejectReasonRequired", err)
	}
	blank := "   "
	if _, err := domain.ReviewReason(domain.StatusRejected, &blank); !errors.Is(err, domain.ErrRejectReasonRequired) {
		t.Fatalf("REJECTED with blank reason err = %v, want ErrRejectReasonRequired", err)
	}
	reason := " 内容需补充 "
	got, err := domain.ReviewReason(domain.StatusRejected, &reason)
	if err != nil || got == nil || *got != "内容需补充" {
		t.Fatalf("ReviewReason(REJECTED) = %v, %v", got, err)
	}
	if _, err := domain.ReviewReason(domain.StatusPublished, &reason); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("PUBLISHED with reason err = %v, want ErrValidation", err)
	}
	if _, err := domain.ReviewReason(domain.StatusPublished, nil); err != nil {
		t.Fatalf("PUBLISHED without reason err = %v, want nil", err)
	}
}

func TestValidateTitle(t *testing.T) {
	t.Parallel()
	if _, err := domain.ValidateTitle("   "); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("blank title err = %v, want ErrValidation", err)
	}
	if _, err := domain.ValidateTitle(strings.Repeat("字", domain.MaxTitleRunes+1)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("oversized title err = %v, want ErrValidation", err)
	}
	got, err := domain.ValidateTitle("  标题  ")
	if err != nil || got != "标题" {
		t.Fatalf("ValidateTitle = %q, %v", got, err)
	}
}

func TestValidateSummaryAndContent(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", domain.MaxSummaryRunes+1)
	if _, err := domain.ValidateSummary(&long); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("oversized summary err = %v, want ErrValidation", err)
	}
	blank := "   "
	if got, err := domain.ValidateSummary(&blank); err != nil || got != nil {
		t.Fatalf("blank summary = %v, %v, want nil", got, err)
	}
	if _, err := domain.ValidateContentMD(strings.Repeat("x", domain.MaxContentRunes+1)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("oversized content err = %v, want ErrValidation", err)
	}
}

func TestValidateTags(t *testing.T) {
	t.Parallel()
	tooMany := make([]string, domain.MaxTags+1)
	if _, err := domain.ValidateTags(tooMany); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("too many tags err = %v, want ErrValidation", err)
	}
	if _, err := domain.ValidateTags([]string{strings.Repeat("x", domain.MaxTagRunes+1)}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("oversized tag err = %v, want ErrValidation", err)
	}
	got, err := domain.ValidateTags([]string{"Go", "算法"})
	if err != nil || len(got) != 2 || got[0] != "Go" || got[1] != "算法" {
		t.Fatalf("ValidateTags = %v, %v", got, err)
	}
}

func TestValidateCategoryAndListFilters(t *testing.T) {
	t.Parallel()
	for _, category := range []string{domain.CategoryNews, domain.CategoryNote,
		domain.CategoryGallery, domain.CategoryHonor, domain.CategoryClub} {
		if _, err := domain.ValidateCategory(category); err != nil {
			t.Errorf("ValidateCategory(%s) = %v", category, err)
		}
	}
	if _, err := domain.ValidateCategory("BLOG"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("unknown category err = %v, want ErrValidation", err)
	}
	if _, err := domain.ValidateListCategory(domain.CategoryHonor); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("HONOR list err = %v, want ErrInvalidArgument", err)
	}
	if _, err := domain.ValidateListCategory("BLOG"); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("unknown list category err = %v, want ErrInvalidArgument", err)
	}
	if _, err := domain.ValidateListStatus(domain.StatusDraft); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("DRAFT list err = %v, want ErrInvalidArgument", err)
	}
	if _, err := domain.ValidateReviewTarget(domain.StatusArchived); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("archived review target err = %v, want ErrValidation", err)
	}
}

func TestCheckViewable(t *testing.T) {
	t.Parallel()
	author := "author"
	other := "other"
	pending := domain.Article{Status: domain.StatusPending, AuthorID: author}
	if err := domain.CheckViewable(pending, author, false); err != nil {
		t.Fatalf("author view = %v", err)
	}
	if err := domain.CheckViewable(pending, other, true); err != nil {
		t.Fatalf("staff view = %v", err)
	}
	if err := domain.CheckViewable(pending, other, false); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("other view err = %v, want ErrNotFound", err)
	}
	published := domain.Article{Status: domain.StatusPublished, AuthorID: author}
	if err := domain.CheckViewable(published, other, false); err != nil {
		t.Fatalf("published view = %v", err)
	}
}

func TestCheckInteractableAndPin(t *testing.T) {
	t.Parallel()
	if err := domain.CheckInteractable(domain.StatusPublished); err != nil {
		t.Fatalf("published interact = %v", err)
	}
	if err := domain.CheckInteractable(domain.StatusPending); !errors.Is(err, domain.ErrOnlyPublished) {
		t.Fatalf("pending interact err = %v, want ErrOnlyPublished", err)
	}
	if err := domain.CheckPinTarget(domain.StatusPublished); err != nil {
		t.Fatalf("published pin = %v", err)
	}
	if err := domain.CheckPinTarget(domain.StatusPending); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("pending pin err = %v, want ErrInvalidTransition", err)
	}
	if err := domain.CheckPinLimit(domain.MaxPinnedArticles, false); !errors.Is(err, domain.ErrPinnedLimit) {
		t.Fatalf("pin at limit err = %v, want ErrPinnedLimit", err)
	}
	if err := domain.CheckPinLimit(domain.MaxPinnedArticles+5, true); err != nil {
		t.Fatalf("already pinned pin = %v, want nil", err)
	}
}
