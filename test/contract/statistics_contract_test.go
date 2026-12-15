package contract_test

// 契约验收（t5）：ADR-029 的「三数」契约，不需要 PostgreSQL。
//
// 门禁点：
//  1. UserStatistics 必填项 = user_id/period/solved_problems/ac_submits/submits/
//     active_days/last_submit_at/availability；旧字段 career_ac、period_ac、
//     period_submits、period_ac_rate 必须从 schema 消失（前端不再有二次计算的口子）。
//  2. PlatformStatistics 用 solved / ac_submits / submits / observed_at；旧字段
//     total_ac / total_submits / updated_at 必须消失，bound 仍是必填（由绑定关系判定）。
//     快照平台另有 24h 增量三元组 previous_observed_at / previous_solved / delta_24h：
//     三者可选（无基线时不出现或为 null），但类型必须是时间/整数，不能是字符串。
//  3. 正向：一份合法的三数响应体必须过 schema；反向：缺必填、带旧字段、类型错误
//     都必须被拒——additionalProperties:false 让旧字段无处可藏。

import (
	"net/http"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"jufe-algo/test/contractkit"
)

const statisticsExample = `{
  "user_id": "0192f0c4-7a3b-7c4d-8e9f-000000000001",
  "period": "CAREER",
  "solved_problems": 21,
  "ac_submits": 21,
  "submits": 42,
  "active_days": 6,
  "last_submit_at": null,
  "availability": {
    "submit_history_available": true,
    "ac_detail_available": true,
    "excluded_platforms": ["LEETCODE"]
  }
}`

const platformsExample = `{
  "items": [
    {"platform": "CODEFORCES", "bound": true, "solved": 7, "ac_submits": 7, "submits": 10,
     "submit_history_available": true, "daily_ac_available": true, "observed_at": null},
    {"platform": "LUOGU", "bound": false, "solved": null, "ac_submits": null, "submits": null,
     "submit_history_available": true, "daily_ac_available": true, "observed_at": null},
    {"platform": "LEETCODE", "bound": true, "solved": 12, "ac_submits": 12, "submits": 30,
     "submit_history_available": false, "daily_ac_available": false,
     "observed_at": "2026-12-08T04:00:00Z",
     "previous_observed_at": "2026-12-07T04:00:00Z", "previous_solved": 10, "delta_24h": 2}
  ]
}`

func requireProperties(t *testing.T, schema *openapi3.Schema, name string, want []string) {
	t.Helper()
	for _, member := range want {
		if _, ok := schema.Properties[member]; !ok {
			t.Errorf("%s.%s missing: 三数契约必须用这套 key（《统计怎么算》 词表）", name, member)
		}
	}
}

func requireNoProperties(t *testing.T, schema *openapi3.Schema, name string, retired []string) {
	t.Helper()
	for _, member := range retired {
		if _, ok := schema.Properties[member]; ok {
			t.Errorf("%s.%s still declared: 旧字段必须从契约消失（ADR-029）", name, member)
		}
	}
}

func requireRequired(t *testing.T, schema *openapi3.Schema, name string, want []string) {
	t.Helper()
	present := make(map[string]bool, len(schema.Required))
	for _, member := range schema.Required {
		present[member] = true
	}
	for _, member := range want {
		if !present[member] {
			t.Errorf("%s.required is missing %q", name, member)
		}
	}
}

// TestUserStatisticsSchemaIsThreeMetrics pins the personal statistics contract.
func TestUserStatisticsSchemaIsThreeMetrics(t *testing.T) {
	doc := privateSpec(t)
	schema := schemaOf(t, doc, "UserStatistics")

	requireRequired(t, schema, "UserStatistics", []string{
		"user_id", "period", "solved_problems", "ac_submits", "submits",
		"active_days", "last_submit_at", "availability",
	})
	requireProperties(t, schema, "UserStatistics", []string{
		"solved_problems", "ac_submits", "submits",
	})
	requireNoProperties(t, schema, "UserStatistics", []string{
		"career_ac", "period_ac", "period_submits", "period_ac_rate",
	})
	if schema.AdditionalProperties.Has != nil && *schema.AdditionalProperties.Has {
		t.Errorf("UserStatistics must forbid additional properties so a retired member cannot ride along")
	}
}

// TestPlatformStatisticsSchemaIsThreeMetrics pins the per-platform contract,
// including the renamed snapshot timestamp and the bound flag.
func TestPlatformStatisticsSchemaIsThreeMetrics(t *testing.T) {
	doc := privateSpec(t)
	schema := schemaOf(t, doc, "PlatformStatistics")

	requireRequired(t, schema, "PlatformStatistics", []string{"platform", "bound"})
	requireProperties(t, schema, "PlatformStatistics", []string{
		"solved", "ac_submits", "submits", "observed_at",
		"previous_observed_at", "previous_solved", "delta_24h",
	})
	requireNoProperties(t, schema, "PlatformStatistics", []string{
		"total_ac", "total_submits", "updated_at",
	})
	if schema.AdditionalProperties.Has != nil && *schema.AdditionalProperties.Has {
		t.Errorf("PlatformStatistics must forbid additional properties so a retired member cannot ride along")
	}
}

func checkBody(doc *openapi3.T, operationID string, body string) error {
	header := http.Header{"Content-Type": []string{"application/json"}}
	return contractkit.CheckResponse(doc, operationID, http.StatusOK, header, []byte(body))
}

// TestStatisticsResponsesMatchSchema is the bidirectional check: the documented
// 三数 body validates, and every mutation a stale client could send is rejected.
func TestStatisticsResponsesMatchSchema(t *testing.T) {
	doc := privateSpec(t)

	if err := checkBody(doc, "getUserStatistics", statisticsExample); err != nil {
		t.Fatalf("valid three-metric response rejected: %v", err)
	}
	// 缺必填：旧前端拿不到 AC 次数就会被 schema 挡住，而不是悄悄变成 0。
	if err := checkBody(doc, "getUserStatistics", strings.Replace(statisticsExample,
		`"ac_submits": 21,`, "", 1)); err == nil {
		t.Fatalf("response without ac_submits must be rejected (required member)")
	}
	// 旧字段：career_ac 必须被 additionalProperties:false 拒绝。
	if err := checkBody(doc, "getUserStatistics", strings.Replace(statisticsExample,
		`"solved_problems": 21,`, `"solved_problems": 21, "career_ac": 21,`, 1)); err == nil {
		t.Fatalf("response carrying the retired career_ac must be rejected")
	}
	// 类型错误：三数必须是整数。
	if err := checkBody(doc, "getUserStatistics", strings.Replace(statisticsExample,
		`"submits": 42`, `"submits": "42"`, 1)); err == nil {
		t.Fatalf("string submits must be rejected (three metrics are integers)")
	}

	if err := checkBody(doc, "getUserStatisticsPlatforms", platformsExample); err != nil {
		t.Fatalf("valid platform response rejected: %v", err)
	}
	if err := checkBody(doc, "getUserStatisticsPlatforms", strings.Replace(platformsExample,
		`"platform": "CODEFORCES", "bound": true,`, `"platform": "CODEFORCES",`, 1)); err == nil {
		t.Fatalf("platform row without bound must be rejected (bound 是必填)")
	}
	if err := checkBody(doc, "getUserStatisticsPlatforms", strings.Replace(platformsExample,
		`"solved": 7, "ac_submits": 7, "submits": 10,`,
		`"solved": 7, "ac_submits": 7, "submits": 10, "total_ac": 7, "total_submits": 10,`, 1)); err == nil {
		t.Fatalf("platform row carrying the retired total_ac/total_submits must be rejected")
	}
	// 无基线的行可以整体省略三元组，也可以显式给 null：两种表达都不能被 schema 拒。
	if err := checkBody(doc, "getUserStatisticsPlatforms", strings.Replace(platformsExample,
		`"daily_ac_available": true, "observed_at": null},`,
		`"daily_ac_available": true, "observed_at": null, "previous_observed_at": null,
		 "previous_solved": null, "delta_24h": null},`, 1)); err != nil {
		t.Fatalf("explicit null 24h baseline rejected: %v", err)
	}
	// 类型错误：增量三元组不能是字符串。
	if err := checkBody(doc, "getUserStatisticsPlatforms", strings.Replace(platformsExample,
		`"delta_24h": 2`, `"delta_24h": "2"`, 1)); err == nil {
		t.Fatalf("string delta_24h must be rejected (delta is an integer or null)")
	}
}
