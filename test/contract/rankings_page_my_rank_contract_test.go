package contract_test

// L4：排行榜页的 my_rank 契约（与 AC 对比无关，不需要 PostgreSQL）。
//
// my_rank 是必填可空的完整 RankingRow，必须出现在成功响应里；它不是 self 的别名，
// 也不接受额外字段。下面的正例通过 schema，负例证明缺少/类型错/额外字段都会被拒。

import (
	"encoding/json"
	"testing"
)

const rankingRowExample = `{
  "rank": 2,
  "user_id": "0192f0c4-7a3b-7c4d-8e9f-000000000002",
  "username": "bob",
  "name": "鲍勃",
  "role": "STUDENT",
  "class_id": "0192f0c4-7a3b-7c4d-8e9f-0000000000c1",
  "class_name": "软件工程2401",
  "team_id": "0192f0c4-7a3b-7c4d-8e9f-0000000000d1",
  "team_name": "Alpha",
  "score": 19,
  "week_score": 1,
  "last_submit_at": "2026-12-08T02:00:00Z"
}`

const rankingsPageExample = `{
  "items": [` + rankingRowExample + `],
  "scope": "GLOBAL",
  "period": "CAREER",
  "generated_at": "2026-12-08T04:00:00Z",
  "expires_at": "2026-12-08T04:02:00Z",
  "self": "/api/rankings?limit=20&period=CAREER&scope=GLOBAL",
  "first": "/api/rankings?limit=20&period=CAREER&scope=GLOBAL",
  "prev": null,
  "next": null,
  "last": "/api/rankings?limit=20&period=CAREER&scope=GLOBAL",
  "my_rank": ` + rankingRowExample + `
}`

func mutateRankingsPageJSON(t *testing.T, change func(map[string]any)) []byte {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal([]byte(rankingsPageExample), &root); err != nil {
		t.Fatalf("decode rankings page example: %v", err)
	}
	change(root)
	body, err := json.Marshal(root)
	if err != nil {
		t.Fatalf("encode mutated rankings page: %v", err)
	}
	return body
}

func TestRankingsPageMyRankContract(t *testing.T) {
	doc := privateSpec(t)
	page := schemaOf(t, doc, "RankingsPage")
	requireRequired(t, page, "RankingsPage", []string{
		"items", "scope", "period", "generated_at", "expires_at", "self", "first", "last", "my_rank",
	})
	requireProperties(t, page, "RankingsPage", []string{
		"items", "scope", "period", "generated_at", "expires_at", "self", "first", "prev", "next", "last", "my_rank",
	})
	if page.AdditionalProperties.Has == nil || *page.AdditionalProperties.Has {
		t.Error("RankingsPage must explicitly forbid additional properties")
	}
	if page.Properties["my_rank"] == nil || page.Properties["my_rank"].Value == nil {
		t.Fatal("RankingsPage.my_rank schema missing")
	}
	if err := checkBody(doc, "getRankings", rankingsPageExample); err != nil {
		t.Fatalf("valid rankings page with my_rank rejected: %v", err)
	}
	// 教师 / 不在 scope 成员集合 / 无资格时是显式 null，不是缺字段或空对象。
	nullBody := mutateRankingsPageJSON(t, func(root map[string]any) { root["my_rank"] = nil })
	if err := checkBody(doc, "getRankings", string(nullBody)); err != nil {
		t.Fatalf("valid rankings page with my_rank null rejected: %v", err)
	}
}

func TestRankingsPageMyRankSchemaRejectsBadBodies(t *testing.T) {
	doc := privateSpec(t)
	cases := []struct {
		name   string
		change func(t *testing.T, root map[string]any)
	}{
		{"missing my_rank", func(t *testing.T, root map[string]any) { delete(root, "my_rank") }},
		{"my_rank empty object", func(t *testing.T, root map[string]any) {
			root["my_rank"] = map[string]any{}
		}},
		{"my_rank as string", func(t *testing.T, root map[string]any) { root["my_rank"] = "2" }},
		{"my_rank as array", func(t *testing.T, root map[string]any) { root["my_rank"] = []any{} }},
		{"my_rank missing rank", func(t *testing.T, root map[string]any) {
			delete(rankingRowObject(t, root, "my_rank"), "rank")
		}},
		{"my_rank missing user_id", func(t *testing.T, root map[string]any) {
			delete(rankingRowObject(t, root, "my_rank"), "user_id")
		}},
		{"my_rank string score", func(t *testing.T, root map[string]any) {
			rankingRowObject(t, root, "my_rank")["score"] = "19"
		}},
		{"my_rank extra property", func(t *testing.T, root map[string]any) {
			rankingRowObject(t, root, "my_rank")["email"] = "bob@example.test"
		}},
		{"RankingsPage extra property", func(t *testing.T, root map[string]any) {
			root["ranked_by"] = "self"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := mutateRankingsPageJSON(t, func(root map[string]any) { tc.change(t, root) })
			if err := checkBody(doc, "getRankings", string(body)); err == nil {
				t.Fatalf("rankings mutation %q must be rejected", tc.name)
			}
		})
	}
}

func rankingRowObject(t *testing.T, root map[string]any, key string) map[string]any {
	t.Helper()
	row, ok := root[key].(map[string]any)
	if !ok {
		t.Fatalf("rankings page %s is not an object: %v", key, root[key])
	}
	return row
}
