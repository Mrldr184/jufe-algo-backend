//go:build integration

package repo_test

// L3: 同步作业的姓名/用户名候选解析（IAM 跨域读口底层 SQL）。
// 真 PostgreSQL 验证大小写不敏感、包含匹配、通配符按字面、软删排除与 limit。
// Run: go test -tags=integration ./internal/iam/internal/repo/ -run Integration

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/iam/internal/repo"
	"jufe-algo/test/testutil"
)

func TestIntegrationSearchUsersByNameOrUsername(t *testing.T) {
	_ = testutil.RequirePostgres(t, "IAM search users by name/username")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool := integrationPool(t, ctx)
	defer pool.Close()

	alice := seedKeywordUser(t, ctx, pool, keywordUser{Username: "alice_01", Name: "张三"})
	_ = seedKeywordUser(t, ctx, pool, keywordUser{Username: "bob_02", Name: "李四"})
	charlie := seedKeywordUser(t, ctx, pool, keywordUser{Username: "charlie_03", Name: "张伟"})
	percent := seedKeywordUser(t, ctx, pool, keywordUser{Username: "pct_04", Name: "100%达标"})
	_ = seedKeywordUser(t, ctx, pool, keywordUser{Username: "pct_05", Name: "100X达标"})
	deleted := seedKeywordUser(t, ctx, pool, keywordUser{Username: "gone_06", Name: "张三已删"})
	if _, err := pool.Exec(ctx, "UPDATE iam.users SET deleted_at = now() WHERE id = $1", deleted); err != nil {
		t.Fatalf("soft delete seed user: %v", err)
	}
	users := repo.NewUserRepo(pool)
	reader := app.NewReader(users)

	search := func(keyword string, limit int) []app.UserSummary {
		t.Helper()
		rows, err := reader.SearchUsers(ctx, keyword, limit)
		if err != nil {
			t.Fatalf("SearchUsers(%q): %v", keyword, err)
		}
		return rows
	}
	idsOf := func(rows []app.UserSummary) map[string]bool {
		out := make(map[string]bool, len(rows))
		for _, row := range rows {
			out[row.ID] = true
		}
		return out
	}

	// Chinese name partial match, case-insensitive username match, deleted excluded.
	zhang := search("张", 20)
	if len(zhang) != 2 || !idsOf(zhang)[alice] || !idsOf(zhang)[charlie] {
		t.Fatalf("keyword 张 = %+v, want alice + charlie (deleted excluded)", zhang)
	}
	if len(zhang) > 0 && (zhang[0].Username != "alice_01" || zhang[0].Name != "张三") {
		t.Fatalf("first match = %+v, want public summary alice_01/张三 ordered by username", zhang[0])
	}
	if got := search("ALI", 20); len(got) != 1 || got[0].ID != alice {
		t.Fatalf("keyword ALI = %+v, want alice (case-insensitive username)", got)
	}
	if got := search("  李四  ", 20); len(got) != 1 || got[0].Name != "李四" {
		t.Fatalf("keyword 李四 = %+v, want bob", got)
	}
	// LIKE wildcards are literal: % must not match 100X达标.
	if got := search("100%", 20); len(got) != 1 || got[0].ID != percent {
		t.Fatalf("keyword 100%% = %+v, want only %s", got, percent)
	}
	// limit bounds the candidate set (callers pass max+1 to detect overflow).
	if got := search("张", 1); len(got) != 1 {
		t.Fatalf("limit=1 returned %d rows, want 1", len(got))
	}
	if got := search("no-such-user", 20); len(got) != 0 {
		t.Fatalf("unknown keyword = %+v, want empty", got)
	}
}
