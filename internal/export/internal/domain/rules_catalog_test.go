package domain_test

import (
	"strings"
	"testing"

	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/ojcatalog"
)

// TestPlatformValidationCoversCatalog proves export validation is the catalogue's
// vocabulary (no private six-platform switch): every catalogue code is accepted in
// any ASCII case and unknown codes are rejected.
func TestPlatformValidationCoversCatalog(t *testing.T) {
	for _, code := range ojcatalog.Codes() {
		normalized, err := domain.NormalizeOptions(false, nil, nil, []string{strings.ToLower(code)})
		if err != nil {
			t.Fatalf("NormalizeOptions(%s): %v", strings.ToLower(code), err)
		}
		if len(normalized.Platforms) != 1 || normalized.Platforms[0] != code {
			t.Fatalf("NormalizeOptions(%s) platforms = %v, want [%s]", code, normalized.Platforms, code)
		}
	}
	for _, invalid := range []string{"OTHER", "LEETCODE2", "CF"} {
		if _, err := domain.NormalizeOptions(false, nil, nil, []string{invalid}); problemStatus(t, err) != 400 {
			t.Fatalf("NormalizeOptions(%q) status != 400", invalid)
		}
	}
}
