package domain_test

import (
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/oji/internal/domain"
)

func overviewAccount(username string) *domain.AccountSummary {
	return &domain.AccountSummary{ID: "acc-1", Username: username, BoundAt: overviewNow.Add(-time.Hour)}
}

func overviewPluginAuth(platform, account string) domain.PluginAuthorization {
	expires := overviewNow.Add(24 * time.Hour)
	return domain.PluginAuthorization{
		ID: "auth-live", Platform: platform, Status: domain.AuthStatusActive,
		ExpiresAt: &expires, CreatedAt: overviewNow.Add(-time.Hour), Account: account,
	}
}

// TestProjectOverviewPublicAccount locks public_account: same source and same
// handle rule as oj_accounts, while bound/binding_state/account keep their meaning.
func TestProjectOverviewPublicAccount(t *testing.T) {
	now := overviewNow
	expiredAt := now.Add(-1)
	expired := domain.PluginAuthorization{
		ID: "auth-expired", Platform: "LUOGU", Status: domain.AuthStatusActive,
		ExpiresAt: &expiredAt, Account: "123456",
	}

	t.Run("server valid handle is trimmed and exposed", func(t *testing.T) {
		row := domain.ProjectOverviewPlatform(specFor(t, "CODEFORCES"), domain.OverviewFacts{
			Account: overviewAccount("  Tourist  "),
		}, now)
		if !row.Bound || row.BindingState != domain.BindingBound {
			t.Fatalf("server bound/state = %v/%s, want true/BOUND", row.Bound, row.BindingState)
		}
		if row.Account == nil || row.Account.Username != "  Tourist  " {
			t.Fatalf("account summary = %+v, want raw account row unchanged", row.Account)
		}
		if row.PublicAccount == nil || *row.PublicAccount != "Tourist" {
			t.Fatalf("public_account = %v, want Tourist", row.PublicAccount)
		}
	})

	t.Run("server invalid dirty handle is hidden but still bound", func(t *testing.T) {
		row := domain.ProjectOverviewPlatform(specFor(t, "NOWCODER"), domain.OverviewFacts{
			Account: overviewAccount("nickname"),
		}, now)
		if !row.Bound || row.BindingState != domain.BindingBound || row.Account == nil {
			t.Fatalf("bound/state/account = %v/%s/%v, want true/BOUND/present",
				row.Bound, row.BindingState, row.Account)
		}
		if row.PublicAccount != nil {
			t.Fatalf("public_account = %q, want nil for non-digit NOWCODER", *row.PublicAccount)
		}
	})

	t.Run("plugin valid recorded account is exposed", func(t *testing.T) {
		row := domain.ProjectOverviewPlatform(specFor(t, "LUOGU"), domain.OverviewFacts{
			Authorizations: []domain.PluginAuthorization{overviewPluginAuth("LUOGU", " 123456 ")},
		}, now)
		if !row.Bound || row.BindingState != domain.BindingBound || row.Account != nil || row.Authorization == nil {
			t.Fatalf("plugin row = %+v, want bound without legacy account", row)
		}
		if row.PublicAccount == nil || *row.PublicAccount != "123456" {
			t.Fatalf("public_account = %v, want 123456", row.PublicAccount)
		}
	})

	t.Run("plugin blank or dirty account is hidden but still bound", func(t *testing.T) {
		for _, account := range []string{"", "   ", "12a", strings.Repeat("1", 21), "12 34"} {
			row := domain.ProjectOverviewPlatform(specFor(t, "LUOGU"), domain.OverviewFacts{
				Authorizations: []domain.PluginAuthorization{overviewPluginAuth("LUOGU", account)},
			}, now)
			if !row.Bound || row.BindingState != domain.BindingBound || row.Authorization == nil {
				t.Fatalf("account %q: bound/state/auth = %v/%s/%v, want true/BOUND/present",
					account, row.Bound, row.BindingState, row.Authorization)
			}
			if row.PublicAccount != nil {
				t.Fatalf("account %q: public_account = %q, want nil", account, *row.PublicAccount)
			}
		}
	})

	t.Run("plugin legacy account row is not public_account", func(t *testing.T) {
		row := domain.ProjectOverviewPlatform(specFor(t, "LUOGU"), domain.OverviewFacts{
			Account:        overviewAccount("legacy_luogu"),
			Authorizations: []domain.PluginAuthorization{overviewPluginAuth("LUOGU", "")},
		}, now)
		if row.Account == nil || !row.Bound || row.PublicAccount != nil {
			t.Fatalf("legacy+live row = %+v, want bound legacy account with no public_account", row)
		}
	})

	t.Run("plugin expired authorization hides public_account", func(t *testing.T) {
		row := domain.ProjectOverviewPlatform(specFor(t, "LUOGU"), domain.OverviewFacts{
			Authorizations: []domain.PluginAuthorization{expired},
		}, now)
		if row.Bound || row.BindingState != domain.BindingAuthExpired || row.PublicAccount != nil {
			t.Fatalf("expired row = %+v, want AUTH_EXPIRED with nil public_account", row)
		}
	})

	t.Run("unbound server row has nil public_account", func(t *testing.T) {
		row := domain.ProjectOverviewPlatform(specFor(t, "CODEFORCES"), domain.OverviewFacts{}, now)
		if row.PublicAccount != nil || row.Account != nil || row.Bound {
			t.Fatalf("unbound row = %+v, want nil public_account/account and unbound", row)
		}
	})
}
