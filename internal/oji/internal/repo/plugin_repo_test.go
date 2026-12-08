package repo

// P0 回归：pluginFromRow 必须映射 Challenge / CodeHash / ClaimCodeHash。
// 漏掉 Challenge 会让 token 交换的 PKCE 校验恒失败（合法 code + 正确 verifier → 422）。

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"jufe-algo/internal/oji/app"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
)

func testText(value string) pgtype.Text {
	return pgtype.Text{String: value, Valid: true}
}

func testStringPtr(value string) *string { return &value }

func TestPluginFromRowMapsCredentialFields(t *testing.T) {
	id, userID := uuid.New(), uuid.New()
	now := time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC)
	row := ojirepo.OjPluginAuthorization{
		ID: id, UserID: userID, Platform: "LUOGU", Status: "PENDING", Scope: "oj.sync",
		TokenHash:       testText("token-hash"),
		CodeHash:        testText("code-hash"),
		ClaimCodeHash:   testText("claim-hash"),
		Challenge:       testText("pkce-challenge"),
		ChallengeMethod: "S256",
		ClientKind:      testText("userscript"),
		ClientVersion:   testText("0.1.5"),
		RiskVersion:     testText("2026-12-04-v1"),
		CodeExpiresAt:   &now, ClaimedAt: &now, ConsumedAt: &now,
		ExpiresAt: &now, RevokedAt: &now, LastUsedAt: &now, CreatedAt: now,
	}

	got := pluginFromRow(row)
	want := app.PluginAuthorization{
		ID: id.String(), UserID: userID.String(), Platform: "LUOGU", Status: "PENDING", Scope: "oj.sync",
		CodeHash: "code-hash", ClaimCodeHash: "claim-hash", Challenge: "pkce-challenge",
		ClientKind: testStringPtr("userscript"), ClientVersion: testStringPtr("0.1.5"),
		RiskVersion:   testStringPtr("2026-12-04-v1"),
		CodeExpiresAt: &now, ClaimedAt: &now, ConsumedAt: &now,
		ExpiresAt: &now, RevokedAt: &now, LastUsedAt: &now, CreatedAt: now,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pluginFromRow = %+v\nwant %+v", got, want)
	}

	// NULL 列折叠为空串，但仍必须是“已映射”的零值而不是 panic。
	row.CodeHash, row.ClaimCodeHash, row.Challenge = pgtype.Text{}, pgtype.Text{}, pgtype.Text{}
	got = pluginFromRow(row)
	if got.CodeHash != "" || got.ClaimCodeHash != "" || got.Challenge != "" {
		t.Fatalf("NULL credential columns = %q/%q/%q，want empty strings",
			got.CodeHash, got.ClaimCodeHash, got.Challenge)
	}
}
